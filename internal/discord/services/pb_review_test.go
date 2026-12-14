package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/proofstorage"
)

func pendingSubmission(proofURL string) *database.PBSubmission {
	timeText := "00:59.00"
	timeCS := int64(5900)
	return &database.PBSubmission{
		ID:               42,
		GuildID:          "g1",
		CategorySlug:     "inferno",
		DiscordUserID:    "user-1",
		DisplayName:      "Alice",
		ProofURL:         proofURL,
		TimeText:         &timeText,
		TimeCentiseconds: &timeCS,
	}
}

func TestHandleApproval_RefusesSelfApproval(t *testing.T) {
	store := &approvalMockStore{pending: pendingSubmission(mockProofBaseURL + "42.png")}
	proofStore := &mockProofStore{}
	service := &PBService{store: store, proofStore: proofStore}

	_, err := service.HandleApproval(context.Background(), "g1", "msg-1", "user-1")
	if !errors.Is(err, ErrSelfApproval) {
		t.Fatalf("HandleApproval by the submitter: err = %v, want ErrSelfApproval", err)
	}
	if store.upsertCalled || store.approved {
		t.Error("self-approval reached the database")
	}
}

// TestHandleApproval_NotImprovingAtCommitKeepsSubmissionPending covers the
// race where the time stops being a PB between the check and the commit: the
// transaction refuses, the submission stays pending and its proof is kept.
func TestHandleApproval_NotImprovingAtCommitKeepsSubmissionPending(t *testing.T) {
	store := &approvalMockStore{
		pending:    pendingSubmission(mockProofBaseURL + "42.png"),
		approveErr: fmt.Errorf("pb submission 42: %w", database.ErrPBRecordNotImproved),
	}
	proofStore := &mockProofStore{}
	service := &PBService{store: store, proofStore: proofStore}

	_, err := service.HandleApproval(context.Background(), "g1", "msg-1", "mod-1")
	if !IsSubmissionNotImproving(err) {
		t.Fatalf("err = %v, want a not-improving error", err)
	}
	if store.approved {
		t.Error("submission was approved although the record did not improve")
	}
	if len(proofStore.deleted) != 0 {
		t.Errorf("proof deleted for a still-pending submission: %v", proofStore.deleted)
	}
}

func TestHandleApproval_UsesStoredProofWithoutReupload(t *testing.T) {
	stored := mockProofBaseURL + "42.png"
	store := &approvalMockStore{pending: pendingSubmission(stored)}
	proofStore := &mockProofStore{}
	service := &PBService{store: store, proofStore: proofStore}

	if _, err := service.HandleApproval(context.Background(), "g1", "msg-1", "mod-1"); err != nil {
		t.Fatalf("HandleApproval: %v", err)
	}
	if len(proofStore.persisted) != 0 {
		t.Errorf("proof re-uploaded although already stored: %v", proofStore.persisted)
	}
	if store.upsertRecord.ProofURL != stored {
		t.Errorf("record proof URL = %q, want %q", store.upsertRecord.ProofURL, stored)
	}
}

// TestHandleApproval_LegacyDiscordProofIsSavedEvenIfApprovalFails covers
// submissions made before proofs were copied at submit time.
func TestHandleApproval_LegacyDiscordProofIsSavedEvenIfApprovalFails(t *testing.T) {
	store := &approvalMockStore{
		pending:    pendingSubmission("https://cdn.discordapp.com/attachments/1/2/proof.png"),
		approveErr: fmt.Errorf("pb submission 42: %w", database.ErrPBRecordNotImproved),
	}
	proofStore := &mockProofStore{}
	service := &PBService{store: store, proofStore: proofStore}

	_, _ = service.HandleApproval(context.Background(), "g1", "msg-1", "mod-1")

	if len(proofStore.persisted) != 1 || proofStore.persisted[0] != 42 {
		t.Fatalf("legacy proof not copied: persisted=%v", proofStore.persisted)
	}
	if got := store.proofURLs[42]; !proofStore.Owns(got) {
		t.Errorf("submission proof URL not switched to the stored copy: %q", got)
	}
	if len(proofStore.deleted) != 0 {
		t.Errorf("stored copy deleted after a failed approval: %v", proofStore.deleted)
	}
}

func TestHandleRejection_DeletesStoredProof(t *testing.T) {
	store := &approvalMockStore{pending: pendingSubmission(mockProofBaseURL + "42.png")}
	proofStore := &mockProofStore{}
	service := &PBService{store: store, proofStore: proofStore}

	if _, err := service.HandleRejection(context.Background(), "g1", "msg-1", "mod-1"); err != nil {
		t.Fatalf("HandleRejection: %v", err)
	}
	if !store.rejected {
		t.Error("submission not rejected")
	}
	if len(proofStore.deleted) != 1 || proofStore.deleted[0] != 42 {
		t.Errorf("deleted proofs = %v, want [42]", proofStore.deleted)
	}
}

// submitAbandonStore records whether a half-created submission was closed.
type submitAbandonStore struct {
	submitPBMockStore
	rejectedBy string
}

func (m *submitAbandonStore) CreatePBSubmission(_ context.Context, sub *database.PBSubmission) error {
	m.created = true
	sub.ID = 99
	return nil
}

func (m *submitAbandonStore) RejectPBSubmission(_ context.Context, _ int64, reviewer string, _ time.Time) error {
	m.rejectedBy = reviewer
	return nil
}

func TestSubmitPB_AbandonsSubmissionWhenProofUploadFails(t *testing.T) {
	store := &submitAbandonStore{submitPBMockStore: submitPBMockStore{
		category: &database.PBCategory{Slug: "inferno", IsActive: true},
		guild:    &database.Guild{GuildID: "g1", PbProofsChannelID: "proofs"},
	}}
	proofStore := &mockProofStore{persistErr: proofstorage.ErrUnavailableProof}
	service := &PBService{store: store, proofStore: proofStore}

	timeText := "00:59.00"
	_, _, err := service.SubmitPB(context.Background(), &PBSubmissionInput{
		GuildID:       "g1",
		CategorySlug:  "inferno",
		DiscordUserID: "user-1",
		ProofURL:      "https://cdn.discordapp.com/attachments/1/2/proof.png",
		TimeText:      &timeText,
	})
	if !IsUnavailableSubmissionProof(err) {
		t.Fatalf("err = %v, want an unavailable-proof error", err)
	}
	if store.rejectedBy != systemReviewerID {
		t.Errorf("half-created submission not closed (rejectedBy=%q), it would stay pending forever", store.rejectedBy)
	}
}

func TestSubmitPB_RequiresProofStorage(t *testing.T) {
	store := &submitPBMockStore{
		category: &database.PBCategory{Slug: "inferno", IsActive: true},
		guild:    &database.Guild{GuildID: "g1", PbProofsChannelID: "proofs"},
	}
	service := &PBService{store: store}

	timeText := "00:59.00"
	_, _, err := service.SubmitPB(context.Background(), &PBSubmissionInput{
		GuildID:      "g1",
		CategorySlug: "inferno",
		ProofURL:     "https://cdn.discordapp.com/proof.png",
		TimeText:     &timeText,
	})
	if err == nil {
		t.Fatal("SubmitPB without proof storage succeeded, want an error")
	}
	if store.created {
		t.Error("submission created although its proof could never be stored")
	}
}
