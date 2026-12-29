package discord

import (
	"errors"
	"log"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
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
			Content: "⏳ Starting BOTW and SOTW. Looking up every account can take a few minutes...",
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	}); err != nil {
		log.Printf("Failed to respond to start interaction: %v", err)
		return
	}

	b.wg.Go(func() { b.runStartAndEditReply(s, i) })
}

func (b *Bot) runStartAndEditReply(s *discordgo.Session, i *discordgo.InteractionCreate) {
	botw, sotw, err := b.eventService.StartWeek(b.running, i.GuildID)
	if errors.Is(err, competition.ErrEventAlreadyRunning) {
		editDeferredWithError(s, i.Interaction, errors.New("⏰ the weekly competitions are already running! Use /stop first"))
		return
	}
	if err != nil {
		editDeferredFailure(s, i.Interaction, "Nothing was started, you can try again", err)
		return
	}

	ctx, cancel := cmdContext()
	defer cancel()
	b.leaderboardService.RefreshLeaderboards(ctx, i.GuildID)

	guild, err := b.guildService.Guild(ctx, i.GuildID)
	if err == nil {
		if err := b.initializerService.RenameCategoryForEvent(ctx, guild, database.EventTypeBOTW, botw); err != nil {
			log.Printf("Failed to rename BOTW category: %v", err)
		}
		if err := b.initializerService.RenameCategoryForEvent(ctx, guild, database.EventTypeSOTW, sotw); err != nil {
			log.Printf("Failed to rename SOTW category: %v", err)
		}
		if guild.LogChannelID != "" {
			startedBy := ""
			if actor, ok := interactionActor(i); ok {
				startedBy = actor.ID
			}
			sendCompetitionStartedLog(s, guild.LogChannelID, botw.MetricJSONID, sotw.MetricJSONID,
				botw.WeekNumber, sotw.WeekNumber, botw.EndTime, startedBy)
		}

	}

	content := "✅ Weekly competitions started successfully!"
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &content}); err != nil {
		log.Printf("Failed to edit deferred start response: %v", err)
	}
}
