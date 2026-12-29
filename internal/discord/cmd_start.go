package discord

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
)

func (b *Bot) startCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "start",
			Description:              "Start weekly BOTW and SOTW competitions",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
		},
		Handler: b.handleStart,
	}
}

func (b *Bot) handleStart(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if _, ok := requireAdmin(s, i); !ok {
		return
	}

	// Respond at once, within the 3s window of Discord; all other work runs in the goroutine.
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: "⏳ Starting the weekly competitions. Looking up every account can take a few minutes...",
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	}); err != nil {
		log.Printf("Failed to respond to start interaction: %v", err)
		return
	}

	b.wg.Go(func() { b.runStartAndReport(s, i) })
}

func (b *Bot) runStartAndReport(s *discordgo.Session, i *discordgo.InteractionCreate) {
	started, err := b.eventService.StartWeek(b.running, i.GuildID)
	var running *competition.WeekRunningError
	if errors.As(err, &running) {
		editDeferredContent(s, i.Interaction, alreadyRunningText(running.Ends))
		return
	}
	title, description, color := startReport(started, err)
	log.Printf("[Guild %s] /start: %s %s", i.GuildID, title, description)
	editDeferredContent(s, i.Interaction, fmt.Sprintf("**%s**\n%s", title, description))

	ctx, cancel := cmdContext()
	defer cancel()
	guild, err := b.guildService.Guild(ctx, i.GuildID)
	if err != nil {
		log.Printf("[Guild %s] No admin log for /start: %v", i.GuildID, err)
	} else {
		if actor, ok := interactionActor(i); ok {
			by := "Requested by"
			if started != nil {
				by = "Started by"
			}
			description += fmt.Sprintf("\n\n%s: <@%s>", by, actor.ID)
		}
		sendStartLog(s, guild.LogChannelID, title, description, color)
	}
	if started == nil {
		return
	}
	b.leaderboardService.RefreshLeaderboards(ctx, i.GuildID)
	if guild == nil {
		return
	}
	for _, event := range started.Events {
		if err := b.initializerService.RenameCategoryForEvent(ctx, guild, event.Type, event); err != nil {
			log.Printf("Failed to rename %s category: %v", event.Type, err)
		}
	}
}

func alreadyRunningText(ends time.Time) string {
	if clock.Now().Before(ends) {
		return fmt.Sprintf("⏰ The Boss and the Skill of the Week are already running, until <t:%d:F>.", ends.Unix())
	}
	return fmt.Sprintf("⏰ The Boss and the Skill of the Week ended <t:%d:F>. The bot starts the next ones by itself.", ends.Unix())
}

// startReport tells the result of StartWeek, for the admin and for the admin log.
func startReport(started *competition.StartedWeek, err error) (title, description string, color int) {
	if err != nil {
		return "⚠️ Competitions Not Started", fmt.Sprintf("Nothing was started, because %v. You can try `/start` again.", err), 0xFF6600
	}
	var text strings.Builder
	for _, event := range started.Events {
		fmt.Fprintf(&text, "**%s:** %s (Week %d)\n", strings.ToUpper(string(event.Type)), event.MetricJSONID, event.WeekNumber)
	}
	fmt.Fprintf(&text, "**Ends:** <t:%d:F>", started.Events[0].EndTime.Unix())
	if len(started.NotFound) > 0 {
		fmt.Fprintf(&text, "\n\n**Not found on the hiscores, so without a start value yet:** %s", rsnPreview(started.NotFound))
	}
	return "✅ Competitions Started", text.String(), 0x00AA00
}
