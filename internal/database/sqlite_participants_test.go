package database

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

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
	if err := store.SaveParticipant(ctx, &Participant{
		DiscordUserID: userID, GuildID: guildID, TotalPointsBOTW: 40, TotalPointsSOTW: 12,
	}); err != nil {
		t.Fatalf("SaveParticipant: %v", err)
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
