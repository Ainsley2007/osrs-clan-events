package discord

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/competition"
)

func (b *Bot) stopCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "stop",
			Description:              "Stop all active competitions and award points",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
		},
		Handler: b.handleStop,
	}
}

func (b *Bot) handleStop(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if _, ok := requireAdmin(s, i); !ok {
		return
	}

	respondSuccess(s, i.Interaction, "⏳ Stopping the weekly competitions. Looking up every account can take a few minutes...")
	b.wg.Go(func() { b.runStopAndReport(s, i) })
}

func (b *Bot) runStopAndReport(s *discordgo.Session, i *discordgo.InteractionCreate) {
	stopped, err := b.eventService.StopWeek(b.running, i.GuildID)
	if errors.Is(err, competition.ErrNothingToStop) {
		editDeferredWithError(s, i.Interaction, err)
		return
	}
	title, description := stopReport(stopped, err)
	log.Printf("[Guild %s] /stop: %s %s", i.GuildID, title, description)
	editDeferredContent(s, i.Interaction, fmt.Sprintf("**%s**\n%s", title, description))

	ctx, cancel := cmdContext()
	defer cancel()
	by := "Requested by"
	if len(stopped) > 0 {
		by = "Stopped by"
	}
	if actor, ok := interactionActor(i); ok {
		description += fmt.Sprintf("\n\n%s: <@%s>", by, actor.ID)
	}
	if guild, err := b.guildService.Guild(ctx, i.GuildID); err != nil {
		log.Printf("[Guild %s] No admin log for /stop: %v", i.GuildID, err)
	} else {
		sendCompetitionStoppedLog(s, guild.LogChannelID, title, description)
	}
	if len(stopped) > 0 {
		b.leaderboardService.RefreshLeaderboards(ctx, i.GuildID)
	}
}

// stopReport tells the result of StopWeek, for the admin and for the admin log.
func stopReport(stopped []competition.StoppedEvent, err error) (title, description string) {
	const tryAgain = "You can try `/stop` again."
	if err != nil {
		return "⚠️ Competitions Not Stopped", fmt.Sprintf("Nothing was paid or stopped, because %v. The competitions keep running. %s", err, tryAgain)
	}
	var names, points []string
	for _, e := range stopped {
		kind := strings.ToUpper(string(e.Event.Type))
		if e.Err == nil {
			names = append(names, fmt.Sprintf("**%s:** %s (Week %d)", kind, e.Event.MetricJSONID, e.Event.WeekNumber))
		}
		points = append(points, fmt.Sprintf("- %s: %s", kind, e))
	}
	description = "**Points:**\n" + strings.Join(points, "\n")
	if len(names) > 0 {
		description = "**Stopped Competitions:**\n" + strings.Join(names, "\n") + "\n\n" + description
	}
	if len(names) < len(stopped) {
		return "⚠️ Not Every Competition Stopped", description + "\n\n" + tryAgain
	}
	return "🛑 Competitions Stopped", description
}
