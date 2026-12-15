package competition

import (
	"context"
	"strings"
	"testing"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"

	"github.com/google/go-cmp/cmp"
)

func TestIsEventRunning(t *testing.T) {
	// This table verifies the event running status based on end time
	// and what happens when no active event is found.
	tests := []struct {
		name     string
		getEvent func() (*database.Event, error)
		want     bool
		wantErr  bool
	}{
		{
			name: "no_active_event_returns_false_without_error",
			getEvent: func() (*database.Event, error) {
				return nil, errNoActiveEvent()
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "future_end_time_returns_true",
			getEvent: func() (*database.Event, error) {
				return &database.Event{EndTime: utcNowPlus(10)}, nil
			},
			want:    true,
			wantErr: false,
		},
		{
			name: "past_end_time_returns_false",
			getEvent: func() (*database.Event, error) {
				return &database.Event{EndTime: utcNowPlus(-10)}, nil
			},
			want:    false,
			wantErr: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &fakeEventStore{
				getActiveEventFn: func(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error) {
					return test.getEvent()
				},
			}
			service := NewEventService(store, nil, nil, nil)

			active, err := service.IsEventRunning(t.Context(), "guild", "botw")
			if (err != nil) != test.wantErr {
				t.Fatalf("IsEventRunning() error = %v, wantErr %v", err, test.wantErr)
			}
			if active != test.want {
				t.Errorf("IsEventRunning() = %v, want %v", active, test.want)
			}
		})
	}
}

func TestCreateEvent(t *testing.T) {
	// This test verifies that CreateEvent sets the end time to exactly 7 days after start time
	// and marks the event as active, ensuring each week is exactly 7 days.
	startTime := time.Date(2026, 1, 23, 10, 0, 0, 0, time.UTC)
	wantEndTime := startTime.Add(7 * 24 * time.Hour)

	var createdEvent *database.Event
	store := &fakeEventStore{
		createEventFn: func(ctx context.Context, event *database.Event) error {
			createdEvent = event
			return nil
		},
	}

	service := NewEventService(store, nil, nil, nil)
	event := &database.Event{
		GuildID:      "test-guild",
		Type:         "botw",
		WeekNumber:   1,
		MetricJSONID: "Vorkath",
		StartTime:    startTime,
	}

	if err := service.CreateEvent(t.Context(), event); err != nil {
		t.Fatalf("CreateEvent() error = %v", err)
	}

	if createdEvent == nil {
		t.Fatal("CreateEvent() did not store the event")
	}

	if !createdEvent.IsActive {
		t.Error("CreateEvent() stored IsActive = false, want true")
	}

	if !createdEvent.EndTime.Equal(wantEndTime) {
		t.Errorf("CreateEvent() stored EndTime = %v, want %v", createdEvent.EndTime, wantEndTime)
	}

	// Verify the duration is exactly 7 days (within 1 second tolerance for processing)
	duration := createdEvent.EndTime.Sub(createdEvent.StartTime)
	wantDuration := 7 * 24 * time.Hour
	if duration < wantDuration-time.Second || duration > wantDuration+time.Second {
		t.Errorf("CreateEvent() stored a duration of %v, want %v", duration, wantDuration)
	}
}

func errNoActiveEvent() error {
	return database.ErrNoActiveEvent
}

func TestAbortStartedEvent_DeactivatesEvent(t *testing.T) {
	var deactivatedID int64
	store := &fakeEventStore{
		deactivateEventFn: func(_ context.Context, eventID int64) error {
			deactivatedID = eventID
			return nil
		},
	}
	svc := NewEventService(store, nil, nil, nil)

	err := svc.AbortStartedEvent(t.Context(), &database.Event{ID: 42})
	if err != nil {
		t.Fatalf("AbortStartedEvent() error = %v", err)
	}
	if deactivatedID != 42 {
		t.Errorf("AbortStartedEvent(event 42) deactivated event %d, want 42", deactivatedID)
	}
}

func TestAbortActiveEventIfPresent_NoActiveEvent(t *testing.T) {
	store := &fakeEventStore{
		getActiveEventFn: func(context.Context, string, database.EventType) (*database.Event, error) {
			return nil, database.ErrNoActiveEvent
		},
	}
	svc := NewEventService(store, nil, nil, nil)
	if err := svc.AbortActiveEventIfPresent(t.Context(), "guild1", "botw"); err != nil {
		t.Fatalf("AbortActiveEventIfPresent() error = %v", err)
	}
}

func TestPrepareAndCommitRolloverEvent(t *testing.T) {
	ctx := t.Context()
	startTime := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)

	var createdEvent *database.Event
	eventStore := &fakeEventStore{
		getActiveEventFn: func(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error) {
			// old event expired — IsEventRunning returns false, so prepare succeeds
			return &database.Event{EndTime: startTime.Add(-time.Minute)}, nil
		},
		getAllEventsByGuildAndTypeFn: func(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error) {
			return nil, nil
		},
		createEventFn: func(ctx context.Context, event *database.Event) error {
			event.ID = 99
			createdEvent = event
			return nil
		},
	}

	fakeSnapshot := &fakeSnapshotManagerForRollover{}
	configProvider := &fakeOSRSConfigProvider{}

	svc := NewEventService(eventStore, fakeSnapshot, configProvider, nil)
	statsByAccountID := map[int64]*osrs.PlayerStats{
		1: {Skills: []osrs.Skill{{Name: "Vorkath", XP: 100}}},
	}

	prepared, err := svc.PrepareRolloverEvent(ctx, "guild1", "botw", startTime)
	if err != nil {
		t.Fatalf("PrepareRolloverEvent() error = %v", err)
	}
	if prepared == nil {
		t.Fatal("PrepareRolloverEvent() = nil, want a prepared event")
	}
	if prepared.MetricName != "Vorkath" {
		t.Errorf("PrepareRolloverEvent().MetricName = %q, want %q", prepared.MetricName, "Vorkath")
	}
	if fakeSnapshot.callCount != 0 {
		t.Errorf("PrepareRolloverEvent() wrote snapshots %d times, want 0", fakeSnapshot.callCount)
	}
	if createdEvent != nil {
		t.Error("PrepareRolloverEvent() stored the event, want nothing stored before commit")
	}

	if err := svc.CommitRolloverEvent(ctx, prepared, statsByAccountID); err != nil {
		t.Fatalf("CommitRolloverEvent() error = %v", err)
	}
	if createdEvent == nil {
		t.Fatal("CommitRolloverEvent() did not store the event")
	}
	if fakeSnapshot.callCount != 1 {
		t.Errorf("CommitRolloverEvent() called CreateInitialSnapshotsForEventsFromStats %d times, want 1", fakeSnapshot.callCount)
	}
	if len(fakeSnapshot.lastEvents) != 1 || fakeSnapshot.lastEvents[0].ID != 99 {
		t.Errorf("CommitRolloverEvent() created snapshots for events %+v, want only event 99", fakeSnapshot.lastEvents)
	}
	if len(fakeSnapshot.lastStatsByAccountID) != 1 {
		t.Errorf("CommitRolloverEvent() passed stats %+v, want the one prefetched account", fakeSnapshot.lastStatsByAccountID)
	}
}

func TestCountOccurrences(t *testing.T) {
	in := []string{"Vorkath", "zulrah", "Vorkath", ""}
	got := countOccurrences(in)
	want := map[string]int{"vorkath": 2, "zulrah": 1}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("countOccurrences(%q) mismatch (-want +got):\n%s", in, diff)
	}
}

func TestWeightedPickFromWeights_EmptyItems(t *testing.T) {
	picked, roll := weightedPickFromWeights([]firebase.BossConfig{}, nil, 0)
	if picked != nil {
		t.Errorf("weightedPickFromWeights(no items) picked %v, want nil", picked)
	}
	if roll != (metricPickRoll{}) {
		t.Errorf("weightedPickFromWeights(no items) roll = %+v, want zero", roll)
	}
}

func TestWeightedPickBoss(t *testing.T) {
	bosses := []firebase.BossConfig{
		{Name: "Vorkath"},
		{Name: "Zulrah"},
		{Name: "Nightmare"},
	}

	t.Run("no_recent_history_gives_uniform_chance", func(t *testing.T) {
		got, _ := weightedPickBoss(bosses, nil)
		if got == nil {
			t.Fatal("weightedPickBoss() = nil, want a boss")
		}
		if got.Name != "Vorkath" && got.Name != "Zulrah" && got.Name != "Nightmare" {
			t.Errorf("weightedPickBoss() = %q, want one of the configured bosses", got.Name)
		}
	})

	t.Run("recent_names_down-weight_those_options", func(t *testing.T) {
		recent := []string{"Vorkath", "Vorkath", "Zulrah"}
		seen := make(map[string]int)
		for i := 0; i < 200; i++ {
			b, _ := weightedPickBoss(bosses, recent)
			seen[b.Name]++
		}
		if seen["Nightmare"] < 50 {
			t.Errorf("weightedPickBoss() picked Nightmare (not recent) %d/200 times, want at least 50", seen["Nightmare"])
		}
		if seen["Vorkath"]+seen["Zulrah"]+seen["Nightmare"] != 200 {
			t.Errorf("weightedPickBoss() picks = %v, want 200 picks of configured bosses", seen)
		}
	})

	t.Run("single_item_returns_it", func(t *testing.T) {
		one := []firebase.BossConfig{{Name: "Only"}}
		got, _ := weightedPickBoss(one, []string{"Only", "Only"})
		if got == nil || got.Name != "Only" {
			t.Errorf("weightedPickBoss(one boss) = %v, want Only", got)
		}
	})
}

func TestFormatMetricSelectionLog(t *testing.T) {
	weights := []metricPickWeight{
		{Name: "Crafting", Count: 1, Weight: 0.5},
		{Name: "Smithing", Count: 0, Weight: 1.0},
		{Name: "Mining", Count: 0, Weight: 1.0},
	}
	roll := metricPickRoll{Value: 0.25, UniformIdx: -1, PickedIdx: 0}

	got := formatMetricSelectionLog("guild1", "sotw", "Crafting", 23, 3, weights, 2.5,
		[]string{"Crafting", "Mining"}, roll)

	for _, want := range []string{
		"[Guild guild1] SOTW selection",
		"  pool:    3 candidates | 2 events in 52-week window",
		"  recent:",
		"    crafting ×1",
		"    mining ×1",
		"  weights (total 2.500000):",
		"    [ 0] Crafting                 recent=1  weight=0.500000  range=[0.000000, 0.500000)  <- picked",
		"  roll: 0.250000 in [0.000000, 0.500000) -> \"Crafting\" (week 23)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("formatMetricSelectionLog() is missing %q; got:\n%s", want, got)
		}
	}
}

func TestFormatMetricRoll(t *testing.T) {
	weights := []metricPickWeight{
		{Name: "Crafting", Count: 1, Weight: 0.5},
		{Name: "Smithing", Count: 0, Weight: 1.0},
		{Name: "Mining", Count: 0, Weight: 1.0},
	}

	got := formatMetricRoll(metricPickRoll{Value: 0.25, UniformIdx: -1, PickedIdx: 0}, 2.5, weights, "Crafting")
	want := `0.250000 in [0.000000, 0.500000) -> "Crafting"`
	if got != want {
		t.Errorf("formatMetricRoll() = %q, want %q", got, want)
	}

	got = formatMetricRoll(metricPickRoll{Value: 1.75, UniformIdx: -1, PickedIdx: 2}, 2.5, weights, "Mining")
	want = `1.750000 in [1.500000, 2.500000) -> "Mining"`
	if got != want {
		t.Errorf("formatMetricRoll() = %q, want %q", got, want)
	}

	got = formatMetricRoll(metricPickRoll{UniformIdx: 1, PickedIdx: 1}, 0, weights, "Smithing")
	if !strings.Contains(got, `uniform index 1`) || !strings.Contains(got, `"Smithing"`) {
		t.Errorf("formatMetricRoll(uniform index 1) = %q, want it to name the index and \"Smithing\"", got)
	}
}

func TestWeightedPickFromWeightsSetsPickedIdx(t *testing.T) {
	bosses := []firebase.BossConfig{{Name: "A"}, {Name: "B"}, {Name: "C"}}
	weights := []metricPickWeight{
		{Name: "A", Weight: 1},
		{Name: "B", Weight: 1},
		{Name: "C", Weight: 1},
	}
	for i := 0; i < 100; i++ {
		picked, roll := weightedPickFromWeights(bosses, weights, 3)
		if roll.PickedIdx < 0 || roll.PickedIdx >= len(bosses) {
			t.Fatalf("weightedPickFromWeights() PickedIdx = %d, want in [0, %d)", roll.PickedIdx, len(bosses))
		}
		if picked.Name != bosses[roll.PickedIdx].Name {
			t.Fatalf("weightedPickFromWeights() picked %q, want bosses[PickedIdx=%d] = %q", picked.Name, roll.PickedIdx, bosses[roll.PickedIdx].Name)
		}
	}
}
