package pb

import (
	"context"
	"errors"
	"testing"
	"time"

	"osrs-events/internal/database"
)

// fakeProofQueue records what SubmitPB posts to the proof queue.
type fakeProofQueue struct {
	postedTo   string
	posted     *database.PBSubmission
	postErr    error
	messageID  string
	removedIDs []string
}

func (q *fakeProofQueue) PostForReview(channelID string, submission *database.PBSubmission, _ *database.PBCategory) (string, error) {
	if q.postErr != nil {
		return "", q.postErr
	}
	q.postedTo = channelID
	q.posted = submission
	return q.messageID, nil
}

func (q *fakeProofQueue) RemoveReview(_, messageID string) error {
	q.removedIDs = append(q.removedIDs, messageID)
	return nil
}

// submitQueueStore lets SubmitPB run end to end and records the saved
// proof URL and proof message ID.
type submitQueueStore struct {
	submitAbandonStore
	proofURL     string
	messageID    string
	messageIDErr error
}

func (m *submitQueueStore) UpdatePBSubmissionProofURL(_ context.Context, _ int64, proofURL string, _ time.Time) error {
	m.proofURL = proofURL
	return nil
}

func (m *submitQueueStore) UpdatePBSubmissionProofMessageID(_ context.Context, _ int64, messageID string, _ time.Time) error {
	if m.messageIDErr != nil {
		return m.messageIDErr
	}
	m.messageID = messageID
	return nil
}

func newSubmitQueueStore() *submitQueueStore {
	return &submitQueueStore{submitAbandonStore: submitAbandonStore{submitPBMockStore: submitPBMockStore{
		category: &database.PBCategory{Slug: "inferno", DisplayName: "The Inferno", IsActive: true},
		guild:    &database.Guild{GuildID: "g1", PBProofsChannelID: "proofs"},
	}}}
}

func submitInput() *SubmissionInput {
	timeText := "1:02:03.40"
	return &SubmissionInput{
		GuildID:       "g1",
		CategorySlug:  "inferno",
		DiscordUserID: "user-1",
		DisplayName:   "Zezima",
		Teammates:     []database.ProofMember{{DiscordUserID: "user-2", DisplayName: "Lynx Titan"}},
		TimeText:      &timeText,
		ProofURL:      "https://cdn.discordapp.com/attachments/1/2/proof.png",
	}
}

func TestSubmitPB_PostsStoredProofToQueue(t *testing.T) {
	store := newSubmitQueueStore()
	queue := &fakeProofQueue{messageID: "review-msg"}
	service := NewService(store, &mockProofStore{}, queue, nil)

	submission, category, err := service.SubmitPB(t.Context(), submitInput())
	if err != nil {
		t.Fatalf("SubmitPB: %v", err)
	}
	if category.Slug != "inferno" {
		t.Errorf("category = %q, want inferno", category.Slug)
	}
	if queue.postedTo != "proofs" {
		t.Errorf("posted to channel %q, want the proof queue channel", queue.postedTo)
	}
	// The review must show the durable copy, not the expiring Discord link.
	if want := "https://proof.example/99.png"; queue.posted.ProofURL != want || store.proofURL != want {
		t.Errorf("proof URL posted %q, saved %q; want %q", queue.posted.ProofURL, store.proofURL, want)
	}
	if store.messageID != "review-msg" || submission.ProofMessageID == nil || *submission.ProofMessageID != "review-msg" {
		t.Errorf("proof message ID not saved: store=%q", store.messageID)
	}
	if got := submission.LeaderboardDisplayName; got != "Zezima, Lynx Titan" {
		t.Errorf("LeaderboardDisplayName = %q, want submitter and teammates", got)
	}
	if submission.TimeCentiseconds == nil || *submission.TimeCentiseconds != 372340 {
		t.Errorf("TimeCentiseconds = %v, want 372340", submission.TimeCentiseconds)
	}
}

func TestSubmitPB_PostFailureAbandonsSubmission(t *testing.T) {
	store := newSubmitQueueStore()
	queue := &fakeProofQueue{postErr: errors.New("discord down")}
	service := NewService(store, &mockProofStore{}, queue, nil)

	if _, _, err := service.SubmitPB(t.Context(), submitInput()); err == nil {
		t.Fatal("SubmitPB succeeded although posting the review failed")
	}
	if store.rejectedBy != database.SystemReviewerID {
		t.Errorf("submission not closed after a failed post (rejectedBy=%q)", store.rejectedBy)
	}
}

func TestSubmitPB_MessageIDSaveFailureRemovesReview(t *testing.T) {
	store := newSubmitQueueStore()
	store.messageIDErr = errors.New("database locked")
	queue := &fakeProofQueue{messageID: "review-msg"}
	service := NewService(store, &mockProofStore{}, queue, nil)

	if _, _, err := service.SubmitPB(t.Context(), submitInput()); err == nil {
		t.Fatal("SubmitPB succeeded although saving the message ID failed")
	}
	if store.rejectedBy != database.SystemReviewerID {
		t.Errorf("submission not closed (rejectedBy=%q)", store.rejectedBy)
	}
	if len(queue.removedIDs) != 1 || queue.removedIDs[0] != "review-msg" {
		t.Errorf("orphaned review message not removed: %v", queue.removedIDs)
	}
}
