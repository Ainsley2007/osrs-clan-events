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

// postChanges tells the admins about each member whose rank changed. The key in
// the button of a post is stored before the post is sent, so that a post whose
// answer got lost can be found back.
func (k *rankKeeper) postChanges(ctx context.Context, guildID string) error {
	members, err := k.store.UntoldMemberRanks(ctx, guildID)
	if err != nil || len(members) == 0 {
		return err
	}
	guild, err := k.store.Guild(ctx, guildID)
	if err != nil || guild.LogChannelID == "" {
		return err // without a channel the changes wait
	}
	for i, member := range members {
		if i > 0 {
			if err := sleep(ctx, postPause); err != nil {
				return err
			}
		}
		if err := k.postChange(ctx, guild.LogChannelID, member); err != nil {
			return err
		}
	}
	return nil
}

func (k *rankKeeper) postChange(ctx context.Context, logChannelID string, member *database.MemberRank) error {
	if member.PostKey != "" {
		found, err := k.isPosted(ctx, member)
		if err != nil && (!isRefused(err) || member.PostChannelID == logChannelID && !isGoneErr(err)) {
			return fmt.Errorf("look for an earlier post: %w", err)
		}
		if found {
			if err := k.store.FinishRankPost(ctx, member.GuildID, member.PostKey); err != nil {
				return err
			}
			member.ToldRank, member.PostKey = member.PostRank, ""
		}
	}
	if member.Rank == member.ToldRank {
		return k.store.CancelRankPost(ctx, member.GuildID, member.PostKey)
	}
	accounts, err := k.store.AccountsByDiscordID(ctx, member.DiscordUserID)
	if err != nil {
		return fmt.Errorf("load accounts: %w", err)
	}
	if member.PostKey == "" || member.PostRank != member.Rank || member.PostChannelID != logChannelID {
		member.PostKey = rand.Text()[:maxNonceLength]
	}
	member.PostRank, member.PostChannelID, member.PostAfter = member.Rank, logChannelID, snowflake(-clockMargin)
	if ok, err := k.store.BeginRankPost(ctx, member); err != nil || !ok {
		return err
	}
	err = withoutRefusedPicture(rankChangeCard(member, accounts), ranks.Get(member.Rank), func(card *discordgo.MessageEmbed, files func() []*discordgo.File) error {
		return patiently(ctx, func() error {
			return k.api.sendOnce(ctx, logChannelID, member.PostKey, &discordgo.MessageSend{
				Embeds: []*discordgo.MessageEmbed{card},
				Files:  files(),
				Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					discordgo.Button{Label: "Updated in game", Style: discordgo.SuccessButton, CustomID: rankDoneButton + member.PostKey},
				}}},
			})
		})
	})
	if err != nil {
		return fmt.Errorf("post a change of rank: %w", err)
	}
	return k.store.FinishRankPost(context.WithoutCancel(ctx), member.GuildID, member.PostKey)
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

func rankChangeCard(member *database.MemberRank, accounts []*database.Account) *discordgo.MessageEmbed {
	from, to := ranks.Get(member.ToldRank), ranks.Get(member.Rank)
	title, back := "⬆️ New rank: "+to.Name, ""
	if member.Rank < member.ToldRank {
		title, back = "⬇️ Rank taken back: "+to.Name, "back "
	}
	inGame := "set the rank " + to.Name
	if len(accounts) > 0 {
		var names []string
		for _, account := range accounts {
			names = append(names, "`"+devplayers.AccountName(account.RSN)+"`")
		}
		list := names[0]
		if last := len(names) - 1; last > 0 {
			list = strings.Join(names[:last], ", ") + " and " + names[last]
		}
		inGame = fmt.Sprintf("give %s the rank %s", list, to.Name)
	}
	return &discordgo.MessageEmbed{
		Title: title,
		Description: truncateRunes(fmt.Sprintf("%s went from %s %sto **%s**.\n**In the game:** %s.",
			memberLabel(member.DiscordUserID), from.Name, back, to.Name, inGame), 4000),
		Color: to.Color,
	}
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
		respondSuccess(s, i.Interaction, "❌ Only administrators can use this button.")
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
