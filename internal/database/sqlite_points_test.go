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
		PointSourcePB: "pb", PointSourceSplit: "split",
	} {
		if string(got) != want {
			t.Errorf("stored source is %q, want %q", got, want)
		}
	}
}

// Two runs at the same time both pass the check before the transaction, so the
// one inside it must stop the second, also for other members.
func TestPayoutsAreSavedOnce(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	payout := func(user string, source PointSource, key string) []*PointPayout {
		return []*PointPayout{{GuildID: "g1", DiscordUserID: user, Source: source, Amount: 10, Quarter: "2027-Q1", OnceKey: key, PaidAt: time.Now()}}
	}
	for i, user := range []string{"u1", "u2"} {
		want := i == 0
		saved, err := store.SavePointPayoutsOnce(ctx, "g1", PointSourceBOTWMinimum, "2027-01-03", payout(user, PointSourceBOTWMinimum, "2027-01-03"))
		if err != nil || saved != want {
			t.Errorf("SavePointPayoutsOnce(%s) = %v, %v, want %v", user, saved, err, want)
		}
		settled, err := store.SettleQuarter(ctx, "g1", "2027-Q1", payout(user, PointSourceQuarterTop3, "2027-Q1"), time.Now())
		if err != nil || settled != want {
			t.Errorf("SettleQuarter(%s) = %v, %v, want %v", user, settled, err, want)
		}
	}
	for user, want := range map[string]int{"u1": 20, "u2": 0} {
		if got, err := store.TotalPoints(ctx, "g1", user); err != nil || got != want {
			t.Errorf("TotalPoints(%s) = %d, %v, want %d", user, got, err, want)
		}
	}
}

func TestCreateEventsWithSnapshotsSavesAllOrNone(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	account := &Account{RSN: "Zezima", DiscordUserID: "u1", IsActive: true}
	if err := store.SaveAccount(ctx, account); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	start := func(accountID int64) error {
		var events []*EventWithSnapshots
		for _, eventType := range []EventType{EventTypeBOTW, EventTypeSOTW} {
			events = append(events, &EventWithSnapshots{
				Event:     &Event{GuildID: "g1", Type: eventType, StartTime: time.Now(), EndTime: time.Now().Add(time.Hour), IsActive: true},
				Snapshots: []*Snapshot{{AccountID: account.ID, StartValue: 5, CurrentValue: 5}},
			})
		}
		events[1].Snapshots[0].AccountID = accountID
		return store.CreateEventsWithSnapshots(ctx, events)
	}
	count := func() (events, snapshots int) {
		t.Helper()
		if err := store.db.QueryRow(`SELECT (SELECT COUNT(*) FROM events), (SELECT COUNT(*) FROM snapshots)`).Scan(&events, &snapshots); err != nil {
			t.Fatal(err)
		}
		return events, snapshots
	}
	if err := start(999); err == nil {
		t.Error("CreateEventsWithSnapshots() with an unknown account succeeded")
	}
	if events, snapshots := count(); events != 0 || snapshots != 0 {
		t.Errorf("%d events and %d snapshots after a failure, want none", events, snapshots)
	}
	if err := start(account.ID); err != nil {
		t.Fatalf("CreateEventsWithSnapshots: %v", err)
	}
	if events, snapshots := count(); events != 2 || snapshots != 2 {
		t.Errorf("%d events and %d snapshots, want 2 of each", events, snapshots)
	}
}

// Quarters that were settled by the version before get no post about their winners.
func TestWinnersPostsOnAnExistingDatabase(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "existing.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`ALTER TABLE settled_quarters DROP COLUMN winners_post;
		INSERT INTO settled_quarters (guild_id, quarter, settled_at) VALUES ('g1', '2026-Q4', '2027-01-03')`); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if store, err = NewSQLiteStore(path); err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	bonus := &PointPayout{GuildID: "g1", DiscordUserID: "u1", Source: PointSourceQuarterTop3, Amount: 5, Quarter: "2027-Q1", OnceKey: "2027-Q1", PaidAt: time.Now()}
	if _, err := store.SettleQuarter(ctx, "g1", "2027-Q1", []*PointPayout{bonus}, time.Now()); err != nil {
		t.Fatalf("SettleQuarter: %v", err)
	}
	// The version before does not know the column.
	if _, err := store.db.Exec(`INSERT INTO settled_quarters (guild_id, quarter, settled_at) VALUES ('g1', '2027-Q2', '2027-07-04')`); err != nil {
		t.Fatal(err)
	}
	if due, posted, err := store.WinnersPosts(ctx, "g1"); err != nil || len(due) != 1 || due[0] != "2027-Q1" || len(posted) != 0 {
		t.Errorf("WinnersPosts() = %v, %v, %v, want only 2027-Q1 due", due, posted, err)
	}
	if err := store.SaveWinnersPost(ctx, "g1", "2027-Q1", "m1"); err != nil {
		t.Fatalf("SaveWinnersPost: %v", err)
	}
	if due, posted, err := store.WinnersPosts(ctx, "g1"); err != nil || len(due) != 0 || len(posted) != 1 || posted[0] != "m1" {
		t.Errorf("WinnersPosts() = %v, %v, %v, want the message m1", due, posted, err)
	}
}
