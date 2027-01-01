package discord

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/usererr"

	"github.com/bwmarrin/discordgo"
)

const maxPBCategoryAutocompleteChoices = 25

func (b *Bot) submitPBCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "submit-pb",
			Description: "Send in a PB",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:         discordgo.ApplicationCommandOptionString,
					Name:         "category",
					Description:  "What the PB is for",
					Required:     true,
					Autocomplete: true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionAttachment,
					Name:        "attachment",
					Description: "Screenshot that shows the time",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "time",
					Description: "The time in the game, like 01:23.40 or 1:02:03.40",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "teammates",
					Description: "Tag your teammates with @, at most 4",
					Required:    false,
				},
			},
		},
		Handler: b.handleSubmitPB,
	}
}

func (b *Bot) handleSubmitPB(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.GuildID == "" {
		respondError(s, i.Interaction, errNotInServer)
		return
	}

	if err := respondDeferred(s, i.Interaction); err != nil {
		log.Printf("Failed to defer submit-pb interaction: %v", withoutLink(withoutLink(err)))
		return
	}

	submission, category, err := b.submitPB(i)
	if err != nil {
		editDeferredError(s, i.Interaction, "Not sent in", err)
		return
	}
	log.Printf("[Guild %s] PB submission %d queued: %s %s by %s (%s)", i.GuildID, submission.ID, category.Slug, derefString(submission.TimeText), submission.DisplayName, submission.DiscordUserID)
	text := pbLine(submission, category)
	if pb.MissesTeammates(submission, category) {
		text += "\n⚠️ No teammates tagged, so only you get points. Forgot them? Send it in again"
	}
	editDeferredCard(s, i.Interaction, sentInCard("Your PB awaits admin approval", text))
}

func (b *Bot) submitPB(i *discordgo.InteractionCreate) (*database.PBSubmission, *database.PBCategory, error) {
	data := i.ApplicationCommandData()
	categoryOpt := data.GetOption("category")
	timeOpt := data.GetOption("time")
	if categoryOpt == nil || timeOpt == nil {
		return nil, nil, errors.New("missing required options")
	}
	screenshot, err := screenshotOf(data)
	if err != nil {
		return nil, nil, err
	}
	userID, displayName := interactionUserAndDisplayName(i)
	teammatesRaw := ""
	if teammatesOpt := data.GetOption("teammates"); teammatesOpt != nil {
		teammatesRaw = teammatesOpt.StringValue()
	}
	teammates, err := b.resolvePBTeammates(i.GuildID, userID, teammatesRaw)
	if err != nil {
		return nil, nil, err
	}

	ctx, cancel := cmdContext() // after the requests to Discord, which can take long
	defer cancel()
	timeText := timeOpt.StringValue()
	return b.pbService.SubmitPB(ctx, &pb.SubmissionInput{
		GuildID:       i.GuildID,
		CategorySlug:  categoryOpt.StringValue(),
		DiscordUserID: userID,
		DisplayName:   displayName,
		Teammates:     teammates,
		TimeText:      &timeText,
		ProofURL:      screenshot.URL,
	})
}

// sentInCard tells a member that their proof waits. It looks like the post that
// the admins see.
func sentInCard(title, text string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{Title: "⏳ " + title, Description: text, Color: colorWaiting}
}

func (b *Bot) handlePBCategoryAutocomplete(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := cmdContext()
	defer cancel()

	categories, err := b.pbService.ActivePBCategories(ctx)
	if err != nil {
		if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionApplicationCommandAutocompleteResult,
			Data: &discordgo.InteractionResponseData{Choices: []*discordgo.ApplicationCommandOptionChoice{}},
		}); err != nil {
			log.Printf("Failed to respond to interaction: %v", withoutLink(withoutLink(err)))
		}
		return
	}

	query := pbCategoryAutocompleteQuery(i.ApplicationCommandData().Options)
	choices := pbCategoryAutocompleteChoices(categories, query)

	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionApplicationCommandAutocompleteResult,
		Data: &discordgo.InteractionResponseData{Choices: choices},
	}); err != nil {
		log.Printf("Failed to respond to interaction: %v", withoutLink(withoutLink(err)))
	}
}

func pbCategoryAutocompleteQuery(options []*discordgo.ApplicationCommandInteractionDataOption) string {
	for _, opt := range options {
		if opt == nil || !opt.Focused || opt.Name != "category" {
			continue
		}
		if opt.Type != discordgo.ApplicationCommandOptionString {
			return ""
		}
		return opt.StringValue()
	}
	return ""
}

// pbCategoryAutocompleteChoices finds the names with the text in them: first those
// that start with it.
func pbCategoryAutocompleteChoices(categories []*database.PBCategory, query string) []*discordgo.ApplicationCommandOptionChoice {
	query = strings.ToLower(strings.TrimSpace(query))

	matches := make([]*database.PBCategory, 0, len(categories))
	for _, category := range categories {
		if category == nil || !category.IsActive {
			continue
		}
		if !strings.Contains(strings.ToLower(category.DisplayName), query) {
			continue
		}
		matches = append(matches, category)
	}

	slices.SortFunc(matches, func(a, b *database.PBCategory) int {
		nameA, nameB := strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)
		startsA, startsB := strings.HasPrefix(nameA, query), strings.HasPrefix(nameB, query)
		if startsA != startsB {
			if startsA {
				return -1
			}
			return 1
		}
		return strings.Compare(nameA, nameB)
	})

	choices := make([]*discordgo.ApplicationCommandOptionChoice, 0, min(len(matches), maxPBCategoryAutocompleteChoices))
	for _, category := range matches {
		if len(choices) >= maxPBCategoryAutocompleteChoices {
			break
		}
		choices = append(choices, &discordgo.ApplicationCommandOptionChoice{
			Name:  category.DisplayName,
			Value: category.Slug,
		})
	}
	return choices
}

// screenshotOf returns the picture that came with a command.
func screenshotOf(data discordgo.ApplicationCommandInteractionData) (*discordgo.MessageAttachment, error) {
	option := data.GetOption("attachment")
	if option == nil || data.Resolved == nil {
		return nil, errors.New("attachment option missing")
	}
	attachment := data.Resolved.Attachments[fmt.Sprintf("%v", option.Value)]
	if attachment == nil {
		return nil, errors.New("failed to resolve attachment")
	}
	if kind := strings.ToLower(attachment.ContentType); kind != "" && !strings.HasPrefix(kind, "image/") {
		return nil, usererr.Error("that file is not a picture")
	}
	return attachment, nil
}

func interactionUserAndDisplayName(i *discordgo.InteractionCreate) (string, string) {
	if i.Member != nil && i.Member.User != nil {
		userID := i.Member.User.ID
		if strings.TrimSpace(i.Member.Nick) != "" {
			return userID, i.Member.Nick
		}
		if strings.TrimSpace(i.Member.User.GlobalName) != "" {
			return userID, i.Member.User.GlobalName
		}
		return userID, i.Member.User.Username
	}
	if i.User != nil {
		if strings.TrimSpace(i.User.GlobalName) != "" {
			return i.User.ID, i.User.GlobalName
		}
		return i.User.ID, i.User.Username
	}
	return "", "Unknown User"
}
