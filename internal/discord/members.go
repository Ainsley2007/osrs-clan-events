package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"
	"osrs-events/internal/ranks"
	"osrs-events/internal/usererr"

	"github.com/bwmarrin/discordgo"
)

var (
	errNotHere = errors.New("not in the server")
	errIsBot   = errors.New("is a bot")
)

// lookupTimeout limits how long a click or a command waits for what Discord
// knows about members.
const lookupTimeout = 10 * time.Second

type memberStore interface {
	EnsureMember(ctx context.Context, guildID, discordUserID string, rankOf func(points int) int) (added bool, err error)
	SyncMembers(ctx context.Context, guildID string, listed []string, keep func(discordUserID string) bool, rankOf func(points int) int) (database.MemberChanges, error)
	Participant(ctx context.Context, discordUserID, guildID string) (*database.Participant, error)
}

// memberKeeper stores who is in the server. Everybody who is not a bot takes part.
type memberKeeper struct {
	store   memberStore
	api     api
	changed func(guildID string) // runs when the boards may show others

	locks  *guildLocks
	seenMu sync.Mutex                      // of the outer map; the inner ones need the lock of the guild
	seen   map[string]map[string]time.Time // by guild and user ID, when someone was certainly in the server, in the real time
}

func newMemberKeeper(store memberStore, api api, changed func(guildID string)) *memberKeeper {
	return &memberKeeper{store: store, api: api, changed: changed, locks: newGuildLocks(), seen: make(map[string]map[string]time.Time)}
}

// ensure stores that someone is in the server, who is not a bot.
func (k *memberKeeper) ensure(ctx context.Context, guildID, userID string) error {
	added, err := k.add(ctx, guildID, userID)
	if err != nil {
		return fmt.Errorf("store that %s is in the server: %w", userID, err)
	}
	if added {
		k.changed(guildID)
	}
	return nil
}

func (k *memberKeeper) add(ctx context.Context, guildID, userID string) (added bool, err error) {
	unlock, err := k.locks.lock(ctx, guildID)
	if err != nil {
		return false, err
	}
	defer unlock()
	k.seenIn(guildID)[userID] = realNow() // a list that was read before now must not remove them
	return k.store.EnsureMember(ctx, guildID, userID, ranks.For)
}

func (k *memberKeeper) seenIn(guildID string) map[string]time.Time {
	k.seenMu.Lock()
	defer k.seenMu.Unlock()
	if k.seen[guildID] == nil {
		k.seen[guildID] = make(map[string]time.Time)
	}
	return k.seen[guildID]
}

// find asks Discord for somebody else than the one who clicks, and stores that
// they are in the server. The errors errNotHere and errIsBot have a text for the
// reader. If Discord does not answer, member is nil and what is stored counts.
func (k *memberKeeper) find(ctx context.Context, guildID, userID string) (member *discordgo.Member, err error) {
	asking, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	return k.findWithin(ctx, asking, guildID, userID)
}

// findWithin is find with a limit from the caller. asking is only for the request
// to Discord: when that time is up, there must be time left for what is stored.
func (k *memberKeeper) findWithin(ctx, asking context.Context, guildID, userID string) (member *discordgo.Member, err error) {
	member, err = k.api.member(asking, guildID, userID)
	switch {
	case isNoMember(err):
		return nil, fmt.Errorf("%w: %w", errNotHere, usererr.New("<@%s> is not in this server", userID))
	case err != nil:
		if _, storeErr := k.store.Participant(ctx, userID, guildID); storeErr != nil {
			return nil, fmt.Errorf("look up member %s: %w", userID, err)
		}
		log.Printf("[Guild %s] Could not ask Discord about %s, who was in the server last time: %v", guildID, userID, err)
		return nil, nil
	case member.User != nil && member.User.Bot:
		return nil, fmt.Errorf("%w: %w", errIsBot, usererr.New("<@%s> is a bot", userID))
	}
	return member, k.ensure(ctx, guildID, userID)
}

// hasLeft reports whether a member is certainly not in the server any more.
func (k *memberKeeper) hasLeft(ctx context.Context, guildID, userID string) bool {
	_, err := k.find(ctx, guildID, userID)
	return errors.Is(err, errNotHere) || errors.Is(err, errIsBot)
}

// absent returns which of the members of a proof can't get points, because they
// are not in the server any more. All requests to Discord share one limit, so that
// a large team leaves time for the approval itself.
func (k *memberKeeper) absent(ctx context.Context, guildID string, members []database.ProofMember) ([]string, error) {
	asking, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	var absent []string
	for _, member := range members {
		_, err := k.findWithin(ctx, asking, guildID, member.DiscordUserID)
		if errors.Is(err, errNotHere) || errors.Is(err, errIsBot) {
			absent = append(absent, member.DiscordUserID)
		} else if err != nil {
			return nil, err
		}
	}
	return absent, nil
}

// sync makes the people on a full list, which the bot began to read at began,
// the only ones who take part. A list without the bot itself is not full.
func (k *memberKeeper) sync(ctx context.Context, guildID string, began time.Time, everyone []*discordgo.Member) error {
	self := k.api.session.State.User
	full := false
	var listed []string
	for _, member := range everyone {
		full = full || self != nil && member.User.ID == self.ID
		if !member.User.Bot {
			listed = append(listed, member.User.ID)
		}
	}
	if !full {
		log.Printf("[Guild %s] The list of %d members is not complete: the bot itself is not on it", guildID, len(everyone))
		return nil
	}
	changes, err := k.replace(ctx, guildID, began, listed)
	if err != nil {
		return fmt.Errorf("store who is in the server: %w", err)
	}
	if changes == (database.MemberChanges{}) {
		return nil
	}
	log.Printf("[Guild %s] In the server: %d new, %d came back, %d left", guildID, changes.New, changes.Returned, changes.Left)
	if changes.Returned+changes.Left > 0 {
		k.changed(guildID)
	}
	return nil
}

func (k *memberKeeper) replace(ctx context.Context, guildID string, began time.Time, listed []string) (database.MemberChanges, error) {
	unlock, err := k.locks.lock(ctx, guildID)
	if err != nil {
		return database.MemberChanges{}, err
	}
	defer unlock()
	seen := k.seenIn(guildID)
	for userID, at := range seen {
		if at.Before(began) {
			delete(seen, userID)
		}
	}
	return k.store.SyncMembers(ctx, guildID, listed, func(userID string) bool {
		_, isTestPlayer := devplayers.Name(userID)
		_, isSeen := seen[userID]
		return isTestPlayer || isSeen
	}, ranks.For)
}

// noteActor stores that whoever uses the bot is in the server.
func (b *Bot) noteActor(i *discordgo.InteractionCreate) {
	if i.GuildID == "" || i.Member == nil || i.Member.User == nil {
		return
	}
	ctx, cancel := cmdContext()
	defer cancel()
	if err := b.members.ensure(ctx, i.GuildID, i.Member.User.ID); err != nil {
		log.Printf("[Guild %s] Failed to %v", i.GuildID, err)
	}
}
