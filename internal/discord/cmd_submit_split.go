package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/splits"
	"osrs-events/internal/usererr"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) submitSplitCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "submit-split",
			Description: "Send in a drop that you split with clan members",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "value",
					Description: "The total value of the drop, like 45m or 1.2b",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionAttachment,
					Name:        "attachment",
					Description: "Screenshot that shows the drop and the split",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "drop",
					Description: "What the drop was, like Twisted bow",
				},
			},
		},
		Handler: b.handleSubmitSplit,
	}
}

func (b *Bot) handleSubmitSplit(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.GuildID == "" {
		respondError(s, i.Interaction, errNotInServer)
		return
	}
	if err := respondDeferred(s, i.Interaction); err != nil {
		log.Printf("Failed to defer submit-split interaction: %v", err)
		return
	}
	b.wg.Go(func() {
		ctx, cancel := cmdContext()
		defer cancel()
		split, err := b.submitSplit(ctx, i)
		switch {
		case errors.Is(err, splits.ErrPointsNotStarted):
			editDeferredError(s, i.Interaction, "Not sent in", splitsBeforeStart(b.pointsService.Start()))
		case errors.Is(err, splits.ErrNotSignedUp):
			editDeferredContent(s, i.Interaction, "You are not signed up yet. Join with `/add`.")
		case err != nil:
			editDeferredError(s, i.Interaction, "Not sent in", err)
		default:
			editDeferredCard(s, i.Interaction, sentInCard("Your split waits for an admin", splitAnswer(split)))
		}
	})
}

func splitsBeforeStart(start time.Time) error {
	when := "have not started yet"
	if !start.IsZero() {
		when = "start " + countdown(start)
	}
	return usererr.New("splits give points, and those %s", when)
}

func (b *Bot) submitSplit(ctx context.Context, i *discordgo.InteractionCreate) (*database.Split, error) {
	senderID, senderName := interactionUserAndDisplayName(i)
	if err := b.splitService.CheckSender(ctx, i.GuildID, senderID); err != nil {
		return nil, err
	}
	data := i.ApplicationCommandData()
	text := func(option string) string {
		if o := data.GetOption(option); o != nil {
			return o.StringValue()
		}
		return ""
	}
	value, err := splits.ParseValue(text("value"))
	if err != nil {
		return nil, err
	}
	screenshot, err := screenshotOf(data)
	if err != nil {
		return nil, err
	}
	split, err := b.splitService.Submit(ctx, splits.Submission{
		GuildID:       i.GuildID,
		DropName:      text("drop"),
		Value:         value,
		Member:        database.ProofMember{DiscordUserID: senderID, DisplayName: senderName},
		ScreenshotURL: screenshot.URL,
	})
	if err != nil {
		return nil, err
	}
	log.Printf("[Guild %s] Split %d of %d sent in by %s", i.GuildID, split.ID, split.Value, senderID)
	return split, nil
}

func splitAnswer(split *database.Split) string {
	name := ""
	if split.DropName != "" {
		name = "**" + escapeMarkdown(split.DropName) + "**"
	}
	return joinParts(name, splitValue(split), pointsWon(competition.SplitPoints(split.Value)))
}

func splitTitle(split *database.Split) string {
	if split.DropName == "" {
		return "Drop split"
	}
	return "Drop split: " + split.DropName
}

// splitValue also shows the full amount, so that a typing mistake stands out.
func splitValue(split *database.Split) string {
	return fmt.Sprintf("%s (%s gp)", splits.FormatValue(split.Value), formatNumber(split.Value))
}
