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

// maxSplitTags is the most members that the sender can tag.
const maxSplitTags = 9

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
					Description: "Screenshot of the drop and the split",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "with",
					Description: "@ tag the 1 to 9 clan members you shared it with",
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
	tagged, err := b.splitMembers(ctx, i.GuildID, senderID, text("with"))
	if err != nil {
		return "", err
	}
	split, notSignedUp, err := b.splitService.Submit(ctx, splits.Submission{
		GuildID:       i.GuildID,
		DropName:      text("drop"),
		Value:         value,
		Members:       append([]database.ProofMember{{DiscordUserID: senderID, DisplayName: senderName}}, tagged...),
		ScreenshotURL: screenshot.URL,
	})
	if err != nil {
		return "", err
	}
	log.Printf("[Guild %s] Split %d of %d sent in by %s", i.GuildID, split.ID, split.Value, senderID)
	return splitAnswer(split, notSignedUp), nil
}

// splitMembers returns the members who are tagged in text.
func (b *Bot) splitMembers(ctx context.Context, guildID, senderID, text string) ([]database.ProofMember, error) {
	ids := parseDiscordMentionIDs(text)
	if len(ids) == 0 {
		return nil, errors.New("tag the clan members you shared it with, like `@Ada @Bram`")
	}
	if len(ids) > maxSplitTags {
		return nil, fmt.Errorf("you can tag at most %d members", maxSplitTags)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == senderID {
			return nil, errors.New("tag only the others, you are in it already")
		}
		if seen[id] {
			return nil, fmt.Errorf("<@%s> is tagged twice", id)
		}
		seen[id] = true
	}
	var members []database.ProofMember
	for _, id := range ids {
		member, err := b.session.GuildMember(guildID, id, discordgo.WithContext(ctx))
		if isNoMember(err) {
			return nil, fmt.Errorf("<@%s> is not in this server", id)
		}
		if err != nil {
			return nil, fmt.Errorf("could not look up <@%s>: %w", id, &apiError{err})
		}
		if member.User != nil && member.User.Bot {
			return nil, fmt.Errorf("<@%s> is a bot", id)
		}
		members = append(members, database.ProofMember{DiscordUserID: id, DisplayName: guildMemberDisplayName(member)})
	}
	return members, nil
}

func splitAnswer(split *database.Split, notSignedUp []database.ProofMember) string {
	answer := fmt.Sprintf("✅ Your split waits for an admin.\n**%s** · %s\nShared by %s\nAfter an admin approves: **%s each**",
		splitTitle(split), splitValue(split), mentions(split.Members), pointsWon(competition.SplitPoints(split.Value)))
	if len(notSignedUp) > 0 {
		answer += "\n⚠️ Not signed up: " + mentions(notSignedUp) + ". They get points if they join with `/add` before an admin approves."
	}
	return answer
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

func displayNames(members []database.ProofMember) string {
	var names []string
	for _, member := range members {
		names = append(names, escapeMarkdown(member.DisplayName))
	}
	return strings.Join(names, ", ")
}
