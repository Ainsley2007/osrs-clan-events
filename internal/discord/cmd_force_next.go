package discord

import (
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/database"
	"osrs-events/internal/usererr"
)

const maxAutocompleteChoices = 25 // Discord's limit

func (b *Bot) forceNextCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "force-next",
			Description:              "Choose next week's boss or skill (admins)",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:         discordgo.ApplicationCommandOptionString,
					Name:         "boss",
					Description:  "The next Boss of the Week",
					Autocomplete: true,
				},
				{
					Type:         discordgo.ApplicationCommandOptionString,
					Name:         "skill",
					Description:  "The next Skill of the Week",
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
	actor, ok := requireAdmin(s, i)
	if !ok {
		return
	}
	options := i.ApplicationCommandData().Options
	if len(options) == 0 {
		respondError(s, i.Interaction, usererr.Error("Choose a boss, a skill or both"))
		return
	}
	if err := respondDeferred(s, i.Interaction); err != nil {
		log.Printf("Failed to defer force-next interaction: %v", withoutLink(withoutLink(err)))
		return
	}

	b.wg.Go(func() {
		ctx, cancel := cmdContext()
		defer cancel()
		var lines, logged []string
		note := 0 // where the line about a vote that runs comes
		for _, opt := range options {
			eventType := forceNextEventType(opt.Name)
			forced, voteOpen, err := b.voteService.ForceNext(ctx, i.GuildID, eventType, opt.StringValue())
			if err != nil {
				log.Printf("Command failed (%s): force %s: %v", interactionLabel(i.Interaction), opt.Name, err)
				lines = append(lines, errorText(eventDisplayName(eventType), err))
				continue
			}
			lines = append(lines, fmt.Sprintf("✅ Next %s: **%s**, starts %s", eventDisplayName(eventType), forced.MetricJSONID, countdown(forced.WeekStart)))
			if voteOpen {
				note = len(lines)
			}
			logged = append(logged, fmt.Sprintf("👑 <@%s> picked the next %s: **%s**", actor.ID, eventDisplayName(eventType), forced.MetricJSONID))
		}
		if note > 0 {
			lines = slices.Insert(lines, note, "The vote is open already, your pick wins")
		}
		editDeferredContent(s, i.Interaction, strings.Join(slices.Compact(lines), "\n"))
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
		log.Printf("Failed to respond to interaction: %v", withoutLink(withoutLink(err)))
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
