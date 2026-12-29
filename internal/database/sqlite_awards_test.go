package database

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// awardOf pays 3,000 points to each of the members of a submission.
func awardOf(source PointSource, submissionID int64, category string, members ...ProofMember) *Award {
	return &Award{Source: source, SubmissionID: submissionID, CategorySlug: category, Points: 3000, Members: members,
		PaidAt: time.Now().UTC(), Quarter: "2027-Q1", QuarterLimit: 25_000, RankOf: func(points int) int { return 1 + points/3000 }}
}

func newAwardStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "bot.db")) // several connections do not share a database in memory
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.SaveGuild(t.Context(), &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	for _, user := range []string{"u1", "u2"} {
		if err := store.EnsureParticipant(t.Context(), user, "g1"); err != nil {
			t.Fatalf("EnsureParticipant: %v", err)
		}
	}
	return store
}

func (s *SQLiteStore) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// failSecondPayout makes the database refuse the points of u2, as if it broke
// halfway an approval. It returns what repairs it.
func failSecondPayout(t *testing.T, store *SQLiteStore) (repair func()) {
	t.Helper()
	if _, err := store.db.Exec(`CREATE TRIGGER broken BEFORE INSERT ON point_payouts WHEN NEW.discord_user_id = 'u2' BEGIN SELECT RAISE(ABORT, 'disk is broken'); END`); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := store.db.Exec(`DROP TRIGGER broken`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPBApprovalAndPointsHappenTogether(t *testing.T) {
	ctx := t.Context()
	store := newAwardStore(t)
	submission := newPendingPBSubmission(t, store, "m1", 6000)
	members := []ProofMember{{"u1", "Ada"}, {"u2", "Bram"}}
	approve := func() error {
		_, err := store.ApprovePBSubmissionWithRecord(ctx, submission.ID, "admin", time.Now().UTC(), recordFor(submission), func([]*PBRecord) *Award {
			return awardOf(PointSourcePB, submission.ID, submission.CategorySlug, members...)
		})
		return err
	}

	repair := failSecondPayout(t, store)
	if err := approve(); err == nil || !strings.Contains(err.Error(), "disk is broken") {
		t.Fatalf("approval on a broken database = %v, want its error", err)
	}
	for _, query := range []string{`SELECT COUNT(*) FROM point_payouts`, `SELECT COUNT(*) FROM pb_records`, `SELECT COUNT(*) FROM member_ranks`, `SELECT COUNT(*) FROM pb_submissions WHERE status <> 'pending'`} {
		if n := store.count(t, query); n != 0 {
			t.Errorf("%s = %d after an approval that failed, want 0", query, n)
		}
	}

	repair()
	if err := approve(); err != nil {
		t.Fatalf("approval after the repair: %v", err)
	}
	if err := approve(); err != ErrPBSubmissionNotPending {
		t.Errorf("second approval = %v, want ErrPBSubmissionNotPending", err)
	}
	paid, err := store.PaidForProof(ctx, "g1", PointSourcePB, submission.ID, members)
	if err != nil || len(paid) != 2 || paid[0].Points != 3000 || paid[1].Points != 3000 {
		t.Errorf("PaidForProof() = %+v, %v, want 3000 each", paid, err)
	}
}

// Two PBs in the same category at the same moment never pay a member twice.
func TestPBApprovalsAtTheSameMoment(t *testing.T) {
	store := newAwardStore(t)
	var wg sync.WaitGroup
	for i, message := range []string{"m1", "m2", "m3", "m4"} {
		submission := newPendingPBSubmission(t, store, message, int64(6000-i))
		submission.DiscordUserID = "sender " + message
		wg.Go(func() {
			if _, err := store.ApprovePBSubmissionWithRecord(t.Context(), submission.ID, "admin", time.Now().UTC(), recordFor(submission), func([]*PBRecord) *Award {
				return awardOf(PointSourcePB, submission.ID, submission.CategorySlug, ProofMember{"u1", "Ada"})
			}); err != nil {
				t.Errorf("approve: %v", err)
			}
		})
	}
	wg.Wait()
	if total, err := store.TotalPoints(t.Context(), "g1", "u1"); err != nil || total != 3000 {
		t.Errorf("points = %d, %v, want 3000", total, err)
	}
}

func TestPBTeammatesAreStored(t *testing.T) {
	store := newAwardStore(t)
	want := []ProofMember{{"u2", "Bram"}, {"u9", "Ada, the 2nd"}}
	now := time.Now().UTC()
	submission := &PBSubmission{GuildID: "g1", CategorySlug: "inferno", DiscordUserID: "u1", Status: PBSubmissionPending, Teammates: want, CreatedAt: now, UpdatedAt: now}
	if err := store.CreatePBSubmission(t.Context(), submission); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdatePBSubmissionProofMessageID(t.Context(), submission.ID, "m1", now); err != nil {
		t.Fatal(err)
	}
	got, err := store.PBSubmissionByProofMessageID(t.Context(), "g1", "m1")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got.Teammates); diff != "" {
		t.Errorf("teammates (-want +got):\n%s", diff)
	}
	if err := store.DeleteGuild(t.Context(), "g1"); err != nil {
		t.Fatal(err)
	}
	if n := store.count(t, `SELECT COUNT(*) FROM pb_teammates`); n != 0 {
		t.Errorf("%d teammates left after the bot left the server, want none", n)
	}
}
