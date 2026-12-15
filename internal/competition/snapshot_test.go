package competition

import (
	"context"
	"testing"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

func TestCreateInitialSnapshotsForEventsFromStats(t *testing.T) {
	ctx := t.Context()
	event := &database.Event{
		ID:           100,
		GuildID:      "guild1",
		Type:         "sotw",
		MetricJSONID: "Attack",
		XPThreshold:  1000,
	}
	accounts := []*database.Account{
		{ID: 1, RSN: "P1", DiscordUserID: "u1"},
		{ID: 2, RSN: "P2", DiscordUserID: "u2"},
	}
	statsByAccountID := map[int64]*osrs.PlayerStats{
		1: {
			Skills: []osrs.Skill{{Name: "Attack", XP: 50000}},
		},
		2: {
			Skills: []osrs.Skill{{Name: "Attack", XP: 100000}},
		},
	}

	var created []*database.Snapshot
	store := &fakeSnapshotStoreForFromStats{
		getAccountsByGuildFn: func(ctx context.Context, guildID string) ([]*database.Account, error) {
			if guildID != "guild1" {
				return nil, nil
			}
			return accounts, nil
		},
		createSnapshotFn: func(ctx context.Context, snap *database.Snapshot) error {
			created = append(created, snap)
			return nil
		},
	}
	svc := NewSnapshotService(store, nil)

	err := svc.CreateInitialSnapshotsForEventsFromStats(ctx, []*database.Event{event}, statsByAccountID)
	if err != nil {
		t.Fatalf("CreateInitialSnapshotsForEventsFromStats() error = %v", err)
	}

	if len(created) != 2 {
		t.Fatalf("CreateInitialSnapshotsForEventsFromStats() created %d snapshots, want 2", len(created))
	}
	byAccount := make(map[int64]*database.Snapshot)
	for _, s := range created {
		byAccount[s.AccountID] = s
	}
	if s := byAccount[1]; s == nil || s.EventID != 100 || s.StartValue != 50000 || s.CurrentValue != 50000 {
		t.Errorf("snapshot for account 1 = %+v, want event 100 starting at 50000", byAccount[1])
	}
	if s := byAccount[2]; s == nil || s.EventID != 100 || s.StartValue != 100000 || s.CurrentValue != 100000 {
		t.Errorf("snapshot for account 2 = %+v, want event 100 starting at 100000", byAccount[2])
	}
}

func TestCreateInitialSnapshotsForEventsFromStats_skipsAccountWithoutStats(t *testing.T) {
	ctx := t.Context()
	event := &database.Event{
		ID:           100,
		GuildID:      "guild1",
		Type:         "sotw",
		MetricJSONID: "Attack",
	}
	accounts := []*database.Account{
		{ID: 1, RSN: "P1", DiscordUserID: "u1"},
	}
	// No stats for account 1
	statsByAccountID := map[int64]*osrs.PlayerStats{}

	var created int
	store := &fakeSnapshotStoreForFromStats{
		getAccountsByGuildFn: func(ctx context.Context, guildID string) ([]*database.Account, error) {
			return accounts, nil
		},
		createSnapshotFn: func(ctx context.Context, snap *database.Snapshot) error {
			created++
			return nil
		},
	}
	svc := NewSnapshotService(store, nil)

	err := svc.CreateInitialSnapshotsForEventsFromStats(ctx, []*database.Event{event}, statsByAccountID)
	if err != nil {
		t.Fatalf("CreateInitialSnapshotsForEventsFromStats() error = %v", err)
	}
	if created != 0 {
		t.Errorf("CreateInitialSnapshotsForEventsFromStats(no stats) created %d snapshots, want 0", created)
	}
}

// fakeSnapshotStoreForFromStats implements the minimal SnapshotStore needed for CreateInitialSnapshotsForEventsFromStats.
type fakeSnapshotStoreForFromStats struct {
	getAccountsByGuildFn func(ctx context.Context, guildID string) ([]*database.Account, error)
	createSnapshotFn     func(ctx context.Context, snap *database.Snapshot) error
	unresolved           map[string][]*database.MissingAccountNotification // by guild
	unresolvedErr        error
}

func (f *fakeSnapshotStoreForFromStats) AccountsByGuild(ctx context.Context, guildID string) ([]*database.Account, error) {
	if f.getAccountsByGuildFn != nil {
		return f.getAccountsByGuildFn(ctx, guildID)
	}
	return nil, nil
}

func (f *fakeSnapshotStoreForFromStats) CreateSnapshot(ctx context.Context, snap *database.Snapshot) error {
	if f.createSnapshotFn != nil {
		return f.createSnapshotFn(ctx, snap)
	}
	return nil
}

func (f *fakeSnapshotStoreForFromStats) Event(context.Context, int64) (*database.Event, error) {
	return nil, nil
}
func (f *fakeSnapshotStoreForFromStats) Snapshot(context.Context, int64, int64) (*database.Snapshot, error) {
	return nil, nil
}
func (f *fakeSnapshotStoreForFromStats) UpdateSnapshotCurrentValue(context.Context, int64, int64) error {
	return nil
}
func (f *fakeSnapshotStoreForFromStats) SnapshotsByEvent(context.Context, int64) ([]*database.Snapshot, error) {
	return nil, nil
}
func (f *fakeSnapshotStoreForFromStats) Account(context.Context, int64) (*database.Account, error) {
	return nil, nil
}
func (f *fakeSnapshotStoreForFromStats) SnapshotsWithAccounts(context.Context, int64) ([]*database.SnapshotWithAccount, error) {
	return nil, nil
}
func (f *fakeSnapshotStoreForFromStats) UpdateParticipantPoints(context.Context, []*database.ParticipantPointUpdate) error {
	return nil
}

func (f *fakeSnapshotStoreForFromStats) UnresolvedMissingAccountNotificationsByGuild(_ context.Context, guildID string) ([]*database.MissingAccountNotification, error) {
	return f.unresolved[guildID], f.unresolvedErr
}

func (f *fakeSnapshotStoreForFromStats) SaveAccount(context.Context, *database.Account) error {
	return nil
}
func (f *fakeSnapshotStoreForFromStats) ResolveMissingAccountNotification(context.Context, int64, string, time.Time) error {
	return nil
}
