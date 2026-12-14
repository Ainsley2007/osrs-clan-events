package scheduler

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/discord/services"
	"osrs-events/internal/osrs"
)

// activeEventsStore reports a fixed set of active events, so Start's initial
// snapshot refresh has work to do.
type activeEventsStore struct {
	*mockCompletionStore
	active []*database.Event
}

func (s *activeEventsStore) GetAllActiveEvents(context.Context) ([]*database.Event, error) {
	return s.active, nil
}

// blockingSnapshotService blocks the snapshot refresh until its context is
// cancelled, like a slow, rate-limited hiscores fetch.
type blockingSnapshotService struct {
	*mockCompletionSnapshotService
	onStart  func()    // optional; runs when the refresh begins
	started  chan struct{}
	once     sync.Once
	returned atomic.Bool
}

func (s *blockingSnapshotService) UpdateSnapshotsForEventsWithResult(ctx context.Context, _ []*database.Event) (*services.UpdateSnapshotsForEventsResult, error) {
	s.once.Do(func() { close(s.started) })
	if s.onStart != nil {
		s.onStart()
	}
	<-ctx.Done()
	s.returned.Store(true)
	// Report success, as a service that swallows per-account errors might, so
	// the test proves the scheduler checks for shutdown itself.
	return &services.UpdateSnapshotsForEventsResult{TotalAccounts: 1}, nil
}

func TestStopIsIdempotentAndSafeBeforeStart(t *testing.T) {
	s := completionScheduler(&mockCompletionStore{}, &mockCompletionSnapshotService{})
	s.Stop()
	s.Stop() // used to panic: close of closed channel
}

// TestStopCancelsRefreshAndWaits checks that Stop interrupts a long snapshot
// refresh and does not return until the goroutine running it has exited, so
// main can close the database safely afterwards.
func TestStopCancelsRefreshAndWaits(t *testing.T) {
	store := &activeEventsStore{
		mockCompletionStore: &mockCompletionStore{},
		active:              []*database.Event{{ID: 1, GuildID: "g1", Type: "botw"}},
	}
	snapshot := &blockingSnapshotService{
		mockCompletionSnapshotService: &mockCompletionSnapshotService{},
		started:                       make(chan struct{}),
	}
	s := NewWithClock(store, &mockCompletionEventService{}, snapshot,
		&mockCompletionLeaderboardService{}, &mockCompletionInitializerService{}, nil, realClock{})

	s.Start(context.Background())
	select {
	case <-snapshot.started:
	case <-time.After(5 * time.Second):
		t.Fatal("initial snapshot refresh never started")
	}

	stopped := make(chan struct{})
	go func() {
		s.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return: the in-flight refresh was not cancelled")
	}
	if !snapshot.returned.Load() {
		t.Error("Stop returned before the refresh goroutine finished")
	}
}

// TestShutdownDuringFinalRefreshDefersRollover checks that a SIGTERM during the
// pre-rollover snapshot refresh defers the rollover instead of committing it
// with incomplete final values. Two checks guarantee this (right after the
// refresh, and before each guild), so this test passes if either one holds.
func TestShutdownDuringFinalRefreshDefersRollover(t *testing.T) {
	shutdown, cancel := context.WithCancel(context.Background())
	defer cancel()

	store := &mockCompletionStore{}
	snapshot := &blockingSnapshotService{
		mockCompletionSnapshotService: &mockCompletionSnapshotService{},
		started:                       make(chan struct{}),
		onStart:                       cancel, // shutdown arrives mid-refresh
	}
	es := &mockCompletionEventService{}
	s := completionSchedulerWithEventService(store, snapshot.mockCompletionSnapshotService, es)
	s.snapshotService = snapshot

	s.processEventCompletionsForEvents(shutdown, []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	})

	if es.commitCount != 0 || store.deactivateCount != 0 {
		t.Errorf("rollover ran after shutdown during refresh: commits=%d deactivations=%d, want 0 and 0",
			es.commitCount, store.deactivateCount)
	}
}

// TestShutdownDuringRolloverFinishesGuildAndStartsNoOther checks that a
// shutdown arriving mid-rollover lets that guild's rollover finish (with a
// live context) but does not start the next guild's.
func TestShutdownDuringRolloverFinishesGuildAndStartsNoOther(t *testing.T) {
	shutdown, cancel := context.WithCancel(context.Background())
	defer cancel()

	store := &mockCompletionStore{}
	es := &mockCompletionEventService{
		commitFn: func(ctx context.Context, _ *services.PreparedRolloverEvent, _ map[int64]*osrs.PlayerStats) error {
			cancel() // SIGTERM arrives during the first commit
			if err := ctx.Err(); err != nil {
				t.Errorf("rollover commit context was cancelled by shutdown: %v", err)
			}
			return nil
		},
	}
	s := completionSchedulerWithEventService(store, snapshotServiceWithNoFailures(), es)

	ended := time.Now().Add(-time.Hour)
	s.processEventCompletionsForEvents(shutdown, []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: ended},
		{ID: 2, GuildID: "g1", Type: "sotw", EndTime: ended},
		{ID: 3, GuildID: "g2", Type: "botw", EndTime: ended},
		{ID: 4, GuildID: "g2", Type: "sotw", EndTime: ended},
	})

	// Whichever guild went first must have completed both of its events
	// (a half-rolled-over guild is the failure mode); the other must not start.
	if es.commitCount != 2 || store.deactivateCount != 2 {
		t.Errorf("commits=%d deactivations=%d, want 2 and 2 (one whole guild, then stop)",
			es.commitCount, store.deactivateCount)
	}
}
