package discord

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"
	"osrs-events/internal/ranks"

	"github.com/bwmarrin/discordgo"
)

const (
	// rankDoneButton starts the custom ID of the button on a rank-up post. The
	// key of the post follows. Old posts have it too, so it must never change.
	rankDoneButton = "rank-done:"
	maxNonceLength = 25

	// postPause leaves room for other messages in the log channel, of which
	// Discord allows 5 in 5 seconds.
	postPause = 2 * time.Second
	// clockMargin is how far the clocks of the bot and of Discord may differ.
	clockMargin = 5 * time.Minute
)

// postChanges tells the admins about the members whose rank changed. Those who
// went up share a message. The key in the button of a post is stored before the
// post is sent, so that a post whose answer got lost can be found back.
func (k *rankKeeper) postChanges(ctx context.Context, guildID string) error {
	members, err := k.store.UntoldMemberRanks(ctx, guildID)
	if err != nil || len(members) == 0 {
		return err
	}
	guild, err := k.store.Guild(ctx, guildID)
	if err != nil || guild.LogChannelID == "" {
		return err // without a channel the changes wait
	}
	posts, members, err := k.resolvePosts(ctx, guild, members)
	if err != nil {
		return err
	}
	up, down, err := k.rankChanges(ctx, members)
	if err != nil {
		return err
	}
	for _, part := range splitRankChanges(up) {
		posts = append(posts, rankPost{changes: part})
	}
	for _, change := range down {
		posts = append(posts, rankPost{changes: []rankChange{change}})
	}
	for i, post := range posts {
		if i > 0 {
			if err := sleep(ctx, postPause); err != nil {
				return err
			}
		}
		if err := k.sendRankPost(ctx, guild, post); err != nil {
			return err
		}
	}
	return nil
}

// rankChange is a member with another rank than the admins know of.
type rankChange struct {
	*database.MemberRank
	accounts []string // as people read them
	icon     string   // of the new rank, see rankIcons.before
}

func (c rankChange) isUp() bool { return c.Rank > c.ToldRank }

// rankPost is a message about one or more changes.
type rankPost struct {
	key     string // empty for a new post
	changes []rankChange
}

// resolvePosts finds out what became of the posts that the bot began earlier. It
// returns those to send again as they were, and the members who still need a
// new post.
func (k *rankKeeper) resolvePosts(ctx context.Context, guild *database.Guild, members []*database.MemberRank) (again []rankPost, rest []*database.MemberRank, err error) {
	var keys []string
	begun := make(map[string][]*database.MemberRank)
	for _, member := range members {
		if member.PostKey == "" {
			rest = append(rest, member)
			continue
		}
		if begun[member.PostKey] == nil {
			keys = append(keys, member.PostKey)
		}
		begun[member.PostKey] = append(begun[member.PostKey], member)
	}
	for _, key := range keys {
		group := begun[key]
		found, err := k.isPosted(ctx, group[0])
		if err != nil && (!isRefused(err) || group[0].PostChannelID == guild.LogChannelID && !isGoneErr(err)) {
			return nil, nil, fmt.Errorf("look for an earlier post: %w", err)
		}
		if !found && !slices.ContainsFunc(group, func(m *database.MemberRank) bool {
			return m.Rank != m.PostRank || m.PostChannelID != guild.LogChannelID
		}) {
			up, down, err := k.rankChanges(ctx, group)
			if err != nil {
				return nil, nil, err
			}
			if parts := splitRankChanges(up); len(parts)+len(down) == 1 {
				again = append(again, rankPost{key: key, changes: append(up, down...)})
				continue
			}
		}
		settle := k.store.CancelRankPost
		if found {
			settle = k.store.FinishRankPost
		}
		if err := settle(ctx, guild.GuildID, key); err != nil {
			return nil, nil, err
		}
		for _, member := range group {
			if found {
				member.ToldRank = member.PostRank
			}
			member.PostKey = ""
		}
		rest = append(rest, group...)
	}
	return again, rest, nil
}

// rankChanges returns who has another rank than the admins know of. Those who
// went up have the order of the list: the highest rank first, and in a rank the
// first name of an account, with the members without one last.
func (k *rankKeeper) rankChanges(ctx context.Context, members []*database.MemberRank) (up, down []rankChange, err error) {
	for _, member := range members {
		if member.Rank == member.ToldRank {
			continue
		}
		accounts, err := k.store.AccountsByDiscordID(ctx, member.DiscordUserID)
		if err != nil {
			return nil, nil, fmt.Errorf("load accounts: %w", err)
		}
		change := rankChange{MemberRank: member, icon: k.icons.before(member.Rank)}
		for _, account := range accounts {
			change.accounts = append(change.accounts, devplayers.AccountName(account.RSN))
		}
		if change.isUp() {
			up = append(up, change)
		} else {
			down = append(down, change)
		}
	}
	slices.SortStableFunc(up, func(a, b rankChange) int {
		if a.Rank != b.Rank {
			return b.Rank - a.Rank
		}
		if len(a.accounts) == 0 || len(b.accounts) == 0 {
			return min(len(b.accounts), 1) - min(len(a.accounts), 1)
		}
		return strings.Compare(strings.ToLower(a.accounts[0]), strings.ToLower(b.accounts[0]))
	})
	return up, down, nil
}

// sendRankPost sends a post, unless the rank of one of its members is another one
// by now. Then the next round makes a new one.
func (k *rankKeeper) sendRankPost(ctx context.Context, guild *database.Guild, post rankPost) error {
	key := post.key
	if key == "" {
		key = rand.Text()[:maxNonceLength]
	}
	after := snowflake(-clockMargin)
	members := make([]*database.MemberRank, len(post.changes))
	for i, change := range post.changes {
		change.PostKey, change.PostRank, change.PostChannelID, change.PostAfter = key, change.Rank, guild.LogChannelID, after
		members[i] = change.MemberRank
	}
	if ok, err := k.store.BeginRankPost(ctx, members); err != nil || !ok {
		if err == nil {
			k.publishSoon()
		}
		return err
	}
	send := func(card *discordgo.MessageEmbed, files func() []*discordgo.File) error {
		return patiently(ctx, func() error {
			return k.api.sendOnce(ctx, guild.LogChannelID, key, &discordgo.MessageSend{
				Embeds: []*discordgo.MessageEmbed{card},
				Files:  files(),
				Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					discordgo.Button{Label: "Updated in game", Style: discordgo.SuccessButton, CustomID: rankDoneButton + key},
				}}},
			})
		})
	}
	var err error
	if len(post.changes) == 1 {
		err = withoutRefusedPicture(rankChangeCard(post.changes[0]), ranks.Get(post.changes[0].Rank), send)
	} else {
		err = send(newRanksCard(post.changes), func() []*discordgo.File { return nil })
	}
	if err != nil {
		return fmt.Errorf("post a change of rank: %w", err)
	}
	return k.store.FinishRankPost(context.WithoutCancel(ctx), guild.GuildID, key)
}

// isPosted reports whether the post that the bot began earlier is on Discord. A
// post without its button is not found, but then the click finished it.
func (k *rankKeeper) isPosted(ctx context.Context, member *database.MemberRank) (bool, error) {
	for after := member.PostAfter; ; {
		var messages []*discordgo.Message
		err := patiently(ctx, func() (err error) {
			messages, err = k.api.rankMessagesAfter(ctx, member.PostChannelID, after)
			return err
		})
		if err != nil || len(messages) == 0 {
			return false, err
		}
		for _, message := range messages {
			if k.api.isOwn(message) && hasButton(message, rankDoneButton+member.PostKey) {
				return true, nil
			}
			if compareIDs(message.ID, after) > 0 {
				after = message.ID
			}
		}
	}
}

func hasButton(message *discordgo.Message, customID string) bool {
	for _, component := range message.Components {
		row, ok := component.(*discordgo.ActionsRow)
		if ok && slices.ContainsFunc(row.Components, func(c discordgo.MessageComponent) bool {
			button, ok := c.(*discordgo.Button)
			return ok && button.CustomID == customID
		}) {
			return true
		}
	}
	return false
}

func rankChangeCard(change rankChange) *discordgo.MessageEmbed {
	from, to := ranks.Get(change.ToldRank), ranks.Get(change.Rank)
	title := "⬆️ New rank: " + to.Name
	if !change.isUp() {
		title = "⬇️ Lower rank: " + to.Name
	}
	inGame := "No account here, ask for the name in the game"
	if len(change.accounts) > 0 {
		inGame = fmt.Sprintf("Give %s this rank in the game", codeNames(change.accounts))
	}
	return &discordgo.MessageEmbed{
		Title:       title,
		Description: truncateRunes(fmt.Sprintf("%s was %s\n%s", memberLabel(change.DiscordUserID), from.Name, inGame), maxRankText),
		Color:       to.Color,
	}
}

// maxRankText is the most text in a post about ranks. Discord allows 4096.
const maxRankText = 4000

const newRanksIntro = "Give them in the game:"

// newRanksCard lists several members who went up, in the order of rankChanges.
func newRanksCard(up []rankChange) *discordgo.MessageEmbed {
	text := newRanksIntro
	for i, change := range up {
		text += rankLine(up, i, change)
	}
	return &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("⬆️ %d new ranks", len(up)),
		Description: text,
		Color:       ranks.Get(up[0].Rank).Color,
	}
}

// rankLine returns what a member adds to a list: their line, with the name of the
// rank above the first one.
func rankLine(list []rankChange, i int, change rankChange) string {
	line := memberLabel(change.DiscordUserID) + " has no account here, ask for the name"
	if len(change.accounts) > 0 {
		line = codeNames(change.accounts) + " " + memberLabel(change.DiscordUserID)
	}
	if i == 0 || list[i-1].Rank != change.Rank {
		line = "\n" + change.icon + "**" + ranks.Get(change.Rank).Name + "**\n" + line
	}
	return "\n" + line
}

// splitRankChanges divides the members who went up over as many lists as are
// needed to fit in a message.
func splitRankChanges(up []rankChange) [][]rankChange {
	var parts [][]rankChange
	var part []rankChange
	length := 0
	for _, change := range up {
		added := utf8.RuneCountInString(rankLine(part, len(part), change))
		if len(part) > 0 && length+added > maxRankText {
			parts = append(parts, part)
			part, length = nil, 0
			added = utf8.RuneCountInString(rankLine(part, 0, change))
		}
		if len(part) == 0 {
			length = utf8.RuneCountInString(newRanksIntro)
		}
		part = append(part, change)
		length += added
	}
	if len(part) > 0 {
		parts = append(parts, part)
	}
	return parts
}

// withoutRefusedPicture sends a card with the picture of a rank, and without it
// if Discord refuses that. files makes the files to send along.
func withoutRefusedPicture(card *discordgo.MessageEmbed, rank ranks.Rank, send func(card *discordgo.MessageEmbed, files func() []*discordgo.File) error) error {
	const name = "rank.png"
	png, err := rank.PNG()
	if err == nil {
		withPicture := *card
		withPicture.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: "attachment://" + name}
		err = send(&withPicture, func() []*discordgo.File {
			return []*discordgo.File{{Name: name, ContentType: "image/png", Reader: bytes.NewReader(png)}}
		})
		if err == nil || !isRefused(err) || hasCode(err, discordgo.ErrCodeUnknownChannel, discordgo.ErrCodeMissingAccess) {
			return err
		}
	}
	if withoutErr := send(card, func() []*discordgo.File { return nil }); withoutErr != nil {
		return withoutErr
	}
	log.Printf("Sent a card without the picture of the rank %s: %v", rank.Name, err)
	return nil
}

// handleRankDone answers the button on a rank-up post. It needs nothing that is
// stored, so it also works for old posts.
func (b *Bot) handleRankDone(s *discordgo.Session, i *discordgo.InteractionCreate, postKey string) {
	if i.Member == nil || i.Member.User == nil || i.Member.Permissions&discordgo.PermissionAdministrator == 0 {
		respondError(s, i.Interaction, errAdminsOnly)
		return
	}
	ctx, cancel := cmdContext()
	defer cancel()
	if err := b.api.updateClicked(ctx, i.Interaction, fmt.Sprintf("✅ Updated in game by <@%s>", i.Member.User.ID)); err != nil {
		log.Printf("Failed to answer a click (%s): %v", interactionLabel(i.Interaction), err)
	}
	// The bot may not know that this post arrived, and could not find it without its button.
	if err := b.ranks.store.FinishRankPost(ctx, i.GuildID, postKey); err != nil {
		log.Printf("[Guild %s] Failed to store that a rank-up post arrived: %v", i.GuildID, err)
	}
}
