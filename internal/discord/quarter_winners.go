package discord

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"

	"github.com/bwmarrin/discordgo"
)

// postWinners posts the winners of every quarter that closed and has no post
// yet. The bot never changes such a post, and does not post it again when it is
// gone.
func (b *eventBoard) postWinners(ctx context.Context, guild *database.Guild) error {
	// The week change does this too, but the post of a new week may come first.
	if err := b.points.SettleQuartersOf(ctx, guild.GuildID); err != nil {
		return fmt.Errorf("settle the quarter: %w", err)
	}
	due, posted, err := b.store.WinnersPosts(ctx, guild.GuildID)
	if err != nil {
		return fmt.Errorf("load the quarters without a post: %w", err)
	}
	for _, name := range due {
		quarter, err := competition.ParseQuarter(name)
		if err != nil {
			return err
		}
		winners, err := b.points.QuarterWinners(ctx, guild.GuildID, quarter)
		if err != nil {
			return err
		}
		messageID, err := b.findWinners(ctx, guild.EventsChannelID, quarter, posted)
		if err != nil {
			return err
		}
		if messageID == "" {
			message, userIDs := winnersMessage(quarter, winners)
			sent, err := b.api.sendTo(ctx, guild.EventsChannelID, message, userIDs)
			if err != nil {
				return fmt.Errorf("post the winners of %s: %w", name, err)
			}
			messageID = sent.ID
		}
		// It is on Discord, so this must be saved also when ctx has timed out.
		if err := b.store.SaveWinnersPost(context.WithoutCancel(ctx), guild.GuildID, name, messageID); err != nil {
			return fmt.Errorf("save the post about the winners of %s: %w", name, err)
		}
		posted = append(posted, messageID)
		log.Printf("[Guild %s] Posted the winners of %s", guild.GuildID, name)
	}
	return nil
}

// cannotLookError means that the channel could not be read, so nothing was posted.
type cannotLookError struct{ err error }

func (e *cannotLookError) Error() string { return e.err.Error() }

func (e *cannotLookError) Unwrap() error { return e.err }

// findWinners looks for a post that the bot does not know of. It exists if the
// bot never got the answer to an earlier attempt.
func (b *eventBoard) findWinners(ctx context.Context, channelID string, quarter competition.Quarter, known []string) (string, error) {
	messages, err := b.api.latestMessages(ctx, channelID)
	if err != nil {
		return "", &cannotLookError{fmt.Errorf("look for an earlier post about the winners: %w", err)}
	}
	for _, message := range messages {
		title, _, _ := strings.Cut(containerText(message), "\n")
		if title == winnersTitle(quarter) && !slices.Contains(known, message.ID) && b.api.isOwn(message) {
			return message.ID, nil
		}
	}
	return "", nil
}

// containerText returns the first text in a message that is a container.
func containerText(message *discordgo.Message) string {
	for _, component := range message.Components {
		container, ok := component.(*discordgo.Container)
		if !ok {
			continue
		}
		for _, part := range container.Components {
			if text, ok := part.(*discordgo.TextDisplay); ok {
				return text.Content
			}
		}
	}
	return ""
}

func winnersTitle(quarter competition.Quarter) string {
	return fmt.Sprintf("## 🏆 Winners of Quarter %d", quarter.Number)
}

// winnersMessage builds the post and tells who it notifies. It is a container
// and not an embed, because a tag in an embed notifies nobody.
func winnersMessage(quarter competition.Quarter, winners []competition.QuarterWinner) (message *discordgo.MessageSend, userIDs []string) {
	lines := []string{winnersTitle(quarter)}
	for _, winner := range winners {
		lines = append(lines, "### "+placeEmoji(winner.Place)+" "+memberLabel(winner.DiscordUserID),
			pointsText(winner.Points)+" · +"+formatNumber(int64(winner.Bonus))+" extra")
		if _, isTest := devplayers.Name(winner.DiscordUserID); !isTest {
			userIDs = append(userIDs, winner.DiscordUserID)
		}
	}
	next := competition.QuarterOf(quarter.End())
	lines = append(lines, fmt.Sprintf("-# Quarter %d starts at zero. Everyone keeps their rank.", next.Number))
	return &discordgo.MessageSend{
		Flags: discordgo.MessageFlagsIsComponentsV2,
		Components: []discordgo.MessageComponent{discordgo.Container{
			AccentColor: ptr(0xFFD700),
			Components:  []discordgo.MessageComponent{discordgo.TextDisplay{Content: strings.Join(lines, "\n")}},
		}},
	}, userIDs
}
