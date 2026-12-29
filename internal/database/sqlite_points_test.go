package database

import (
	"path/filepath"
	"testing"
	"time"
)

func TestPointTablesAreAddedToAnExistingDatabase(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "existing.db")
	open := func() *SQLiteStore {
		t.Helper()
		store, err := NewSQLiteStore(path)
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		return store
	}
	store := open()
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	old := Participant{DiscordUserID: "u1", GuildID: "g1", TotalPointsBOTW: 1234, TotalPointsSOTW: 56}
	if err := store.SaveParticipant(ctx, &old); err != nil {
		t.Fatalf("SaveParticipant: %v", err)
	}
	if _, err := store.db.Exec(`DROP TABLE point_payouts; DROP TABLE settled_quarters`); err != nil {
		t.Fatal(err)
	}
	store.Close()

	store = open()
	defer store.Close()
	payout := &PointPayout{GuildID: "g1", DiscordUserID: "u1", Source: PointSourceCorrection, Amount: 5, Quarter: "2027-Q1", PaidAt: time.Now()}
	if err := store.SavePointPayout(ctx, payout); err != nil {
		t.Fatalf("SavePointPayout: %v", err)
	}
	if total, err := store.TotalPoints(ctx, "g1", "u1"); err != nil || total != 5 {
		t.Errorf("TotalPoints() = %d, %v, want 5: old totals do not count", total, err)
	}
	if got, err := store.Participant(ctx, "u1", "g1"); err != nil || *got != old {
		t.Errorf("Participant() = %+v, %v, want the old totals %+v", got, err, old)
	}
}

func TestPointSourcesUnchanged(t *testing.T) {
	for got, want := range map[PointSource]string{
		PointSourceBOTWMinimum: "botw_minimum", PointSourceBOTWTop3: "botw_top3",
		PointSourceSOTWMinimum: "sotw_minimum", PointSourceSOTWTop3: "sotw_top3",
		PointSourceQuarterTop3: "quarter_top3", PointSourceCorrection: "correction",
	} {
		if string(got) != want {
			t.Errorf("stored source is %q, want %q", got, want)
		}
	}
}
