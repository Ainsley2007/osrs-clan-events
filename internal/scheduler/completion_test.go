package scheduler

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

// mockCompletionStore records calls for completion tests.
type mockCompletionStore struct {
	getGuildFn      func(ctx context.Context, guildID string) (*database.Guild, error)
	deactivateCount int
	deactivatedIDs  []int64
	upsert404Count  int
}

func (m *mockCompletionStore) ExpiredActiveEvents(context.Context) ([]*database.Event, error) {
	return nil, nil
}
func (m *mockCompletionStore) PendingStartEvents(context.Context) ([]*database.Event, error) {
	return nil, nil
}
func (m *mockCompletionStore) SnapshotsByEvent(context.Context, int64) ([]*database.Snapshot, error) {
	return nil, nil
}
func (m *mockCompletionStore) AllActiveEvents(context.Context) ([]*database.Event, error) {
	return nil, nil
}
func (m *mockCompletionStore) Guild(ctx context.Context, guildID string) (*database.Guild, error) {
	if m.getGuildFn != nil {
		return m.getGuildFn(ctx, guildID)
	}
	return &database.Guild{GuildID: guildID}, nil
}
func (m *mockCompletionStore) ListGuildIDs(context.Context) ([]string, error) { return nil, nil }
func (m *mockCompletionStore) AllEventsByGuildAndType(context.Context, string, database.EventType) ([]*database.Event, error) {
	return nil, nil
}
func (m *mockCompletionStore) DeactivateEvent(_ context.Context, id int64) error {
	m.deactivateCount++
	m.deactivatedIDs = append(m.deactivatedIDs, id)
	return nil
}
func (m *mockCompletionStore) UpsertMissingAccountNotificationFailure(context.Context, *database.MissingAccountNotification) error {
	m.upsert404Count++
	return nil
}
func (m *mockCompletionStore) PendingMissingAccountNotifications(context.Context) ([]*database.MissingAccountNotification, error) {
	return nil, nil
}
func (m *mockCompletionStore) MarkMissingAccountNotificationDMSent(context.Context, int64, time.Time) error {
	return nil
}
func (m *mockCompletionStore) ResolveMissingAccountNotification(context.Context, int64, string, time.Time) error {
	return nil
}
func (m *mockCompletionStore) UnresolvedMissingAccountNotificationsByGuild(context.Context, string) ([]*database.MissingAccountNotification, error) {
	return nil, nil
}

// mockCompletionSnapshots returns configurable snapshot result and records PayWeek calls, as the Points service too.
type mockCompletionSnapshots struct {
	updateResult *competition.UpdateSnapshotsForEventsResult
	updateErr    error
	calcCount    int
}

func (m *mockCompletionSnapshots) UpdateSnapshotsForEventsWithResult(_ context.Context, _ []*database.Event) (*competition.UpdateSnapshotsForEventsResult, error) {
	if m.updateErr != nil {
		return nil, m.updateErr
	}
	return m.updateResult, nil
}
func (m *mockCompletionSnapshots) CreateInitialSnapshots(context.Context, int64, string, string) (int, error) {
	return 0, nil
}
func (m *mockCompletionSnapshots) SettleQuarters(context.Context) ([]string, error) { return nil, nil }
func (m *mockCompletionSnapshots) PayWeek(context.Context, *database.Event) (competition.WeekPayout, error) {
	m.calcCount++
	return competition.WeekPayout{Members: 7}, nil
}
func (m *mockCompletionSnapshots) PaidWeek(context.Context, *database.Event) (competition.WeekPayout, error) {
	return competition.WeekPayout{}, nil
}
func (m *mockCompletionSnapshots) ValidateRolloverCommitReadiness(context.Context, []*database.Event, string) error {
	return nil
}
func (m *mockCompletionSnapshots) DeactivateLongMissingAccounts(context.Context, []string, time.Time) ([]competition.DeactivatedAccount, error) {
	return nil, nil
}

// mockCompletionEvents supports configurable PrepareRolloverEvent and records CommitRolloverEvent calls.
type mockCompletionEvents struct {
	prepareRolloverFn func(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time) (*competition.PreparedRolloverEvent, error)
	commitFn          func(ctx context.Context, prepared *competition.PreparedRolloverEvent, stats map[int64]competition.FetchedStats) error
	commitCount       int
}

func (m *mockCompletionEvents) StartWeek(context.Context, string, sync.Locker) (*competition.StartedWeek, error) {
	return nil, &competition.WeekRunningError{}
}

func (m *mockCompletionEvents) PrepareRolloverEvent(ctx context.Context, guildID string, eventType database.EventType, startTime time.Time) (*competition.PreparedRolloverEvent, error) {
	if m.prepareRolloverFn != nil {
		return m.prepareRolloverFn(ctx, guildID, eventType, startTime)
	}
	return &competition.PreparedRolloverEvent{
		Event:      &database.Event{GuildID: guildID, Type: eventType, StartTime: startTime},
		MetricName: "Test",
	}, nil
}
func (m *mockCompletionEvents) CommitRolloverEvent(ctx context.Context, prepared *competition.PreparedRolloverEvent, stats map[int64]competition.FetchedStats) error {
	m.commitCount++
	if m.commitFn != nil {
		return m.commitFn(ctx, prepared, stats)
	}
	return nil
}

// noopVotes is a vote service without polls.
type noopVotes struct{}

func (noopVotes) OpenPolls(context.Context, time.Time) []string        { return nil }
func (noopVotes) ClosePolls(context.Context, time.Time, time.Duration) {}
func (noopVotes) RemoveUsedPolls(context.Context, time.Time)           {}

// noopDiscord is the Discord side of the scheduler, without Discord.
type noopDiscord struct{}

func (noopDiscord) Publish(context.Context, string, bool) error                   { return nil }
func (noopDiscord) IsIn(string) bool                                              { return true }
func (noopDiscord) WeekStarted(context.Context, string, *competition.StartedWeek) {}
func (noopDiscord) WeekNotStarted(context.Context, string, error)                 {}
func (noopDiscord) Remind(context.Context, string)                                {}
func (noopDiscord) Report(context.Context, string, string, string)                {}
func (noopDiscord) Solve(context.Context, string, string, string)                 {}
func (noopDiscord) ReportMissingAccounts(context.Context, string, []*database.MissingAccountNotification) {
}
func (noopDiscord) SendAccountNotFoundDM(context.Context, *database.MissingAccountNotification) error {
	return nil
}
func (noopDiscord) SendRolloverCompleteLog(context.Context, string, []RolloverEvent, []RolloverEvent, []string) {
}

// noopRanks is separate, because Publisher also has a method Publish.
type noopRanks struct{}

func (noopRanks) Settle(context.Context) error     { return nil }
func (noopRanks) CheckAll(string)                  {}
func (noopRanks) Due() <-chan struct{}             { return nil }
func (noopRanks) Publish(context.Context) []string { return nil }

func completionScheduler(store *mockCompletionStore, snapshot *mockCompletionSnapshots) *Scheduler {
	return completionSchedulerWithEvents(store, snapshot, &mockCompletionEvents{})
}

func completionSchedulerWithEvents(store *mockCompletionStore, snapshot *mockCompletionSnapshots, es Events) *Scheduler {
	return &Scheduler{
		store:     store,
		events:    es,
		snapshots: snapshot,
		points:    snapshot,
		votes:     noopVotes{},
		publisher: noopDiscord{},
		proofs:    noopDiscord{},
		ranks:     noopRanks{},
		problems:  noopDiscord{},
		notifier:  noopDiscord{},
		clock:     realClock{},
		toPublish: make(map[string]*guildChange),
	}
}

func TestProcessEventCompletionsForEvents_SkipsRolloverOnTransientFailure(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: []competition.FailedAccountUpdate{
				{RSN: "Player1", GuildID: "g1", Error: &osrs.RateLimitError{Message: "429"}},
			},
			TotalAccounts: 1,
		},
	}
	s := completionScheduler(store, snapshot)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}

	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 0 {
		t.Errorf("PayWeek called %d times, want 0 (transient failure should skip rollover)", snapshot.calcCount)
	}
	if store.deactivateCount != 0 {
		t.Errorf("DeactivateEvent called %d times, want 0", store.deactivateCount)
	}
}

func TestProcessEventCompletionsForEvents_SkipsRolloverOn5xx(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: []competition.FailedAccountUpdate{
				{RSN: "Player1", GuildID: "g1", Error: &osrs.APIError{StatusCode: 502, Message: "Bad Gateway"}},
			},
			TotalAccounts: 1,
		},
	}
	s := completionScheduler(store, snapshot)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}

	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 0 {
		t.Errorf("PayWeek called %d times, want 0 (5xx should skip rollover)", snapshot.calcCount)
	}
	if store.deactivateCount != 0 {
		t.Errorf("DeactivateEvent called %d times, want 0", store.deactivateCount)
	}
}

func TestProcessEventCompletionsForEvents_SkipsRolloverWhenAllAccounts404(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: []competition.FailedAccountUpdate{
				{AccountID: 1, GuildID: "g1", RSN: "P1", Error: &osrs.PlayerNotFoundError{RSN: "P1"}},
				{AccountID: 2, GuildID: "g1", RSN: "P2", Error: &osrs.PlayerNotFoundError{RSN: "P2"}},
			},
			TotalAccounts: 2,
		},
	}
	s := completionScheduler(store, snapshot)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}

	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 0 {
		t.Errorf("PayWeek called %d times, want 0 (404 for all accounts should skip rollover)", snapshot.calcCount)
	}
	if store.deactivateCount != 0 {
		t.Errorf("DeactivateEvent called %d times, want 0", store.deactivateCount)
	}
}

func TestProcessEventCompletionsForEvents_ProceedsWhenOnlySome404(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: []competition.FailedAccountUpdate{
				{AccountID: 1, GuildID: "g1", RSN: "Missing", Error: &osrs.PlayerNotFoundError{RSN: "Missing"}},
			},
			SuccessfulPairs: []competition.SuccessfulAccountUpdate{
				{AccountID: 2, GuildID: "g1", RSN: "Present1"},
				{AccountID: 3, GuildID: "g1", RSN: "Present2"},
			},
			TotalAccounts: 3,
		},
	}
	s := completionScheduler(store, snapshot)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}

	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 1 {
		t.Errorf("PayWeek called %d times, want 1 (>50%% success with partial 404 should proceed)", snapshot.calcCount)
	}
	if store.deactivateCount != 1 {
		t.Errorf("DeactivateEvent called %d times, want 1", store.deactivateCount)
	}
}

func TestProcessEventCompletionsForEvents_DefersWhenTooFew404Successes(t *testing.T) {
	store := &mockCompletionStore{}
	var failedUpdates []competition.FailedAccountUpdate
	for i := 2; i <= 50; i++ {
		failedUpdates = append(failedUpdates, competition.FailedAccountUpdate{
			AccountID: int64(i),
			GuildID:   "g1",
			RSN:       fmt.Sprintf("Missing%d", i),
			Error:     &osrs.PlayerNotFoundError{RSN: fmt.Sprintf("Missing%d", i)},
		})
	}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: failedUpdates,
			SuccessfulPairs: []competition.SuccessfulAccountUpdate{
				{AccountID: 1, GuildID: "g1", RSN: "OnlySuccess"},
			},
			TotalAccounts: 50,
		},
	}
	s := completionScheduler(store, snapshot)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}

	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 0 {
		t.Errorf("PayWeek called %d times, want 0 (1/50 success is likely API flake)", snapshot.calcCount)
	}
	if store.deactivateCount != 0 {
		t.Errorf("DeactivateEvent called %d times, want 0", store.deactivateCount)
	}
}

func TestProcessEventCompletionsForEvents_DefersWhenExactlyHalf404(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: []competition.FailedAccountUpdate{
				{AccountID: 1, GuildID: "g1", RSN: "Missing", Error: &osrs.PlayerNotFoundError{RSN: "Missing"}},
			},
			SuccessfulPairs: []competition.SuccessfulAccountUpdate{
				{AccountID: 2, GuildID: "g1", RSN: "Present"},
			},
			TotalAccounts: 2,
		},
	}
	s := completionScheduler(store, snapshot)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}

	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 0 {
		t.Errorf("PayWeek called %d times, want 0 (50%% success is not enough)", snapshot.calcCount)
	}
}

func TestProcessEventCompletionsForEvents_ProceedsWhenNoFailures(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: nil,
			TotalAccounts: 2,
		},
	}
	s := completionScheduler(store, snapshot)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}

	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 1 {
		t.Errorf("PayWeek called %d times, want 1", snapshot.calcCount)
	}
	if store.deactivateCount != 1 {
		t.Errorf("DeactivateEvent called %d times, want 1", store.deactivateCount)
	}
}

func TestProcessEventCompletionsForEvents_404UsesMissingAccountNotifications(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: []competition.FailedAccountUpdate{
				{AccountID: 1, GuildID: "g1", RSN: "Missing", Error: &osrs.PlayerNotFoundError{RSN: "Missing"}},
			},
			SuccessfulPairs: []competition.SuccessfulAccountUpdate{
				{AccountID: 2, GuildID: "g1", RSN: "Present"},
			},
			TotalAccounts: 2,
		},
	}
	s := completionScheduler(store, snapshot)
	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}

	s.processEventCompletionsForEvents(t.Context(), events)

	if store.upsert404Count != 1 {
		t.Errorf("UpsertMissingAccountNotificationFailure called %d times, want 1", store.upsert404Count)
	}
}

func TestRolloverGuild_PhaseAFailureCausesNoDeactivateOrPoints(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := snapshotsWithNoFailures()
	es := &mockCompletionEvents{
		prepareRolloverFn: func(context.Context, string, database.EventType, time.Time) (*competition.PreparedRolloverEvent, error) {
			return nil, fmt.Errorf("firebase config unavailable")
		},
	}
	s := completionSchedulerWithEvents(store, snapshot, es)

	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
		{ID: 2, GuildID: "g1", Type: "sotw", EndTime: time.Now().Add(-time.Hour)},
	}
	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 0 {
		t.Errorf("PayWeek called %d times, want 0 (Phase A failure must prevent any Phase B mutation)", snapshot.calcCount)
	}
	if store.deactivateCount != 0 {
		t.Errorf("DeactivateEvent called %d times, want 0 (Phase A failure must leave events untouched)", store.deactivateCount)
	}
}

func TestRolloverGuild_TwoExpiredEventsForOneGuildBothRollover(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := snapshotsWithNoFailures()
	es := &mockCompletionEvents{}
	s := completionSchedulerWithEvents(store, snapshot, es)

	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
		{ID: 2, GuildID: "g1", Type: "sotw", EndTime: time.Now().Add(-time.Hour)},
	}
	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 2 {
		t.Errorf("PayWeek called %d times, want 2 (one per event)", snapshot.calcCount)
	}
	if store.deactivateCount != 2 {
		t.Errorf("DeactivateEvent called %d times, want 2 (one per event)", store.deactivateCount)
	}
	if es.commitCount != 2 {
		t.Errorf("CommitRolloverEvent called %d times, want 2 (one per event)", es.commitCount)
	}
}

func TestProcessEventCompletionsForEvents_PerGuildIsolation(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			// g1 has a transient (429) failure; g2 has a success only.
			FailedUpdates: []competition.FailedAccountUpdate{
				{AccountID: 10, GuildID: "g1", RSN: "P1", Error: &osrs.RateLimitError{Message: "429"}},
			},
			SuccessfulPairs: []competition.SuccessfulAccountUpdate{
				{AccountID: 20, GuildID: "g2", RSN: "P2"},
			},
			TotalAccounts: 2,
		},
	}
	s := completionScheduler(store, snapshot)

	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
		{ID: 2, GuildID: "g2", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
	}
	s.processEventCompletionsForEvents(t.Context(), events)

	for _, id := range store.deactivatedIDs {
		if id == 1 {
			t.Error("event 1 (guild g1, transient failure) was deactivated, want its rollover deferred")
		}
	}
	deactivatedG2 := false
	for _, id := range store.deactivatedIDs {
		if id == 2 {
			deactivatedG2 = true
		}
	}
	if !deactivatedG2 {
		t.Error("event 2 (guild g2, no failures) is still active, want it rolled over")
	}
}

func snapshotsWithNoFailures() *mockCompletionSnapshots {
	return &mockCompletionSnapshots{
		updateResult: &competition.UpdateSnapshotsForEventsResult{
			FailedUpdates: nil,
			TotalAccounts: 1,
		},
	}
}

func TestRolloverGuild_CommitFailureAbortsBeforeSecondEvent(t *testing.T) {
	store := &mockCompletionStore{}
	snapshot := snapshotsWithNoFailures()
	es := &mockCompletionEvents{
		commitFn: func(_ context.Context, prepared *competition.PreparedRolloverEvent, _ map[int64]competition.FetchedStats) error {
			if prepared.Event.Type == "botw" {
				return fmt.Errorf("db write failed")
			}
			return nil
		},
	}
	s := completionSchedulerWithEvents(store, snapshot, es)

	events := []*database.Event{
		{ID: 1, GuildID: "g1", Type: "botw", EndTime: time.Now().Add(-time.Hour)},
		{ID: 2, GuildID: "g1", Type: "sotw", EndTime: time.Now().Add(-time.Hour)},
	}
	s.processEventCompletionsForEvents(t.Context(), events)

	if snapshot.calcCount != 1 {
		t.Errorf("PayWeek called %d times, want 1 (abort after first commit failure)", snapshot.calcCount)
	}
	if store.deactivateCount != 1 {
		t.Errorf("DeactivateEvent called %d times, want 1", store.deactivateCount)
	}
	if es.commitCount != 1 {
		t.Errorf("CommitRolloverEvent called %d times, want 1", es.commitCount)
	}
}
