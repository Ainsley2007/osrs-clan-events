package discord

import (
	"context"
	"errors"
	"strings"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/scheduler"
	"osrs-events/internal/usererr"
)

const problemWeekStart = "week-start"

// WeekStarted tells the admins about a week that the bot started by itself. The
// problems that this solves need no message of their own.
func (l *problemLog) WeekStarted(ctx context.Context, guildID string, started *competition.StartedWeek) {
	l.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		l.post(ctx, guildID, weekStartedText(started), 0x00AA00)
		for _, problem := range []string{problemWeekStart, scheduler.ProblemNotStarted(database.EventTypeBOTW), scheduler.ProblemNotStarted(database.EventTypeSOTW)} {
			l.changed(guildID, problem, "")
			if _, ok := reported[problem]; ok {
				l.forget(ctx, guildID, problem)
			}
		}
	})
}

// WeekNotStarted tells the admins once that a week could not start.
func (l *problemLog) WeekNotStarted(ctx context.Context, guildID string, err error) {
	l.Report(ctx, guildID, problemWeekStart, weekNotStartedText(err))
}

func weekStartedText(started *competition.StartedWeek) string {
	lines := []string{"✅ **The week started**"}
	for _, event := range started.Events {
		lines = append(lines, eventEmoji(event.Type)+" "+event.MetricJSONID)
	}
	lines = append(lines, "Ends "+countdown(started.Events[0].EndTime)+". Picked at random")
	if len(started.NotFound) > 0 {
		lines = append(lines, "", "⚠️ Not on the hiscores, so without a start value yet: "+accountList(started.NotFound))
	}
	return strings.Join(lines, "\n")
}

func weekNotStartedText(err error) string {
	reason, ok := usererr.Text(err)
	if !ok {
		reason = "something went wrong in the bot"
	}
	text := "⚠️ **The week did not start:** " + reason + ". The bot tries again every 10 minutes"
	var refused *competition.StartRefusedError
	if errors.As(err, &refused) && len(refused.NotFound) > 0 {
		text += "\n\n**Not found on the hiscores:** " + accountList(refused.NotFound)
	}
	if errors.Is(err, competition.ErrTooFewFound) {
		text += "\n\nIf a name is wrong, fix it with `/accounts`"
	}
	return text
}
