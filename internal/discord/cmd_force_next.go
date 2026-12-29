package discord

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/database"
)

const maxAutocompleteChoices = 25 // Discord's limit

func (b *Bot) forceNextCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "force-next",
			Description:              "Choose next week's boss or skill yourself; this beats the poll (admin only)",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:         discordgo.ApplicationCommandOptionString,
					Name:         "boss",
					Description:  "Next Boss of the Week",
					Autocomplete: true,
				},
				{
					Type:         discordgo.ApplicationCommandOptionString,
					Name:         "skill",
					Description:  "Next Skill of the Week",
					Autocomplete: true,
				},
			},
		},
		Handler: b.handleForceNext,
	}
}

// forceNextEventType maps a /force-next option to the competition it sets.
func forceNextEventType(option string) database.EventType {
	if option == "boss" {
		return database.EventTypeBOTW
	}
	return database.EventTypeSOTW
}

func (b *Bot) handleForceNext(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.GuildID == "" {
		respondError(s, i.Interaction, errors.New("this command can only be used in a server"))
		return
	}
	actor, ok := requireAdmin(s, i)
	if !ok {
		return
	}
	options := i.ApplicationCommandData().Options
	if len(options) == 0 {
		respondError(s, i.Interaction, errors.New("choose a boss, a skill or both"))
		return
	}
	if err := respondDeferred(s, i.Interaction, "⏳ Saving..."); err != nil {
		log.Printf("Failed to defer force-next interaction: %v", err)
		return
	}

	b.wg.Go(func() {
		ctx, cancel := cmdContext()
		defer cancel()
		var lines, logged []string
		for _, opt := range options {
			eventType := forceNextEventType(opt.Name)
			forced, err := b.voteService.ForceNext(ctx, i.GuildID, eventType, opt.StringValue())
			if err != nil {
				log.Printf("Command failed (%s): force %s: %v", interactionLabel(i.Interaction), opt.Name, err)
				lines = append(lines, fmt.Sprintf("❌ %s: %v", eventDisplayName(eventType), err))
				continue
			}
			lines = append(lines, fmt.Sprintf("✅ Next %s: **%s**, starting <t:%d:F>", eventDisplayName(eventType), forced.MetricJSONID, forced.WeekStart.Unix()))
			logged = append(logged, fmt.Sprintf("👑 <@%s> forced the next %s: **%s**, starting <t:%d:F>.",
				actor.ID, eventDisplayName(eventType), forced.MetricJSONID, forced.WeekStart.Unix()))
		}
		editDeferredContent(s, i.Interaction, strings.Join(lines, "\n"))
		for _, line := range logged {
			b.logAction(ctx, i.GuildID, line)
		}
	})
}

func (b *Bot) handleForceNextAutocomplete(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := cmdContext()
	defer cancel()

	var choices []*discordgo.ApplicationCommandOptionChoice
	for _, opt := range i.ApplicationCommandData().Options {
		if !opt.Focused {
			continue
		}
		names, err := b.voteService.MetricNames(ctx, forceNextEventType(opt.Name))
		if err != nil {
			log.Printf("Autocomplete failed (%s): %v", interactionLabel(i.Interaction), err)
		}
		choices = metricChoices(names, opt.StringValue())
	}
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionApplicationCommandAutocompleteResult,
		Data: &discordgo.InteractionResponseData{Choices: choices},
	}); err != nil {
		log.Printf("Failed to respond to interaction: %v", err)
	}
}

// metricChoices returns the names that contain typed, up to Discord's limit.
func metricChoices(names []string, typed string) []*discordgo.ApplicationCommandOptionChoice {
	choices := []*discordgo.ApplicationCommandOptionChoice{}
	for _, name := range names {
		if len(choices) == maxAutocompleteChoices {
			break
		}
		if strings.Contains(strings.ToLower(name), strings.ToLower(strings.TrimSpace(typed))) {
			choices = append(choices, &discordgo.ApplicationCommandOptionChoice{Name: name, Value: name})
		}
	}
	return choices
}
