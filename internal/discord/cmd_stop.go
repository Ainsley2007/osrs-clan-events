package discord

import (
	"errors"
	"fmt"
	"log"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/database"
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

	ctx, cancel := cmdContext()
	defer cancel()

	activeBOTWEvents, err := b.eventService.ActiveEvents(ctx, i.GuildID, database.EventTypeBOTW)
	if err != nil {
		respondError(s, i.Interaction, fmt.Errorf("get BOTW events: %w", err))
		return
	}

	activeSOTWEvents, err := b.eventService.ActiveEvents(ctx, i.GuildID, database.EventTypeSOTW)
	if err != nil {
		respondError(s, i.Interaction, fmt.Errorf("get SOTW events: %w", err))
		return
	}

	if len(activeBOTWEvents) == 0 && len(activeSOTWEvents) == 0 {
		respondError(s, i.Interaction, errors.New("no active competitions to stop"))
		return
	}

	// Build stopped events for logging (detailed info goes to logging channel only)
	var stoppedEvents []string
	for _, event := range activeBOTWEvents {
		stoppedEvents = append(stoppedEvents, fmt.Sprintf("**BOTW:** %s (Week %d)", event.MetricJSONID, event.WeekNumber))
	}
	for _, event := range activeSOTWEvents {
		stoppedEvents = append(stoppedEvents, fmt.Sprintf("**SOTW:** %s (Week %d)", event.MetricJSONID, event.WeekNumber))
	}

	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: "✅ Weekly competitions stopped successfully!",
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	}); err != nil {
		log.Printf("Failed to respond to interaction: %v", err)
	}

	// Do heavy work asynchronously (completing events, leaderboard updates, logging)
	goSafe("stop", func() {
		ctx, cancel := cmdContext()
		defer cancel()
		var botwPointsAwarded, sotwPointsAwarded int

		for _, event := range activeBOTWEvents {
			if err := b.eventService.CompleteEvent(ctx, event); err != nil {
				log.Printf("Failed to complete BOTW event: %v", err)
				continue
			}
			count, err := b.snapshotService.CountSnapshotsForEvent(ctx, event.ID)
			if err != nil {
				log.Printf("Failed to count BOTW snapshots for event %d: %v", event.ID, err)
			} else {
				botwPointsAwarded = count
			}
		}

		for _, event := range activeSOTWEvents {
			if err := b.eventService.CompleteEvent(ctx, event); err != nil {
				log.Printf("Failed to complete SOTW event: %v", err)
				continue
			}
			count, err := b.snapshotService.CountSnapshotsForEvent(ctx, event.ID)
			if err != nil {
				log.Printf("Failed to count SOTW snapshots for event %d: %v", event.ID, err)
			} else {
				sotwPointsAwarded = count
			}
		}

		if len(activeBOTWEvents) > 0 || len(activeSOTWEvents) > 0 {
			b.leaderboardService.RefreshLeaderboards(ctx, i.GuildID)
		}

		stoppedBy := ""
		if actor, ok := interactionActor(i); ok {
			stoppedBy = actor.ID
		}

		guild, err := b.guildService.Guild(ctx, i.GuildID)
		if err == nil && guild.LogChannelID != "" {
			sendCompetitionStoppedLog(s, guild.LogChannelID, stoppedEvents, botwPointsAwarded, sotwPointsAwarded, stoppedBy)
		}
	})
}
