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
	"osrs-events/internal/usererr"
)

func (b *Bot) startCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "start",
			Description:              "Start the Boss and Skill of the Week (admins)",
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
			Content: "⏳ Looking up every account. This can take a few minutes",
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
	report, color := startReport(started, err)
	log.Printf("[Guild %s] /start: %s (error: %v)", i.GuildID, report, err)
	editDeferredContent(s, i.Interaction, report)

	ctx, cancel := cmdContext()
	defer cancel()
	guild, err := b.guildService.Guild(ctx, i.GuildID)
	if err != nil {
		log.Printf("[Guild %s] No admin log for /start: %v", i.GuildID, err)
	} else {
		by := "\n\nRequested by"
		if started != nil {
			by = "\n\nStarted by"
		} else if report == somethingWrong { // the admin log has no command above it
			report, by = "⚠️ **The week did not start:** something went wrong in the bot. Try `/start` again", "\nRequested by"
		}
		if actor, ok := interactionActor(i); ok {
			report += fmt.Sprintf("%s <@%s>", by, actor.ID)
		}
		sendStartLog(s, guild.LogChannelID, report, color)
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
		return fmt.Sprintf("⏰ This week runs already. It ends %s", countdown(last.EndTime))
	case now.Before(last.EndTime):
		return fmt.Sprintf("⏰ The %s is already running, and ends %s. The %s ended %s, and the bot starts the next one by itself.",
			eventDisplayName(last.Type), countdown(last.EndTime), eventDisplayName(first.Type), countdown(first.EndTime))
	}
	return fmt.Sprintf("⏰ The Boss and the Skill of the Week ended %s. The bot starts the next ones by itself.", countdown(last.EndTime))
}

// startReport tells the result of StartWeek, for the admin and for the admin log.
func startReport(started *competition.StartedWeek, err error) (text string, color int) {
	if err != nil {
		return notStartedText(err), 0xFF6600
	}
	lines := []string{"✅ **The week started**"}
	for _, event := range started.Events {
		lines = append(lines, eventEmoji(event.Type)+" "+event.MetricJSONID)
	}
	lines = append(lines, "Ends "+countdown(started.Events[0].EndTime)+". Picked at random")
	if len(started.NotFound) > 0 {
		lines = append(lines, "", "⚠️ Not on the hiscores, so without a start value yet: "+accountList(started.NotFound))
	}
	return strings.Join(lines, "\n"), 0x00AA00
}

func notStartedText(err error) string {
	reason, ok := usererr.Text(err)
	if !ok {
		return somethingWrong
	}
	text := "⚠️ **The week did not start:** " + reason
	tooFewFound := errors.Is(err, competition.ErrTooFewFound)
	if !tooFewFound {
		text += ". Try `/start` again"
	}
	var refused *competition.StartRefusedError
	if errors.As(err, &refused) && len(refused.NotFound) > 0 {
		text += "\n\n**Not found on the hiscores:** " + rsnPreview(refused.NotFound)
	}
	if tooFewFound {
		text += "\n\nIf a name is wrong, fix it with `/rename` or `/remove` and try `/start` again. If the names are right, the hiscores have a problem, so try again later."
	}
	return text
}
