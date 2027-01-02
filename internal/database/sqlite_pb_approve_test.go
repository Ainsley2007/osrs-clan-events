package database

import (
	"errors"
	"testing"
	"time"
)

// newPendingPBSubmission creates a pending submission for user u1 in guild g1
// with the given time, reachable through proof message msgID.
func newPendingPBSubmission(t *testing.T, store *SQLiteStore, msgID string, timeCS int64) *PBSubmission {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC()
	timeText := "time"
	sub := &PBSubmission{
		GuildID: "g1", CategorySlug: "inferno", DiscordUserID: "u1",
		DisplayName: "PlayerOne", LeaderboardDisplayName: "PlayerOne",
		TimeText: &timeText, TimeCentiseconds: &timeCS,
		ProofURL: "https://proof.example/" + msgID + ".png",
		Status:   PBSubmissionPending, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.CreatePBSubmission(ctx, sub); err != nil {
		t.Fatalf("create submission: %v", err)
	}
	if err := store.UpdatePBSubmissionProofMessageID(ctx, sub.ID, msgID, now); err != nil {
		t.Fatalf("set proof message id: %v", err)
	}
	return sub
}

// noAward pays nothing for an approval.
func noAward([]*PBRecord) *Award { return nil }

func recordFor(sub *PBSubmission) *PBRecord {
	now := time.Now().UTC()
	return &PBRecord{
		GuildID: sub.GuildID, CategorySlug: sub.CategorySlug, DiscordUserID: sub.DiscordUserID,
		DisplayName: sub.DisplayName, TimeText: *sub.TimeText, TimeCentiseconds: *sub.TimeCentiseconds,
		ProofSubmissionID: sub.ID, ProofURL: sub.ProofURL, UpdatedAt: now, CreatedAt: now,
	}
}

func TestApprovePBSubmissionWithRecord(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("save guild: %v", err)
	}
	now := time.Now().UTC()

	// 1. A first PB is approved and recorded together.
	first := newPendingPBSubmission(t, store, "msg-1", 6000)
	if _, err := store.ApprovePBSubmissionWithRecord(ctx, first.ID, "admin", now, recordFor(first), noAward); err != nil {
		t.Fatalf("approve first: %v", err)
	}
	if _, err := store.PendingPBSubmissionByProofMessageID(ctx, "g1", "msg-1"); err == nil {
		t.Error("first submission still pending after approval")
	}
	rec, err := store.PBRecordByUserAndCategory(ctx, "g1", "inferno", "u1")
	if err != nil || rec.TimeCentiseconds != 6000 || rec.ProofSubmissionID != first.ID {
		t.Fatalf("record after first approval = %+v, %v; want 6000 from submission %d", rec, err, first.ID)
	}

	// 2. A slower time is refused as a whole: the record is unchanged AND the
	// submission is still pending, so an admin can still reject it.
	slower := newPendingPBSubmission(t, store, "msg-2", 6100)
	_, err = store.ApprovePBSubmissionWithRecord(ctx, slower.ID, "admin", now, recordFor(slower), noAward)
	if !errors.Is(err, ErrPBRecordNotImproved) {
		t.Fatalf("approve slower: err = %v, want ErrPBRecordNotImproved", err)
	}
	if _, err := store.PendingPBSubmissionByProofMessageID(ctx, "g1", "msg-2"); err != nil {
		t.Errorf("slower submission no longer pending after a refused approval: %v", err)
	}
	if err := store.RejectPBSubmission(ctx, slower.ID, "admin", now); err != nil {
		t.Errorf("refused submission cannot be rejected: %v", err)
	}
	if rec, _ := store.PBRecordByUserAndCategory(ctx, "g1", "inferno", "u1"); rec.TimeCentiseconds != 6000 {
		t.Errorf("record changed by a refused approval: %d", rec.TimeCentiseconds)
	}

	// 3. Approving an already-reviewed submission changes nothing.
	faster := newPendingPBSubmission(t, store, "msg-3", 5900)
	if err := store.RejectPBSubmission(ctx, faster.ID, "admin", now); err != nil {
		t.Fatalf("reject faster: %v", err)
	}
	_, err = store.ApprovePBSubmissionWithRecord(ctx, faster.ID, "admin", now, recordFor(faster), noAward)
	if !errors.Is(err, ErrPBSubmissionNotPending) {
		t.Fatalf("approve rejected submission: err = %v, want ErrPBSubmissionNotPending", err)
	}
	if rec, _ := store.PBRecordByUserAndCategory(ctx, "g1", "inferno", "u1"); rec.TimeCentiseconds != 6000 {
		t.Errorf("record changed by approving a rejected submission: %d", rec.TimeCentiseconds)
	}
}
