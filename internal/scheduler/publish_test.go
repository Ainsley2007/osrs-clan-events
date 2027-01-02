package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

func TestFailedWeekChangeIsReported(t *testing.T) {
	ended := time.Now().Add(-time.Hour)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: ended},
		{ID: 2, GuildID: "g1", Type: "sotw", EndTime: ended},
	}
	failed := func(rsn string, err error) *mockCompletionSnapshots {
		return &mockCompletionSnapshots{updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: []competition.FailedAccountUpdate{{AccountID: 1, RSN: rsn, GuildID: "g1", Error: err}},
		}}
	}
	for _, tt := range []struct {
		name      string
		snapshots *mockCompletionSnapshots
		events    *mockCompletionEvents
		want      string
	}{
		{"hiscores down", failed("Bob", &osrs.APIError{StatusCode: 502, Message: "Bad Gateway"}), &mockCompletionEvents{}, "week-change: ⚠️ The new week could not start: the hiscores gave no usable answer for `Bob`"},
		{"nobody found", failed("Bob", &osrs.PlayerNotFoundError{RSN: "Bob"}), &mockCompletionEvents{}, "week-change: ⚠️ The new week could not start: too few accounts were found on the hiscores"},
		{"update failed", &mockCompletionSnapshots{updateErr: errors.New("disk full")}, &mockCompletionEvents{}, "week-change: ⚠️ The new week could not start: disk full"},
		{"no config", snapshotsWithNoFailures(), &mockCompletionEvents{prepareRolloverFn: func(context.Context, string, database.EventType, time.Time) (*competition.PreparedRolloverEvent, error) {
			return nil, errors.New("no config")
		}}, "week-change: ⚠️ The new week could not start: the next Boss of the Week could not be picked: no config"},
		{"broken off", snapshotsWithNoFailures(), &mockCompletionEvents{commitFn: func(context.Context, *competition.PreparedRolloverEvent, map[int64]competition.FetchedStats) error {
			return errors.New("disk full")
		}}, "not-started/botw: ⚠️ The Boss of the Week ended, but the next one could not start: disk full. The bot tries again by itself"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := completionSchedulerWithEvents(&mockCompletionStore{}, tt.snapshots, tt.events)
			discord := &recordingDiscord{}
			s.problems, s.publisher = discord, discord
			s.processEventCompletionsForEvents(t.Context(), events)
			s.publishChanges(t.Context())
			if len(discord.problems) != 1 || !strings.HasPrefix(discord.problems[0], tt.want) {
				t.Errorf("problems = %q, want one starting with %q", discord.problems, tt.want)
			}
			if len(discord.solved) != 0 {
				t.Errorf("solved %q, want nothing", discord.solved)
			}
		})
	}
}

func TestFailedPublishIsTriedAgainWithoutASecondRolloverLog(t *testing.T) {
	e, _ := newE2E(t, fakeHiscores{"Active": 170}, "Active")
	e.createEvent(t, lastSunday().AddDate(0, 0, -7), lastSunday())
	e.discord.publishErr = errors.New("down")
	e.s.processEventCompletions(t.Context())
	e.s.publishChanges(t.Context())
	e.discord.publishErr = nil
	e.s.publishChanges(t.Context())
	e.s.publishChanges(t.Context())
	if diff := cmp.Diff([]string{"g1+", "g1+"}, e.discord.published); diff != "" {
		t.Errorf("published mismatch (-want +got):\n%s", diff)
	}
	if got := len(e.discord.rolloverLogs); got != 1 {
		t.Errorf("rollover logs = %d, want 1", got)
	}
	if diff := cmp.Diff([]string{"week-change"}, e.discord.solved); diff != "" {
		t.Errorf("solved mismatch (-want +got):\n%s", diff)
	}
}

// failingPoints cannot pay the Skill as long as broken is set.
type failingPoints struct {
	Points
	broken bool
}

func (p *failingPoints) PayWeek(ctx context.Context, event *database.Event) (competition.WeekPayout, error) {
	if p.broken && event.Type == database.EventTypeSOTW {
		return competition.WeekPayout{}, errors.New("disk full")
	}
	return p.Points.PayWeek(ctx, event)
}

func TestRolloverLogNamesBothAfterABrokenOffWeekChange(t *testing.T) {
	ctx := t.Context()
	e, acc := newE2E(t, fakeHiscores{"Active": 170}, "Active")
	e.s.events = competition.NewEventService(e.store, competition.NewSnapshotService(e.store, fakeHiscores{"Active": 170}), bossAndSkillConfig{})
	sunday := lastSunday()
	boss := e.createEvent(t, sunday.AddDate(0, 0, -7), sunday)
	e.snapshot(t, boss.ID, acc["Active"].ID, 100, 100)
	skill := &database.Event{
		GuildID: "g1", Type: database.EventTypeSOTW, WeekNumber: 1, MetricJSONID: "Fishing",
		StartTime: sunday.AddDate(0, 0, -7), EndTime: sunday, IsActive: true, XPThreshold: 1000,
	}
	if err := e.store.CreateEvent(ctx, skill); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	points := &failingPoints{Points: e.s.points, broken: true}
	e.s.points = points

	e.s.processEventCompletions(ctx)
	e.s.publishChanges(ctx)
	if len(e.discord.rolloverLogs) != 0 || len(e.discord.problems) != 1 || !strings.Contains(e.discord.problems[0], "the points of the Skill of the Week could not be paid: disk full") {
		t.Fatalf("rollover logs %+v, problems %q, want only the problem", e.discord.rolloverLogs, e.discord.problems)
	}

	points.broken = false
	e.s.processEventCompletions(ctx)
	e.s.publishChanges(ctx)
	if len(e.discord.rolloverLogs) != 1 {
		t.Fatalf("rollover logs = %d, want 1", len(e.discord.rolloverLogs))
	}
	log := e.discord.rolloverLogs[0]
	if len(log.completed) != 2 || log.completed[0].MetricName != "Vorkath" || log.completed[0].Payout.Members != 1 || log.completed[1].MetricName != "Fishing" {
		t.Errorf("completed = %+v, want Vorkath with 1 paid member and Fishing", log.completed)
	}
	if len(log.next) != 2 || log.next[0].EventType != database.EventTypeBOTW || log.next[1].EventType != database.EventTypeSOTW {
		t.Errorf("new = %+v, want a Boss and a Skill", log.next)
	}
}

func TestEveryGuildIsPublishedHourlyAlsoWithoutAWeek(t *testing.T) {
	e, _ := newE2E(t, fakeHiscores{})
	e.s.updateAll(t.Context())
	if diff := cmp.Diff([]string{"g1"}, e.discord.published); diff != "" {
		t.Errorf("published mismatch (-want +got):\n%s", diff)
	}
}
