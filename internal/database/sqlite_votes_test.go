package database

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// A production database from before the weekly vote gets the new tables and
// column, keeps its events, and has its past weeks counted.
func TestVoteMigrationOnExistingDatabase(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	for _, q := range []string{
		`DROP TABLE metric_weeks`, `DROP TABLE metric_polls`, `DROP TABLE forced_metrics`,
		`ALTER TABLE events DROP COLUMN picked_by`,
		`INSERT INTO guilds (guild_id) VALUES ('g1')`,
		`INSERT INTO accounts (id, rsn, discord_user_id) VALUES (1, 'main', 'u1'), (2, 'alt', 'u1'), (3, 'low', 'u2')`,
		`INSERT INTO events (id, guild_id, type, week_number, metric_json_id, bosses_to_track, start_time, end_time, is_active, points_per_kc, points_per_xp, threshold_kc, xp_threshold) VALUES
			(1, 'g1', 'sotw', 1, 'Mining', '', '2026-12-13 22:00:00 +0000 UTC', '2026-12-20 22:00:00 +0000 UTC', 0, 0, 0.001, 0, 1000),
			(2, 'g1', 'sotw', 2, 'Fishing', '', '2026-12-20 22:00:00 +0000 UTC', '2026-12-27 22:00:00 +0000 UTC', 1, 0, 0.001, 0, 1000)`,
		`INSERT INTO snapshots (event_id, account_id, start_value, current_value) VALUES (1, 1, 0, 600), (1, 2, 0, 400), (1, 3, 0, 999), (2, 3, 0, 5000)`,
	} {
		if _, err := store.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	store.Close()

	for range 2 { // the second start must not count anything again
		store, err = NewSQLiteStore(path)
		if err != nil {
			t.Fatalf("NewSQLiteStore on the old database: %v", err)
		}
		t.Cleanup(func() { store.Close() })
		scores, err := store.MetricScores(ctx, "g1", EventTypeSOTW)
		if err != nil {
			t.Fatalf("MetricScores: %v", err)
		}
		if diff := cmp.Diff(map[string]int{"mining": 1}, scores); diff != "" {
			t.Errorf("MetricScores mismatch (-want +got):\n%s", diff)
		}
		running, err := store.ActiveEvent(ctx, "g1", EventTypeSOTW)
		if err != nil {
			t.Fatalf("ActiveEvent: %v", err)
		}
		if want := time.Date(2026, 12, 27, 22, 0, 0, 0, time.UTC); !running.EndTime.Equal(want) || running.PickedBy != PickedByUnknown {
			t.Errorf("running event = ends %v, picked by %q, want %v unchanged and unknown", running.EndTime, running.PickedBy, want)
		}
		store.Close()
	}
}

// The history survives clearing every table that names members.
func TestMetricScoresSurviveClearingMembers(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1", "g2")
	event := mustCreateEvent(t, store, &Event{GuildID: "g1", Type: EventTypeBOTW, MetricJSONID: "Vorkath", ThresholdKC: 5, IsActive: true, StartTime: time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)})
	acc := mustSaveAccount(t, store, "Main", "u1")
	if err := store.CreateSnapshot(ctx, &Snapshot{EventID: event.ID, AccountID: acc.ID, CurrentValue: 5}); err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if err := store.DeactivateEvent(ctx, event.ID); err != nil {
		t.Fatalf("DeactivateEvent: %v", err)
	}
	if err := store.DeactivateEvent(ctx, event.ID); err != nil { // a retry counts nothing twice
		t.Fatalf("DeactivateEvent again: %v", err)
	}
	for _, table := range []string{"snapshots", "accounts", "participants", "events"} {
		if _, err := store.db.Exec(`DELETE FROM ` + table); err != nil {
			t.Fatalf("clear %s: %v", table, err)
		}
	}
	scores, err := store.MetricScores(ctx, "g1", EventTypeBOTW)
	if err != nil {
		t.Fatalf("MetricScores: %v", err)
	}
	if diff := cmp.Diff(map[string]int{"vorkath": 1}, scores); diff != "" {
		t.Errorf("MetricScores mismatch (-want +got):\n%s", diff)
	}
	if other, err := store.MetricScores(ctx, "g2", EventTypeBOTW); err != nil || len(other) != 0 {
		t.Errorf("MetricScores(other guild) = %v, %v, want none", other, err)
	}

	if err := store.DeleteGuild(ctx, "g1"); err != nil {
		t.Fatalf("DeleteGuild: %v", err)
	}
	scores, err = store.MetricScores(ctx, "g1", EventTypeBOTW)
	if err != nil || len(scores) != 0 {
		t.Errorf("MetricScores after DeleteGuild = %v, %v, want none", scores, err)
	}
}
