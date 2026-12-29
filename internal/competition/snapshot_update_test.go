package competition

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

// memSnapshotStore is an in-memory SnapshotStore.
type memSnapshotStore struct {
	accounts        map[int64]*database.Account
	guildAccounts   map[string][]int64
	snapshots       map[int64]*database.Snapshot // by snapshot ID
	nextSnapshotID  int64
	snapshotsErr    error // returned by SnapshotsByEvent
	createErr       error // returned by CreateSnapshot
	unresolvedNotes map[string][]*database.MissingAccountNotification
}

func newMemSnapshotStore() *memSnapshotStore {
	return &memSnapshotStore{
		accounts:       make(map[int64]*database.Account),
		guildAccounts:  make(map[string][]int64),
		snapshots:      make(map[int64]*database.Snapshot),
		nextSnapshotID: 100,
	}
}

func (m *memSnapshotStore) addAccount(guildID string, id int64, rsn, discordID string) {
	m.accounts[id] = &database.Account{ID: id, RSN: rsn, DiscordUserID: discordID}
	m.guildAccounts[guildID] = append(m.guildAccounts[guildID], id)
}

func (m *memSnapshotStore) addSnapshot(eventID, accountID, start, current int64) {
	m.nextSnapshotID++
	m.snapshots[m.nextSnapshotID] = &database.Snapshot{ID: m.nextSnapshotID, EventID: eventID, AccountID: accountID, StartValue: start, CurrentValue: current}
}

func (m *memSnapshotStore) AccountsByGuild(_ context.Context, guildID string) ([]*database.Account, error) {
	var out []*database.Account
	for _, id := range m.guildAccounts[guildID] {
		out = append(out, m.accounts[id])
	}
	return out, nil
}

func (m *memSnapshotStore) Account(_ context.Context, id int64) (*database.Account, error) {
	if a, ok := m.accounts[id]; ok {
		return a, nil
	}
	return nil, fmt.Errorf("account %d: %w", id, database.ErrNotFound)
}

func (m *memSnapshotStore) SnapshotsByEvent(_ context.Context, eventID int64) ([]*database.Snapshot, error) {
	if m.snapshotsErr != nil {
		return nil, m.snapshotsErr
	}
	var out []*database.Snapshot
	for _, s := range m.snapshots {
		if s.EventID == eventID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *memSnapshotStore) CreateSnapshot(_ context.Context, snap *database.Snapshot) error {
	if m.createErr != nil {
		return m.createErr
	}
	m.addSnapshot(snap.EventID, snap.AccountID, snap.StartValue, snap.CurrentValue)
	return nil
}

func (m *memSnapshotStore) UpdateSnapshotCurrentValue(_ context.Context, snapshotID, value int64) error {
	m.snapshots[snapshotID].CurrentValue = value
	return nil
}

func (m *memSnapshotStore) SnapshotsWithAccounts(_ context.Context, eventID int64) ([]*database.SnapshotWithAccount, error) {
	var out []*database.SnapshotWithAccount
	for _, s := range m.snapshots {
		if s.EventID == eventID {
			out = append(out, &database.SnapshotWithAccount{Snapshot: s, Account: m.accounts[s.AccountID]})
		}
	}
	return out, nil
}

func (m *memSnapshotStore) UnresolvedMissingAccountNotificationsByGuild(_ context.Context, guildID string) ([]*database.MissingAccountNotification, error) {
	return m.unresolvedNotes[guildID], nil
}

func (m *memSnapshotStore) SaveAccount(_ context.Context, acc *database.Account) error {
	m.accounts[acc.ID] = acc
	return nil
}

func (m *memSnapshotStore) ResolveMissingAccountNotification(context.Context, int64, string, time.Time) error {
	return nil
}

func (m *memSnapshotStore) Event(context.Context, int64) (*database.Event, error) {
	return nil, errors.New("not used")
}

func (m *memSnapshotStore) Snapshot(context.Context, int64, int64) (*database.Snapshot, error) {
	return nil, errors.New("not used")
}

// values returns "account:start->current" for every snapshot of eventID.
func (m *memSnapshotStore) values(eventID int64) []string {
	var out []string
	for _, s := range m.snapshots {
		if s.EventID == eventID {
			out = append(out, fmt.Sprintf("%d:%d->%d", s.AccountID, s.StartValue, s.CurrentValue))
		}
	}
	sort.Strings(out)
	return out
}

// fakeHiscores returns canned stats per RSN; RSNs without stats are not found.
type fakeHiscores struct {
	stats map[string]*osrs.PlayerStats
	errs  map[string]error
	calls []string
}

func (f *fakeHiscores) PlayerStats(_ context.Context, rsn string) (*osrs.PlayerStats, error) {
	f.calls = append(f.calls, rsn)
	if err, ok := f.errs[rsn]; ok {
		return nil, err
	}
	if s, ok := f.stats[rsn]; ok {
		return s, nil
	}
	return nil, &osrs.PlayerNotFoundError{RSN: rsn}
}

func vorkathKC(kc int) *osrs.PlayerStats {
	return &osrs.PlayerStats{Activities: []osrs.Activity{{Name: "Vorkath", Score: kc}}}
}

var vorkathEvent = &database.Event{ID: 1, GuildID: "g1", Type: database.EventTypeBOTW, BossesToTrack: `["Vorkath"]`}

func failedRSNs(failed []FailedAccountUpdate) []string {
	var out []string
	for _, f := range failed {
		out = append(out, f.RSN+": "+f.Reason())
	}
	sort.Strings(out)
	return out
}

func TestUpdateSnapshotsForEventsWithResult(t *testing.T) {
	store := newMemSnapshotStore()
	store.addAccount("g1", 1, "alice", "u1")   // has a snapshot: updated
	store.addAccount("g1", 2, "bob", "u2")     // no snapshot yet: created
	store.addAccount("g1", 3, "renamed", "u3") // not on hiscores
	store.addSnapshot(1, 1, 100, 100)
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{
		"alice": vorkathKC(130),
		"bob":   vorkathKC(40),
	}}
	svc := NewSnapshotService(store, hiscores)

	result, err := svc.UpdateSnapshotsForEventsWithResult(t.Context(), []*database.Event{vorkathEvent})
	if err != nil {
		t.Fatalf("UpdateSnapshotsForEventsWithResult() error = %v", err)
	}

	if diff := cmp.Diff([]string{"1:100->130", "2:40->40"}, store.values(1)); diff != "" {
		t.Errorf("snapshots after update mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"renamed: not on hiscores"}, failedRSNs(result.FailedUpdates)); diff != "" {
		t.Errorf("FailedUpdates mismatch (-want +got):\n%s", diff)
	}
	if got, want := len(result.SuccessfulPairs), 2; got != want {
		t.Errorf("len(SuccessfulPairs) = %d, want %d", got, want)
	}
	if got, want := result.TotalAccounts, 3; got != want {
		t.Errorf("TotalAccounts = %d, want %d", got, want)
	}
	if got := result.FetchedStats[1]; got != hiscores.stats["alice"] {
		t.Errorf("FetchedStats[1] = %v, want alice's stats for rollover reuse", got)
	}
}

func TestUpdateSnapshotsForEventsWithResultFetchesOncePerAccount(t *testing.T) {
	store := newMemSnapshotStore()
	store.addAccount("g1", 1, "alice", "u1")
	sotw := &database.Event{ID: 2, GuildID: "g1", Type: database.EventTypeSOTW, MetricJSONID: "Mining"}
	stats := vorkathKC(10)
	stats.Skills = []osrs.Skill{{Name: "Mining", XP: 5000}}
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"alice": stats}}
	svc := NewSnapshotService(store, hiscores)

	if _, err := svc.UpdateSnapshotsForEventsWithResult(t.Context(), []*database.Event{vorkathEvent, sotw}); err != nil {
		t.Fatalf("UpdateSnapshotsForEventsWithResult() error = %v", err)
	}

	if diff := cmp.Diff([]string{"alice"}, hiscores.calls); diff != "" {
		t.Errorf("hiscores calls mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"1:10->10"}, store.values(1)); diff != "" {
		t.Errorf("BOTW snapshots mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"1:5000->5000"}, store.values(2)); diff != "" {
		t.Errorf("SOTW snapshots mismatch (-want +got):\n%s", diff)
	}
}

func TestUpdateSnapshotsForEventsWithResultSkipsParked(t *testing.T) {
	store := newMemSnapshotStore()
	for i, rsn := range []string{"a", "b", "c"} {
		store.addAccount("g1", int64(i+1), rsn, "u")
	}
	store.unresolvedNotes = map[string][]*database.MissingAccountNotification{
		"g1": {missing(3, "c", 72*time.Hour, time.Hour)},
	}
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"a": vorkathKC(1), "b": vorkathKC(2)}}
	svc := NewSnapshotService(store, hiscores)
	svc.now = func() time.Time { return parkNow }

	result, err := svc.UpdateSnapshotsForEventsWithResult(t.Context(), []*database.Event{vorkathEvent})
	if err != nil {
		t.Fatalf("UpdateSnapshotsForEventsWithResult() error = %v", err)
	}

	sort.Strings(hiscores.calls)
	if diff := cmp.Diff([]string{"a", "b"}, hiscores.calls); diff != "" {
		t.Errorf("hiscores calls mismatch (-want +got):\n%s", diff)
	}
	if len(result.FailedUpdates) != 0 || len(result.ParkedAccounts) != 1 || result.TotalAccounts != 2 {
		t.Errorf("result = %d failed, %d parked, %d total; want 0, 1, 2", len(result.FailedUpdates), len(result.ParkedAccounts), result.TotalAccounts)
	}
}

func TestUpdateSnapshotsForEventsWithResultSnapshotLoadError(t *testing.T) {
	store := newMemSnapshotStore()
	store.addAccount("g1", 1, "alice", "u1")
	store.snapshotsErr = errors.New("database is locked")
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"alice": vorkathKC(5)}}
	svc := NewSnapshotService(store, hiscores)

	if _, err := svc.UpdateSnapshotsForEventsWithResult(t.Context(), []*database.Event{vorkathEvent}); err != nil {
		t.Fatalf("UpdateSnapshotsForEventsWithResult() error = %v", err)
	}

	// Without the event's existing snapshots, creating "missing" ones could
	// duplicate them, so the event is skipped this run.
	if len(hiscores.calls) != 0 {
		t.Errorf("hiscores called for %v, want no calls when snapshots failed to load", hiscores.calls)
	}
}

func TestUpdateSnapshotsForEventsWithResultStoreError(t *testing.T) {
	store := newMemSnapshotStore()
	store.addAccount("g1", 1, "alice", "u1")
	store.createErr = errors.New("disk full")
	hiscores := &fakeHiscores{stats: map[string]*osrs.PlayerStats{"alice": vorkathKC(5)}}
	svc := NewSnapshotService(store, hiscores)

	_, err := svc.UpdateSnapshotsForEventsWithResult(t.Context(), []*database.Event{vorkathEvent})
	if !errors.Is(err, store.createErr) {
		t.Errorf("UpdateSnapshotsForEventsWithResult() error = %v, want %v", err, store.createErr)
	}
}
