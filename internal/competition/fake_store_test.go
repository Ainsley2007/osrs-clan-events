package competition

import (
	"context"
	"fmt"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
)

type fakeEventStore struct {
	getActiveEventFn             func(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	createEventFn                func(ctx context.Context, event *database.Event) error
	getAllEventsByGuildAndTypeFn func(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error)
	deactivateEventFn            func(ctx context.Context, eventID int64) error
}

func (f *fakeEventStore) ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error) {
	if f.getActiveEventFn != nil {
		return f.getActiveEventFn(ctx, guildID, eventType)
	}
	return nil, fmt.Errorf("not implemented")
}
func (f *fakeEventStore) ActiveEvents(context.Context, string, database.EventType) ([]*database.Event, error) {
	return nil, fmt.Errorf("not implemented")
}
func (f *fakeEventStore) AllEventsByGuildAndType(ctx context.Context, guildID string, eventType database.EventType) ([]*database.Event, error) {
	if f.getAllEventsByGuildAndTypeFn != nil {
		return f.getAllEventsByGuildAndTypeFn(ctx, guildID, eventType)
	}
	return nil, fmt.Errorf("not implemented")
}
func (f *fakeEventStore) CreateEvent(ctx context.Context, event *database.Event) error {
	if f.createEventFn != nil {
		return f.createEventFn(ctx, event)
	}
	return fmt.Errorf("not implemented")
}
func (f *fakeEventStore) CreateEventsWithSnapshots(context.Context, []*database.EventWithSnapshots) error {
	return fmt.Errorf("not implemented")
}
func (f *fakeEventStore) DeactivateEvent(ctx context.Context, eventID int64) error {
	if f.deactivateEventFn != nil {
		return f.deactivateEventFn(ctx, eventID)
	}
	return fmt.Errorf("not implemented")
}

func (f *fakeEventStore) MetricPolls(context.Context, string, database.EventType) ([]*database.MetricPoll, error) {
	return nil, nil
}
func (f *fakeEventStore) ForcedMetric(context.Context, string, database.EventType) (*database.ForcedMetric, error) {
	return nil, database.ErrNotFound
}

func utcNowPlus(minutes int) time.Time {
	return time.Now().UTC().Add(time.Duration(minutes) * time.Minute)
}

// fakeSnapshotManagerForRollover records calls to CreateInitialSnapshotsForEventsFromStats for testing.
type fakeSnapshotManagerForRollover struct {
	createInitialSnapshotsForEventsFromStatsFn func(ctx context.Context, events []*database.Event, statsByAccountID map[int64]*osrs.PlayerStats) error
	callCount                                  int
	lastEvents                                 []*database.Event
	lastStatsByAccountID                       map[int64]*osrs.PlayerStats
}

func (f *fakeSnapshotManagerForRollover) CreateInitialSnapshotsForEventsFromStats(ctx context.Context, events []*database.Event, statsByAccountID map[int64]*osrs.PlayerStats) error {
	f.callCount++
	f.lastEvents = events
	f.lastStatsByAccountID = statsByAccountID
	if f.createInitialSnapshotsForEventsFromStatsFn != nil {
		return f.createInitialSnapshotsForEventsFromStatsFn(ctx, events, statsByAccountID)
	}
	return nil
}

func (f *fakeSnapshotManagerForRollover) FetchStatsForNewEvents(context.Context, string, []*database.Event) (*UpdateSnapshotsForEventsResult, error) {
	return nil, nil
}
func (f *fakeSnapshotManagerForRollover) InitialSnapshots(context.Context, *database.Event, map[int64]*osrs.PlayerStats) ([]*database.Snapshot, error) {
	return nil, nil
}
func (f *fakeSnapshotManagerForRollover) UpdateSnapshotsForEventsWithResult(context.Context, []*database.Event) (*UpdateSnapshotsForEventsResult, error) {
	return nil, nil
}

type fakeOSRSConfigProvider struct {
	config *firebase.OSRSConfig
}

func (f *fakeOSRSConfigProvider) FetchOSRSConfig(context.Context) (*firebase.OSRSConfig, error) {
	if f.config != nil {
		return f.config, nil
	}
	return &firebase.OSRSConfig{
		Bosses: []firebase.BossConfig{{
			Name:          "Vorkath",
			BossesToTrack: []string{"Vorkath"},
			PointsPerKC:   1.0,
			ThresholdKC:   50,
		}},
		Skills: []firebase.SkillConfig{{
			Name:        "Attack",
			PointsPerXP: 0.001,
			XPThreshold: 1000,
		}},
	}, nil
}

// alwaysPays is a start of the points before every test event.
var alwaysPays = time.Date(2020, 1, 5, 0, 0, 0, 0, time.UTC)
