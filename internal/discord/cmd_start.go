package discord

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/scheduler"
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
		editDeferredContent(s, i.Interaction, alreadyRunningText(running.Events))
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
	for _, event := range started.Events {
		b.problems.Solve(ctx, i.GuildID, scheduler.ProblemNotStarted(event.Type), fmt.Sprintf("✅ The %s runs again.", eventDisplayName(event.Type)))
	}
	publish, cancel := guildInitContext()
	defer cancel()
	if err := b.initializer.Publish(publish, i.GuildID, true); err != nil {
		log.Printf("[Guild %s] Failed to publish the started week: %v", i.GuildID, err)
	}
}

func alreadyRunningText(events []*database.Event) string {
	byEnd := func(a, b *database.Event) int { return a.EndTime.Compare(b.EndTime) }
	first, last := slices.MinFunc(events, byEnd), slices.MaxFunc(events, byEnd)
	switch now := clock.Now(); {
	case now.Before(first.EndTime):
		return fmt.Sprintf("⏰ The Boss and the Skill of the Week are already running, until <t:%d:F>.", last.EndTime.Unix())
	case now.Before(last.EndTime):
		return fmt.Sprintf("⏰ The %s is already running, until <t:%d:F>. The %s ended <t:%d:F>, and the bot starts the next one by itself.",
			eventDisplayName(last.Type), last.EndTime.Unix(), eventDisplayName(first.Type), first.EndTime.Unix())
	}
	return fmt.Sprintf("⏰ The Boss and the Skill of the Week ended <t:%d:F>. The bot starts the next ones by itself.", last.EndTime.Unix())
}

// startReport tells the result of StartWeek, for the admin and for the admin log.
func startReport(started *competition.StartedWeek, err error) (title, description string, color int) {
	var text strings.Builder
	if err != nil {
		fmt.Fprintf(&text, "Nothing was started, because %v.", err)
		tooFewFound := errors.Is(err, competition.ErrTooFewFound)
		if !tooFewFound {
			text.WriteString(" You can try `/start` again.")
		}
		var refused *competition.StartRefusedError
		if errors.As(err, &refused) && len(refused.NotFound) > 0 {
			fmt.Fprintf(&text, "\n\n**Not found on the hiscores:** %s", rsnPreview(refused.NotFound))
		}
		if tooFewFound {
			text.WriteString("\n\nIf a name is wrong, fix it with `/rename` or `/remove` and try `/start` again. If the names are right, the hiscores have a problem, so try again later.")
		}
		return "⚠️ Competitions Not Started", text.String(), 0xFF6600
	}
	for _, event := range started.Events {
		fmt.Fprintf(&text, "**%s:** %s (Week %d)\n", strings.ToUpper(string(event.Type)), event.MetricJSONID, event.WeekNumber)
	}
	fmt.Fprintf(&text, "**Ends:** <t:%d:F>", started.Events[0].EndTime.Unix())
	text.WriteString("\nDrawn at random, without the vote or `/force-next`.")
	if len(started.NotFound) > 0 {
		fmt.Fprintf(&text, "\n\n**Not found on the hiscores, so without a start value yet:** %s", rsnPreview(started.NotFound))
	}
	return "✅ Competitions Started", text.String(), 0x00AA00
}
