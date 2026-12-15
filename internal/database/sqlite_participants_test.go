package database

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestGetTotalGainedByParticipant(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	guildID := "guild1"
	// Create guild and participants so foreign keys are satisfied
	if err := store.SaveGuild(ctx, &Guild{GuildID: guildID}); err != nil {
		t.Fatalf("save guild: %v", err)
	}
	if err := store.SaveParticipant(ctx, &Participant{DiscordUserID: "user1", GuildID: guildID}); err != nil {
		t.Fatalf("save participant: %v", err)
	}
	if err := store.SaveParticipant(ctx, &Participant{DiscordUserID: "user2", GuildID: guildID}); err != nil {
		t.Fatalf("save participant: %v", err)
	}
	// Create accounts (linked to participants by discord_user_id)
	if err := store.SaveAccount(ctx, &Account{RSN: "P1", DiscordUserID: "user1"}); err != nil {
		t.Fatalf("save account 1: %v", err)
	}
	acc2 := &Account{RSN: "P2", DiscordUserID: "user1"}
	if err := store.SaveAccount(ctx, acc2); err != nil {
		t.Fatalf("save account 2: %v", err)
	}
	acc3 := &Account{RSN: "P3", DiscordUserID: "user2"}
	if err := store.SaveAccount(ctx, acc3); err != nil {
		t.Fatalf("save account 3: %v", err)
	}

	// Create two SOTW events
	start1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	event1 := &Event{
		GuildID: guildID, Type: "sotw", WeekNumber: 1, MetricJSONID: "Attack",
		StartTime: start1, EndTime: start1.Add(7 * 24 * time.Hour), IsActive: false,
		PointsPerXP: 0.001, XPThreshold: 1000,
	}
	if err := store.CreateEvent(ctx, event1); err != nil {
		t.Fatalf("create event 1: %v", err)
	}
	event2 := &Event{
		GuildID: guildID, Type: "sotw", WeekNumber: 2, MetricJSONID: "Strength",
		StartTime: start1.Add(7 * 24 * time.Hour), EndTime: start1.Add(14 * 24 * time.Hour), IsActive: false,
		PointsPerXP: 0.001, XPThreshold: 1000,
	}
	if err := store.CreateEvent(ctx, event2); err != nil {
		t.Fatalf("create event 2: %v", err)
	}

	// Get account IDs (SaveAccount with AUTOINCREMENT sets ID)
	acc2, _ = store.AccountByRSN(ctx, "P2", "user1")
	acc3, _ = store.AccountByRSN(ctx, "P3", "user2")
	if acc2 == nil || acc3 == nil {
		t.Fatal("accounts not found")
	}

	// Snapshots: user1 has two accounts, each with gain in two events
	// Account 2: event1 gain 1000, event2 gain 2000 -> total 3000 for user1
	// Account 3: event1 gain 500, event2 gain 500 -> total 1000 for user2
	for _, row := range []struct {
		eventID        int64
		accountID      int64
		start, current int64
	}{
		{event1.ID, acc2.ID, 1000, 2000},
		{event2.ID, acc2.ID, 2000, 4000},
		{event1.ID, acc3.ID, 500, 1000},
		{event2.ID, acc3.ID, 1000, 1500},
	} {
		if err := store.CreateSnapshot(ctx, &Snapshot{
			EventID: row.eventID, AccountID: row.accountID,
			StartValue: row.start, CurrentValue: row.current,
		}); err != nil {
			t.Fatalf("create snapshot: %v", err)
		}
	}

	got, err := store.TotalGainedByParticipant(ctx, guildID, "sotw")
	if err != nil {
		t.Fatalf("TotalGainedByParticipant: %v", err)
	}
	// user1: (2000-1000)+(4000-2000) = 3000
	if got["user1"] != 3000 {
		t.Errorf("user1 total gained: want 3000, got %d", got["user1"])
	}
	// user2: (1000-500)+(1500-1000) = 1000
	if got["user2"] != 1000 {
		t.Errorf("user2 total gained: want 1000, got %d", got["user2"])
	}
}

func TestEnsureParticipantKeepsExistingPoints(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	const guildID, userID = "guild1", "user1"
	if err := store.SaveGuild(ctx, &Guild{GuildID: guildID}); err != nil {
		t.Fatalf("save guild: %v", err)
	}

	// New participant is created with zero points.
	if err := store.EnsureParticipant(ctx, userID, guildID); err != nil {
		t.Fatalf("EnsureParticipant (create): %v", err)
	}
	p, err := store.Participant(ctx, userID, guildID)
	if err != nil {
		t.Fatalf("Participant: %v", err)
	}
	if p.TotalPointsBOTW != 0 || p.TotalPointsSOTW != 0 {
		t.Fatalf("new participant points = (%d, %d), want (0, 0)", p.TotalPointsBOTW, p.TotalPointsSOTW)
	}

	// Existing participant's points survive a second EnsureParticipant.
	if err := store.UpdateParticipantPoints(ctx, []*ParticipantPointUpdate{
		{DiscordUserID: userID, GuildID: guildID, BOTWPoints: 40, SOTWPoints: 12},
	}); err != nil {
		t.Fatalf("UpdateParticipantPoints: %v", err)
	}
	if err := store.EnsureParticipant(ctx, userID, guildID); err != nil {
		t.Fatalf("EnsureParticipant (existing): %v", err)
	}
	p, err = store.Participant(ctx, userID, guildID)
	if err != nil {
		t.Fatalf("Participant: %v", err)
	}
	if p.TotalPointsBOTW != 40 || p.TotalPointsSOTW != 12 {
		t.Errorf("points after EnsureParticipant = (%d, %d), want (40, 12)", p.TotalPointsBOTW, p.TotalPointsSOTW)
	}
}

func TestGetParticipantNotFound(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	p, err := store.Participant(ctx, "nobody", "guild1")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Participant err = %v, want ErrNotFound", err)
	}
	if p != nil {
		t.Errorf("Participant returned %+v alongside an error, want nil", p)
	}
}

func TestParticipantsByGuildAndDelete(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1", "g2")
	mustSaveParticipant(t, store, "u1", "g1")
	mustSaveParticipant(t, store, "u2", "g1")
	mustSaveParticipant(t, store, "u1", "g2")

	userIDs := func(guildID string) []string {
		t.Helper()
		participants, err := store.ParticipantsByGuild(ctx, guildID)
		if err != nil {
			t.Fatalf("ParticipantsByGuild(%q): %v", guildID, err)
		}
		var ids []string
		for _, p := range participants {
			if p.GuildID != guildID {
				t.Errorf("ParticipantsByGuild(%q) returned a participant of guild %q", guildID, p.GuildID)
			}
			ids = append(ids, p.DiscordUserID)
		}
		slices.Sort(ids) // the query has no ORDER BY
		return ids
	}

	if diff := cmp.Diff([]string{"u1", "u2"}, userIDs("g1")); diff != "" {
		t.Errorf("ParticipantsByGuild(g1) mismatch (-want +got):\n%s", diff)
	}

	if err := store.DeleteParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatalf("DeleteParticipant: %v", err)
	}
	if diff := cmp.Diff([]string{"u2"}, userIDs("g1")); diff != "" {
		t.Errorf("ParticipantsByGuild(g1) after delete mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"u1"}, userIDs("g2")); diff != "" {
		t.Errorf("ParticipantsByGuild(g2) after deleting u1 from g1 mismatch (-want +got):\n%s", diff)
	}
}
