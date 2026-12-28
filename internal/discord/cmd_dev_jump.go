package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

const botTimeFormat = "Monday 2 January 2006 15:04 MST"

func (b *Bot) devJumpCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "dev-jump",
			Description:              "Move the clock of the dev bot forward (admin only)",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{{
				Type:        discordgo.ApplicationCommandOptionString,
				Name:        "to",
				Description: "The next Friday (polls open) or Sunday (new week starts), 00:00 UTC",
				Required:    true,
				Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Friday", Value: "friday"},
					{Name: "Sunday", Value: "sunday"},
				},
			}},
		},
		Handler: b.handleDevJump,
	}
}

func (b *Bot) handleDevJump(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.GuildID == "" {
		respondError(s, i.Interaction, errors.New("this command can only be used in a server"))
		return
	}
	actor, ok := requireAdmin(s, i)
	if !ok {
		return
	}
	day := time.Sunday
	if i.ApplicationCommandData().Options[0].StringValue() == "friday" {
		day = time.Friday
	}
	if err := respondDeferred(s, i.Interaction, "⏳ Jumping..."); err != nil {
		log.Printf("Failed to defer dev-jump interaction: %v", err)
		return
	}

	b.wg.Go(func() {
		ctx, cancel := cmdContext()
		defer cancel()
		running, err := b.runningEvents(ctx, i.GuildID)
		if err != nil {
			editDeferredWithError(s, i.Interaction, err)
			return
		}
		now, err := b.devClock.JumpTo(day)
		if err != nil {
			editDeferredWithError(s, i.Interaction, err)
			return
		}
		log.Printf("[Guild %s] %s moved the bot's clock to %s", i.GuildID, actor.ID, now.Format(botTimeFormat))
		editDeferredContent(s, i.Interaction, fmt.Sprintf("🕒 For the bot it is now **%s**.\n%s",
			clock.Now().Format(botTimeFormat), afterJump(day, now, running)))
		b.logAction(ctx, i.GuildID, fmt.Sprintf("🕒 <@%s> moved the bot's clock to **%s**.", actor.ID, now.Format(botTimeFormat)))
	})
}

func (b *Bot) runningEvents(ctx context.Context, guildID string) ([]*database.Event, error) {
	var running []*database.Event
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		events, err := b.eventService.ActiveEvents(ctx, guildID, eventType)
		if err != nil {
			return nil, fmt.Errorf("load the running %s: %w", eventDisplayName(eventType), err)
		}
		running = append(running, events...)
	}
	return running, nil
}

// afterJump tells what the scheduler does next, now that a jump to day made it
// now for the bot.
func afterJump(day time.Weekday, now time.Time, running []*database.Event) string {
	if len(running) == 0 {
		return "No week is running, so nothing happens. Use `/start` to start one."
	}
	if day == time.Sunday {
		return "Within a minute the polls close and the new week starts, with the `/force-next` pick, else the winner of the poll, else a random draw."
	}
	for _, event := range running {
		if !event.EndTime.After(now) {
			return "Within a minute the running week ends and a new one starts. Then the polls for the week after that open."
		}
	}
	return "Within a minute the polls for the next week open. `/dev-jump` to Sunday closes them."
}
