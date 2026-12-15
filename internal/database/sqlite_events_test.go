package database

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestEventLifecycle(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1")
	start := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)

	if _, err := store.ActiveEvent(ctx, "g1", EventTypeBOTW); !errors.Is(err, ErrNoActiveEvent) {
		t.Fatalf("ActiveEvent() with no events error = %v, want ErrNoActiveEvent", err)
	}

	old := mustCreateEvent(t, store, &Event{
		GuildID: "g1", Type: EventTypeBOTW, WeekNumber: 1, MetricJSONID: "vorkath",
		StartTime: start.Add(-7 * 24 * time.Hour), EndTime: start, IsActive: false,
	})
	want := mustCreateEvent(t, store, &Event{
		GuildID: "g1", Type: EventTypeBOTW, WeekNumber: 2, MetricJSONID: "zulrah",
		BossesToTrack: `["zulrah"]`, StartTime: start, EndTime: start.Add(7 * 24 * time.Hour),
		IsActive: true, PointsPerKC: 1.5, ThresholdKC: 5,
	})
	sotw := mustCreateEvent(t, store, &Event{
		GuildID: "g1", Type: EventTypeSOTW, WeekNumber: 1, MetricJSONID: "mining",
		StartTime: start, EndTime: start.Add(7 * 24 * time.Hour), IsActive: true,
		PointsPerXP: 0.01, XPThreshold: 1000,
	})

	got, err := store.Event(ctx, want.ID)
	if err != nil {
		t.Fatalf("Event(%d): %v", want.ID, err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Event() mismatch (-want +got):\n%s", diff)
	}

	got, err = store.ActiveEvent(ctx, "g1", EventTypeBOTW)
	if err != nil {
		t.Fatalf("ActiveEvent(BOTW): %v", err)
	}
	if got.ID != want.ID {
		t.Errorf("ActiveEvent(BOTW).ID = %d, want %d", got.ID, want.ID)
	}

	all, err := store.AllEventsByGuildAndType(ctx, "g1", EventTypeBOTW)
	if err != nil {
		t.Fatalf("AllEventsByGuildAndType: %v", err)
	}
	if diff := cmp.Diff([]int64{want.ID, old.ID}, eventIDs(all)); diff != "" {
		t.Errorf("AllEventsByGuildAndType() IDs (newest first) mismatch (-want +got):\n%s", diff)
	}

	if err := store.DeactivateEvent(ctx, want.ID); err != nil {
		t.Fatalf("DeactivateEvent: %v", err)
	}
	if _, err := store.ActiveEvent(ctx, "g1", EventTypeBOTW); !errors.Is(err, ErrNoActiveEvent) {
		t.Errorf("ActiveEvent() after deactivate error = %v, want ErrNoActiveEvent", err)
	}
	active, err := store.ActiveEvents(ctx, "g1", EventTypeSOTW)
	if err != nil {
		t.Fatalf("ActiveEvents(SOTW): %v", err)
	}
	if diff := cmp.Diff([]int64{sotw.ID}, eventIDs(active)); diff != "" {
		t.Errorf("ActiveEvents(SOTW) IDs mismatch (-want +got):\n%s", diff)
	}

	if _, err := store.Event(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("Event(missing) error = %v, want ErrNotFound", err)
	}
}

// TestEventTimeWindows checks the scheduler's queries, which compare stored
// times with SQLite's datetime('now').
func TestEventTimeWindows(t *testing.T) {
	ctx := t.Context()
	// One guild per event: a guild can only have one active event per type.
	store := newTestStore(t, "starting", "running", "ending-soon", "expired-old", "expired-new", "future", "stopped")
	now := time.Now().UTC()
	day := 24 * time.Hour
	event := func(guild string, start, end time.Time, active bool) *Event {
		return mustCreateEvent(t, store, &Event{
			GuildID: guild, Type: EventTypeBOTW, MetricJSONID: "vorkath",
			StartTime: start, EndTime: end, IsActive: active,
		})
	}
	starting := event("starting", now.Add(-5*time.Minute), now.Add(7*day), true)
	running := event("running", now.Add(-2*day), now.Add(5*day), true)
	event("ending-soon", now.Add(-7*day), now.Add(5*time.Minute), true)
	expiredOld := event("expired-old", now.Add(-9*day), now.Add(-2*day), true)
	expiredNew := event("expired-new", now.Add(-8*day), now.Add(-time.Hour), true)
	event("future", now.Add(time.Hour), now.Add(8*day), true)
	event("stopped", now.Add(-2*time.Minute), now.Add(-time.Minute), false)

	tests := []struct {
		name  string
		query func() ([]*Event, error)
		want  []int64
	}{
		{"PendingStartEvents", func() ([]*Event, error) { return store.PendingStartEvents(ctx) }, []int64{starting.ID}},
		{"AllActiveEvents", func() ([]*Event, error) { return store.AllActiveEvents(ctx) }, []int64{running.ID, starting.ID}},
		{"ExpiredActiveEvents", func() ([]*Event, error) { return store.ExpiredActiveEvents(ctx) }, []int64{expiredOld.ID, expiredNew.ID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, err := tt.query()
			if err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
			if diff := cmp.Diff(tt.want, eventIDs(events)); diff != "" {
				t.Errorf("%s() IDs mismatch (-want +got):\n%s", tt.name, diff)
			}
		})
	}
}
