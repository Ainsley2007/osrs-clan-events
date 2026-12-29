package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/splits"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) submitSplitCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "submit-split",
			Description: "Send in a drop that you shared with clan members, for points",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "value",
					Description: "Total value of the drop, like 45m or 1.2b",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionAttachment,
					Name:        "attachment",
					Description: "Screenshot that shows the drop and who you shared it with",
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
		respondError(s, i.Interaction, errors.New("this command can only be used in a server"))
		return
	}
	if err := respondDeferred(s, i.Interaction, "⏳ Sending in your split..."); err != nil {
		log.Printf("Failed to defer submit-split interaction: %v", err)
		return
	}
	b.wg.Go(func() {
		ctx, cancel := cmdContext()
		defer cancel()
		answer, err := b.submitSplit(ctx, i)
		switch {
		case errors.Is(err, splits.ErrPointsNotStarted):
			editDeferredContent(s, i.Interaction, "Splits pay points, and those have not started yet. "+pointsStartLine(b.pointsService.Start())+".")
		case errors.Is(err, splits.ErrNotSignedUp):
			editDeferredContent(s, i.Interaction, "You are not signed up yet. Join with `/add`.")
		case err != nil:
			editDeferredFailure(s, i.Interaction, "Not sent in", err)
		default:
			editDeferredContent(s, i.Interaction, answer)
		}
	})
}

func (b *Bot) submitSplit(ctx context.Context, i *discordgo.InteractionCreate) (answer string, err error) {
	senderID, senderName := interactionUserAndDisplayName(i)
	if err := b.splitService.CheckSender(ctx, i.GuildID, senderID); err != nil {
		return "", err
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
		return "", err
	}
	screenshot, err := getAttachmentOptionValue(data, data.GetOption("attachment"))
	if err != nil {
		return "", err
	}
	if kind := strings.ToLower(screenshot.ContentType); kind != "" && !strings.HasPrefix(kind, "image/") {
		return "", errors.New("that file is not a picture. Attach a screenshot of the drop and the split")
	}
	split, err := b.splitService.Submit(ctx, splits.Submission{
		GuildID:       i.GuildID,
		DropName:      text("drop"),
		Value:         value,
		Member:        database.ProofMember{DiscordUserID: senderID, DisplayName: senderName},
		ScreenshotURL: screenshot.URL,
	})
	if err != nil {
		return "", err
	}
	log.Printf("[Guild %s] Split %d of %d sent in by %s", i.GuildID, split.ID, split.Value, senderID)
	return splitAnswer(split), nil
}

func splitAnswer(split *database.Split) string {
	return fmt.Sprintf("✅ Your split waits for an admin.\n**%s** · %s\nAfter an admin approves, you get **%s**.",
		splitTitle(split), splitValue(split), pointsWon(competition.SplitPoints(split.Value)))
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
