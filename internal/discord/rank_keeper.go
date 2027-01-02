package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"sync"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"
	"osrs-events/internal/ranks"

	"github.com/bwmarrin/discordgo"
)

const (
	// rankTimeout limits a round of role changes in one guild, and one of posts.
	// The next round goes on where it stopped.
	rankTimeout = time.Minute
	// memberPause leaves room for the commands, which share Discord's limits.
	memberPause = 500 * time.Millisecond
	// everyoneInterval is a bit less than ten minutes, because a round starts
	// every minute.
	everyoneInterval = 10*time.Minute - 30*time.Second
	// listTimeout leaves time in a round for the members with a new rank.
	listTimeout = 20 * time.Second

	problemRankRights = "rank-roles/rights"
	problemRankRoles  = "rank-roles"
	problemMemberList = "member-list"
	announcedRanks    = "ranks-on"
)

// rankKeeper gives everybody in the server the Discord role of their rank, and
// tells the admins about changes of rank. It implements scheduler.Ranks. It only
// touches the roles that it made itself.
type rankKeeper struct {
	store    rankStore
	api      api
	problems *problemLog
	members  *memberKeeper
	icons    *rankIcons
	due      chan struct{} // see Due

	mu    sync.Mutex
	tasks map[string]*rankTasks // by guild
}

// rankTasks is what must be compared with Discord in a guild. It is not stored,
// because everything is compared after a start.
type rankTasks struct {
	everyone time.Time       // when to compare the ten roles and everybody in the server, in the real time
	known    bool            // also ask for everyone who is stored, if the bot can't see who is in the server
	members  map[string]bool // user IDs of single members
	have     map[string]bool // not a task: user IDs of those who have the role of their rank
}

// realNow is the time for what a jump of the bot's clock must not change.
func realNow() time.Time { return clock.ToReal(clock.Now()) }

type rankStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ListGuildIDs(ctx context.Context) ([]string, error)
	SettleRanks(ctx context.Context, rankOf func(points int) int) error
	MemberRank(ctx context.Context, guildID, discordUserID string) (*database.MemberRank, error)
	MemberRanks(ctx context.Context, guildID string) ([]*database.MemberRank, error)
	MembersWithOtherRole(ctx context.Context, guildID string) ([]*database.MemberRank, error)
	SetRoleRank(ctx context.Context, guildID, discordUserID string, roleRank int) error
	AccountsByDiscordID(ctx context.Context, discordUserID string) ([]*database.Account, error)
	UntoldMemberRanks(ctx context.Context, guildID string) ([]*database.MemberRank, error)
	BeginRankPost(ctx context.Context, members []*database.MemberRank) (bool, error)
	FinishRankPost(ctx context.Context, guildID, postKey string) error
	CancelRankPost(ctx context.Context, guildID, postKey string) error
	RankRoles(ctx context.Context, guildID string) (map[int]*database.RankRole, error)
	SaveRankRole(ctx context.Context, role *database.RankRole) error
}

func newRankKeeper(store rankStore, api api, problems *problemLog, members *memberKeeper) *rankKeeper {
	return &rankKeeper{store: store, api: api, problems: problems, members: members, icons: newRankIcons(api), due: make(chan struct{}, 1), tasks: make(map[string]*rankTasks)}
}

// Settle gives every member the rank of their points, without asking Discord.
func (k *rankKeeper) Settle(ctx context.Context) error {
	return k.store.SettleRanks(ctx, ranks.For)
}

// CheckAll makes the next Publish compare the roles of a guild and of everybody
// in it with Discord, also if the last time was less than ten minutes ago.
func (k *rankKeeper) CheckAll(guildID string) {
	k.change(guildID, func(tasks *rankTasks) { tasks.everyone, tasks.known = time.Time{}, true })
}

// checkMember makes the next Publish compare the roles of one member with Discord.
func (k *rankKeeper) checkMember(guildID, userID string) {
	k.change(guildID, func(tasks *rankTasks) { tasks.members[userID] = true })
}

// Due receives when the next Publish must not wait for the next minute.
func (k *rankKeeper) Due() <-chan struct{} { return k.due }

// publishSoon asks for a Publish right now, or right after the one that runs.
func (k *rankKeeper) publishSoon() {
	select {
	case k.due <- struct{}{}:
	default: // the next one has not begun yet
	}
}

func (k *rankKeeper) change(guildID string, change func(tasks *rankTasks)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tasks[guildID] == nil {
		k.tasks[guildID] = &rankTasks{known: true, members: make(map[string]bool), have: make(map[string]bool)}
	}
	change(k.tasks[guildID])
}

// Publish shows the ranks on Discord. What fails or takes too long is done by
// the next Publish. It returns the guilds whose admins do not know of all new
// ranks yet, and for whom it is worth trying again.
func (k *rankKeeper) Publish(ctx context.Context) (unfinished []string) {
	guildIDs, err := k.store.ListGuildIDs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("Error listing guilds for the ranks: %v", err)
		}
		return nil
	}
	for _, guildID := range guildIDs {
		if ctx.Err() != nil {
			return unfinished
		}
		if err := k.limited(ctx, guildID, "rank-up posts", k.postChanges); err != nil && !isRefused(err) {
			unfinished = append(unfinished, guildID)
		}
		_ = k.limited(ctx, guildID, "rank roles", k.giveRoles) // it is in the log
	}
	return unfinished
}

// limited runs work with a time limit of its own. An error goes to the bot's own
// log if it is a new one.
func (k *rankKeeper) limited(ctx context.Context, guildID, what string, work func(ctx context.Context, guildID string) error) error {
	limited, cancel := context.WithTimeout(ctx, rankTimeout)
	defer cancel()
	err := work(limited, guildID)
	if limited.Err() != nil || errors.Is(err, errOtherWork) {
		return err // the next round goes on
	}
	failure := ""
	if err != nil {
		failure = err.Error()
	}
	if k.problems.changed(guildID, "log/"+what, failure) && err != nil {
		log.Printf("[Guild %s] Could not finish the %s, trying again in a minute: %v", guildID, what, err)
	}
	return err
}

// giveRoles makes the roles of a guild and gives them to the people in it, as far
// as there is something to do. It returns an error if it had to stop halfway.
func (k *rankKeeper) giveRoles(ctx context.Context, guildID string) error {
	members, err := k.singleMembers(ctx, guildID)
	if err != nil {
		return err
	}
	if k.everyoneIsDue(guildID) || len(members) > 0 {
		roles, refusals, err := k.keepRoles(ctx, guildID)
		if err == nil {
			var refused []error
			refused, err = k.keepMembers(ctx, guildID, roles)
			refusals = append(refusals, refused...)
		}
		k.report(ctx, guildID, refusals)
		if err != nil || len(refusals) > 0 {
			k.change(guildID, func(tasks *rankTasks) { tasks.everyone = time.Time{} })
			return err
		}
	}
	k.problems.Solve(ctx, guildID, problemRankRights, "✅ The bot can make and give the rank roles again.")
	k.problems.Solve(ctx, guildID, problemRankRoles, "✅ The rank roles are up to date again.")
	k.announce(ctx, guildID)
	return nil
}

func (k *rankKeeper) everyoneIsDue(guildID string) (due bool) {
	k.change(guildID, func(tasks *rankTasks) { due = !realNow().Before(tasks.everyone) })
	return due
}

// singleMembers returns the members who must be compared without waiting for the
// check of everybody, such as those with a new rank. Newcomers, of whom there can
// be thousands, come last.
func (k *rankKeeper) singleMembers(ctx context.Context, guildID string) ([]string, error) {
	members, err := k.store.MembersWithOtherRole(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("load the ranks: %w", err)
	}
	var newcomers []string
	members = slices.DeleteFunc(members, func(m *database.MemberRank) bool {
		isNew := m.Rank == 1 && m.RoleRank == 0
		if isNew {
			newcomers = append(newcomers, m.DiscordUserID)
		}
		return isNew
	})
	userIDs := k.addMembers(guildID, members)
	first := make(map[string]bool, len(userIDs))
	for _, userID := range userIDs {
		first[userID] = true
	}
	for _, userID := range newcomers {
		if !first[userID] {
			userIDs = append(userIDs, userID)
		}
	}
	return userIDs, nil
}

// addMembers adds single members to the tasks and returns all of them.
func (k *rankKeeper) addMembers(guildID string, members []*database.MemberRank) (userIDs []string) {
	k.change(guildID, func(tasks *rankTasks) {
		for _, member := range members {
			tasks.members[member.DiscordUserID] = true
		}
		userIDs = slices.Collect(maps.Keys(tasks.members))
	})
	return userIDs
}

// everyone returns who is in the server, and makes them the ones who take part.
// It returns nobody if Discord does not let the bot see the list. Then everyone
// who is stored becomes a single member, after a start and a change of the week.
func (k *rankKeeper) everyone(ctx context.Context, guildID string) ([]*discordgo.Member, error) {
	limited, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	began := realNow()
	var everyone []*discordgo.Member
	for after := "0"; ; {
		var page []*discordgo.Member
		err := patiently(limited, func() (err error) {
			page, err = k.api.membersAfter(limited, guildID, after)
			return err
		})
		if isForbidden(err) {
			everyone = nil
			k.problems.Report(ctx, guildID, problemMemberList, "⚠️ The bot can't see who is in the server, so not everyone has a rank role, and someone who leaves stays on the lists. "+
				"Turn on **Server Members Intent** in the [developer portal](https://discord.com/developers/applications), on the page **Bot**. The bot keeps trying.")
			if err := k.addKnown(ctx, guildID); err != nil {
				return nil, err
			}
			break
		}
		if err != nil {
			return nil, fmt.Errorf("load who is in the server: %w", err)
		}
		everyone = append(everyone, page...)
		if len(page) < membersPerPage {
			k.problems.Solve(ctx, guildID, problemMemberList, "✅ The bot sees everyone in the server now.")
			if err := k.members.sync(ctx, guildID, began, everyone); err != nil {
				return nil, err
			}
			break
		}
		after = slices.MaxFunc(page, func(a, b *discordgo.Member) int { return compareIDs(a.User.ID, b.User.ID) }).User.ID
	}
	k.change(guildID, func(tasks *rankTasks) { tasks.everyone, tasks.known = realNow().Add(everyoneInterval), false })
	return everyone, nil
}

func (k *rankKeeper) addKnown(ctx context.Context, guildID string) error {
	var wanted bool
	k.change(guildID, func(tasks *rankTasks) { wanted = tasks.known })
	if !wanted {
		return nil
	}
	members, err := k.store.MemberRanks(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load the ranks: %w", err)
	}
	k.addMembers(guildID, members)
	return nil
}

// report tells the admins what Discord does not allow.
func (k *rankKeeper) report(ctx context.Context, guildID string, refusals []error) {
	isRights := func(err error) bool { return hasCode(err, discordgo.ErrCodeMissingPermissions) }
	if i := slices.IndexFunc(refusals, isRights); i >= 0 {
		k.problems.Report(ctx, guildID, problemRankRights, fmt.Sprintf(
			"⚠️ The bot may not make or give the rank roles: %v. In the server settings under Roles, give the bot **Manage Roles**, and put its own role above the ten rank roles. The bot keeps trying.", refusals[i]))
	}
	if i := slices.IndexFunc(refusals, func(err error) bool { return !isRights(err) }); i >= 0 {
		k.problems.Report(ctx, guildID, problemRankRoles, fmt.Sprintf(
			"⚠️ The bot could not make or give all rank roles: %v. The bot keeps trying.", refusals[i]))
	}
}

// announce tells the admins once that everyone has the role of their rank.
func (k *rankKeeper) announce(ctx context.Context, guildID string) {
	k.problems.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		if _, ok := reported[announcedRanks]; ok {
			return
		}
		var members int
		k.change(guildID, func(tasks *rankTasks) { members = len(tasks.have) })
		text := fmt.Sprintf("🏅 The ranks are on: %d members got their rank.", members)
		switch members {
		case 0:
			return
		case 1:
			text = "🏅 The ranks are on: 1 member got their rank."
		}
		if k.problems.post(ctx, guildID, text, colorInfo) {
			k.problems.save(ctx, guildID, announcedRanks)
		}
	})
}

var (
	// errNoRole means that the role of a rank could not be made.
	errNoRole = errors.New("the role of the rank does not exist")
	// errOtherWork means that a member got a new rank, which goes first.
	errOtherWork = errors.New("a new rank goes first")
)

// roleRound is one round of comparing the roles of the people in a guild.
type roleRound struct {
	guildID string
	roles   map[int]string   // role IDs by the number of the rank
	refused map[string]error // roles that Discord does not let the bot give or take
	given   int              // people who got a role
}

// keepMembers compares the roles of the single members, and of everybody if it is
// time for that, and repairs what is wrong. roles has the role IDs by the number
// of the rank. It goes on after a refusal of Discord, and stops with err after
// another problem.
func (k *rankKeeper) keepMembers(ctx context.Context, guildID string, roles map[int]string) (refusals []error, err error) {
	var everyone []*discordgo.Member
	var listErr error // the single members do not wait for the list
	if k.everyoneIsDue(guildID) {
		everyone, listErr = k.everyone(ctx, guildID)
	}
	userIDs, err := k.singleMembers(ctx, guildID)
	if err != nil {
		return nil, err
	}
	single := make(map[string]bool)
	for _, userID := range userIDs {
		single[userID] = true
	}
	listed := make(map[string]*discordgo.Member)
	for _, member := range everyone {
		listed[member.User.ID] = member
		if !single[member.User.ID] {
			userIDs = append(userIDs, member.User.ID)
		}
	}

	round := &roleRound{guildID: guildID, roles: roles, refused: make(map[string]error)}
	defer func() {
		if round.given > 0 {
			log.Printf("[Guild %s] Gave a rank role to %d people", guildID, round.given)
		}
	}()
	for _, userID := range userIDs {
		asked, err := k.keepMember(ctx, round, userID, listed[userID])
		switch {
		case err == nil:
			k.change(guildID, func(tasks *rankTasks) { delete(tasks.members, userID) })
		case errors.Is(err, errNoRole): // the refusal to make it is known
		case hasCode(err, discordgo.ErrCodeUnknownRole):
			return refusals, err // deleted just now; the next round makes it again
		case isRefused(err):
			refusals = append(refusals, err)
		default:
			return refusals, err
		}
		if asked {
			if err := sleep(ctx, memberPause); err != nil {
				return refusals, err
			}
			if len(k.due) > 0 {
				return refusals, errOtherWork
			}
		}
	}
	return refusals, listErr
}

// keepMember makes sure that someone has the role of their rank and none of the
// other nine. Someone without a stored rank has the first one. member is nil if it is
// not known yet. asked tells whether Discord was needed.
func (k *rankKeeper) keepMember(ctx context.Context, round *roleRound, userID string, member *discordgo.Member) (asked bool, err error) {
	saved, err := k.store.MemberRank(ctx, round.guildID, userID)
	if errors.Is(err, database.ErrNotFound) {
		saved, err = &database.MemberRank{Rank: 1, RoleRank: 1}, nil // SetRoleRank does nothing for them
	}
	if err != nil {
		return false, err
	}
	setRoleRank := func(roleRank int) error {
		if saved.RoleRank == roleRank {
			return nil
		}
		saved.RoleRank = roleRank
		return k.store.SetRoleRank(context.WithoutCancel(ctx), round.guildID, userID, roleRank)
	}
	// finish stores that there is nothing to do any more. Someone without a role
	// gets it when the check of everybody finds that they can have one.
	finish := func(hasRole bool) error {
		k.change(round.guildID, func(tasks *rankTasks) {
			delete(tasks.have, userID)
			if hasRole {
				tasks.have[userID] = true
			}
		})
		return setRoleRank(saved.Rank)
	}
	if _, isTestPlayer := devplayers.Name(userID); isTestPlayer {
		return false, finish(false)
	}
	wantedID := round.roles[saved.Rank]
	if wantedID == "" {
		return false, errNoRole
	}

	if member == nil {
		if err := round.refused[wantedID]; err != nil {
			return false, err
		}
		asked = true
		err = patiently(ctx, func() (err error) {
			member, err = k.api.memberForRanks(ctx, round.guildID, userID)
			return err
		})
		if isNoMember(err) {
			return asked, finish(false)
		}
		if err != nil {
			return asked, fmt.Errorf("look up a member: %w", err)
		}
	}
	if member.Pending || member.User != nil && member.User.Bot {
		return asked, finish(false)
	}
	var others []string
	for _, roleID := range round.roles {
		if roleID != wantedID && slices.Contains(member.Roles, roleID) {
			others = append(others, roleID)
		}
	}
	missing := !slices.Contains(member.Roles, wantedID)
	if !missing && len(others) == 0 {
		return asked, finish(true)
	}
	// After a crash halfway the next check must not trust what is stored.
	if err := setRoleRank(database.RoleRankUnknown); err != nil {
		return asked, err
	}
	if missing {
		if err := round.refused[wantedID]; err != nil {
			return asked, err
		}
		asked = true
		err := patiently(ctx, func() error { return k.api.addRole(ctx, round.guildID, userID, wantedID) })
		if isNoMember(err) {
			return asked, finish(false)
		}
		if err != nil {
			if isRefused(err) {
				round.refused[wantedID] = err
			}
			return asked, fmt.Errorf("give the role %s: %w", ranks.Get(saved.Rank).Name, err)
		}
		round.given++
	}
	for _, roleID := range others {
		if err := round.refused[roleID]; err != nil {
			return asked, err
		}
		asked = true
		err := patiently(ctx, func() error { return k.api.removeRole(ctx, round.guildID, userID, roleID) })
		if err != nil && !isNoMember(err) && !hasCode(err, discordgo.ErrCodeUnknownRole) {
			if isRefused(err) {
				round.refused[roleID] = err
			}
			return asked, fmt.Errorf("take a rank role away: %w", err)
		}
	}
	return asked, finish(true)
}

// isNoMember reports whether Discord says that someone is not in the server.
func isNoMember(err error) bool {
	return hasCode(err, discordgo.ErrCodeUnknownMember, discordgo.ErrCodeUnknownUser)
}
