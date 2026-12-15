package pb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/proofstorage"
)

func TestParsePBTimeStrict(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantCS     int64
		wantOutput string
		wantErr    bool
	}{
		{
			name:       "minutes_format",
			input:      "59:12.34",
			wantCS:     355234,
			wantOutput: "59:12.34",
		},
		{
			name:       "hours_format",
			input:      "1:05:07.08",
			wantCS:     390708,
			wantOutput: "1:05:07.08",
		},
		{
			name:    "invalid_no_hundredths",
			input:   "12:34",
			wantErr: true,
		},
		{
			name:    "invalid_range",
			input:   "61:99.99",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCS, gotOutput, err := ParseTimeStrict(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseTimeStrict(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if gotCS != tt.wantCS || gotOutput != tt.wantOutput {
				t.Errorf("ParseTimeStrict(%q) = %d, %q; want %d, %q", tt.input, gotCS, gotOutput, tt.wantCS, tt.wantOutput)
			}
		})
	}
}

type mockPBStore struct {
	activeCategories []*database.PBCategory
	topRecordsBySlug map[string][]*database.PBRecord
}

func (m *mockPBStore) Guild(context.Context, string) (*database.Guild, error) {
	return nil, fmt.Errorf("not implemented")
}
func (m *mockPBStore) ActivePBCategories(context.Context) ([]*database.PBCategory, error) {
	return m.activeCategories, nil
}
func (m *mockPBStore) PBCategoryBySlug(context.Context, string) (*database.PBCategory, error) {
	return nil, fmt.Errorf("not implemented")
}
func (m *mockPBStore) CreatePBSubmission(context.Context, *database.PBSubmission) error {
	return fmt.Errorf("not implemented")
}
func (m *mockPBStore) UpdatePBSubmissionProofMessageID(context.Context, int64, string, time.Time) error {
	return fmt.Errorf("not implemented")
}
func (m *mockPBStore) PendingPBSubmissionByProofMessageID(context.Context, string, string) (*database.PBSubmission, error) {
	return nil, fmt.Errorf("not implemented")
}
func (m *mockPBStore) ApprovePBSubmission(context.Context, int64, string, time.Time) error {
	return fmt.Errorf("not implemented")
}
func (m *mockPBStore) RejectPBSubmission(context.Context, int64, string, time.Time) error {
	return fmt.Errorf("not implemented")
}
func (m *mockPBStore) UpsertPBRecordIfBetter(context.Context, *database.PBRecord) (bool, error) {
	return false, fmt.Errorf("not implemented")
}
func (m *mockPBStore) ApprovePBSubmissionWithRecord(context.Context, int64, string, time.Time, *database.PBRecord) error {
	return fmt.Errorf("not implemented")
}
func (m *mockPBStore) UpdatePBSubmissionProofURL(context.Context, int64, string, time.Time) error {
	return fmt.Errorf("not implemented")
}
func (m *mockPBStore) PBRecordByUserAndCategory(context.Context, string, string, string) (*database.PBRecord, error) {
	return nil, database.ErrPBRecordNotFound
}
func (m *mockPBStore) PBRecordsByCategory(_ context.Context, _ string, categorySlug string) ([]*database.PBRecord, error) {
	if records, ok := m.topRecordsBySlug[categorySlug]; ok {
		return records, nil
	}
	return nil, nil
}
func (m *mockPBStore) PBGroupBundleMessage(context.Context, string, string) (*database.PBLeaderboardMessage, error) {
	return nil, fmt.Errorf("not implemented")
}
func (m *mockPBStore) UpsertPBGroupBundleMessage(context.Context, *database.PBLeaderboardMessage) error {
	return fmt.Errorf("not implemented")
}
func (m *mockPBStore) ListPBGroupBundleMessagesByGuild(context.Context, string) ([]*database.PBLeaderboardMessage, error) {
	return nil, nil
}
func (m *mockPBStore) DeletePBGroupBundleMessagesByGuild(context.Context, string) error {
	return nil
}

type mockModerationGateStore struct {
	mockPBStore
	guild      *database.Guild
	pending    *database.PBSubmission
	pendingErr error
}

func (m *mockModerationGateStore) Guild(context.Context, string) (*database.Guild, error) {
	return m.guild, nil
}

func (m *mockModerationGateStore) PendingPBSubmissionByProofMessageID(context.Context, string, string) (*database.PBSubmission, error) {
	if m.pendingErr != nil {
		return nil, m.pendingErr
	}
	if m.pending == nil {
		return nil, fmt.Errorf("pb submission not found")
	}
	return m.pending, nil
}

func TestPendingProofSubmissionForReaction_RequiresProofQueueAndPendingRow(t *testing.T) {
	pending := &database.PBSubmission{ID: 1, GuildID: "g1"}
	proofsChannel := "proofs-ch"

	t.Run("wrong_channel", func(t *testing.T) {
		service := &Service{store: &mockModerationGateStore{
			guild:   &database.Guild{GuildID: "g1", PBProofsChannelID: proofsChannel},
			pending: pending,
		}}
		if _, ok := service.PendingProofSubmissionForReaction(t.Context(), "g1", "other-ch", "msg-1"); ok {
			t.Error("PendingProofSubmissionForReaction(other channel) ok = true, want false")
		}
	})

	t.Run("no_pending_submission", func(t *testing.T) {
		service := &Service{store: &mockModerationGateStore{
			guild: &database.Guild{GuildID: "g1", PBProofsChannelID: proofsChannel},
		}}
		if _, ok := service.PendingProofSubmissionForReaction(t.Context(), "g1", proofsChannel, "msg-1"); ok {
			t.Error("PendingProofSubmissionForReaction(no pending submission) ok = true, want false")
		}
	})

	t.Run("proof_queue_pending_submission", func(t *testing.T) {
		service := &Service{store: &mockModerationGateStore{
			guild:   &database.Guild{GuildID: "g1", PBProofsChannelID: proofsChannel},
			pending: pending,
		}}
		got, ok := service.PendingProofSubmissionForReaction(t.Context(), "g1", proofsChannel, "msg-1")
		if !ok || got == nil || got.ID != 1 {
			t.Errorf("PendingProofSubmissionForReaction() = %v, %v; want submission 1, true", got, ok)
		}
	})
}

type submitPBMockStore struct {
	mockPBStore
	category *database.PBCategory
	guild    *database.Guild
	record   *database.PBRecord
	created  bool
}

func (m *submitPBMockStore) PBCategoryBySlug(context.Context, string) (*database.PBCategory, error) {
	return m.category, nil
}

func (m *submitPBMockStore) Guild(context.Context, string) (*database.Guild, error) {
	return m.guild, nil
}

func (m *submitPBMockStore) PBRecordByUserAndCategory(context.Context, string, string, string) (*database.PBRecord, error) {
	if m.record == nil {
		return nil, database.ErrPBRecordNotFound
	}
	return m.record, nil
}

func (m *submitPBMockStore) CreatePBSubmission(context.Context, *database.PBSubmission) error {
	m.created = true
	return nil
}

func TestSubmitPB_InvalidTimeReturnsCanonicalMessage(t *testing.T) {
	store := &submitPBMockStore{
		category: &database.PBCategory{Slug: "inferno", IsActive: true},
		guild:    &database.Guild{GuildID: "g1", PBProofsChannelID: "proofs"},
	}
	service := &Service{store: store}

	invalidTime := "12:34"
	_, _, err := service.SubmitPB(t.Context(), &SubmissionInput{
		GuildID:      "g1",
		CategorySlug: "inferno",
		ProofURL:     "https://example.com/proof.png",
		TimeText:     &invalidTime,
	})
	if err == nil || err.Error() != pbTimeFormatUserMessage {
		t.Errorf("SubmitPB(invalid time) error = %v, want %q", err, pbTimeFormatUserMessage)
	}
	if store.created {
		t.Error("SubmitPB(invalid time) stored a submission, want none")
	}
}

func TestSubmitPB_RequiresDeclaredTime(t *testing.T) {
	store := &submitPBMockStore{
		category: &database.PBCategory{Slug: "inferno", IsActive: true},
		guild:    &database.Guild{GuildID: "g1", PBProofsChannelID: "proofs"},
	}
	service := &Service{store: store}

	_, _, err := service.SubmitPB(t.Context(), &SubmissionInput{
		GuildID:      "g1",
		CategorySlug: "inferno",
		ProofURL:     "https://example.com/proof.png",
	})
	if err == nil || !strings.Contains(err.Error(), "time is required") {
		t.Errorf("SubmitPB(no time) error = %v, want a \"time is required\" error", err)
	}
	if store.created {
		t.Error("SubmitPB(no time) stored a submission, want none")
	}
}

func TestSubmitPB_RejectsNonImprovingSubmission(t *testing.T) {
	store := &submitPBMockStore{
		category: &database.PBCategory{Slug: "inferno", IsActive: true},
		guild:    &database.Guild{GuildID: "g1", PBProofsChannelID: "proofs"},
		record: &database.PBRecord{
			GuildID:          "g1",
			CategorySlug:     "inferno",
			TimeText:         "01:00.00",
			TimeCentiseconds: 6000,
		},
	}
	service := &Service{store: store}

	slower := "01:01.00"
	_, _, err := service.SubmitPB(t.Context(), &SubmissionInput{
		GuildID:       "g1",
		CategorySlug:  "inferno",
		DiscordUserID: "user-1",
		ProofURL:      "https://example.com/proof.png",
		TimeText:      &slower,
	})
	if !IsSubmissionNotImproving(err) {
		t.Errorf("SubmitPB(slower time) error = %v, want ErrSubmissionNotImproving", err)
	}
	if store.created {
		t.Error("SubmitPB(slower time) stored a submission, want none")
	}
}

type mockProofStore struct {
	persistURL string
	persistErr error
	persisted  []int64
	deleted    []int64
}

const mockProofBaseURL = "https://proof.example/"

func (m *mockProofStore) Owns(proofURL string) bool {
	return strings.HasPrefix(proofURL, mockProofBaseURL)
}

func (m *mockProofStore) PersistFromURL(_ context.Context, submissionID int64, _ string) (string, error) {
	m.persisted = append(m.persisted, submissionID)
	if m.persistErr != nil {
		return "", m.persistErr
	}
	if m.persistURL != "" {
		return m.persistURL, nil
	}
	return fmt.Sprintf("https://proof.example/%d.png", submissionID), nil
}

func (m *mockProofStore) DeleteBySubmissionID(_ context.Context, submissionID int64) error {
	m.deleted = append(m.deleted, submissionID)
	return nil
}

type approvalMockStore struct {
	mockPBStore
	pending      *database.PBSubmission
	existing     *database.PBRecord
	approveErr   error // returned by ApprovePBSubmissionWithRecord
	approved     bool
	upsertRecord *database.PBRecord
	upsertCalled bool
	proofURLs    map[int64]string // UpdatePBSubmissionProofURL calls
	rejected     bool
}

func (m *approvalMockStore) ApprovePBSubmissionWithRecord(_ context.Context, _ int64, _ string, _ time.Time, record *database.PBRecord) error {
	m.upsertCalled = true
	m.upsertRecord = record
	if m.approveErr != nil {
		return m.approveErr
	}
	m.approved = true
	return nil
}

func (m *approvalMockStore) UpdatePBSubmissionProofURL(_ context.Context, id int64, proofURL string, _ time.Time) error {
	if m.proofURLs == nil {
		m.proofURLs = map[int64]string{}
	}
	m.proofURLs[id] = proofURL
	return nil
}

func (m *approvalMockStore) RejectPBSubmission(context.Context, int64, string, time.Time) error {
	m.rejected = true
	return nil
}

func (m *approvalMockStore) PendingPBSubmissionByProofMessageID(context.Context, string, string) (*database.PBSubmission, error) {
	if m.pending == nil {
		return nil, fmt.Errorf("pb submission not found")
	}
	return m.pending, nil
}

func (m *approvalMockStore) PBRecordByUserAndCategory(context.Context, string, string, string) (*database.PBRecord, error) {
	if m.existing == nil {
		return nil, database.ErrPBRecordNotFound
	}
	return m.existing, nil
}

func (m *approvalMockStore) ApprovePBSubmission(context.Context, int64, string, time.Time) error {
	m.approved = true
	return nil
}

func (m *approvalMockStore) UpsertPBRecordIfBetter(_ context.Context, record *database.PBRecord) (bool, error) {
	m.upsertCalled = true
	m.upsertRecord = record
	return true, nil
}

func (m *approvalMockStore) PBCategoryBySlug(context.Context, string) (*database.PBCategory, error) {
	return &database.PBCategory{Slug: "inferno", DisplayName: "Inferno"}, nil
}

func TestHandleApproval_PersistsProofAndSupersedesPrevious(t *testing.T) {
	timeText := "00:59.00"
	timeCS := int64(5900)
	store := &approvalMockStore{
		pending: &database.PBSubmission{
			ID:               42,
			GuildID:          "g1",
			CategorySlug:     "inferno",
			DiscordUserID:    "user-1",
			DisplayName:      "Alice",
			ProofURL:         "https://cdn.discordapp.com/proof.png",
			TimeText:         &timeText,
			TimeCentiseconds: &timeCS,
		},
		existing: &database.PBRecord{
			ProofSubmissionID: 7,
			TimeCentiseconds:  6000,
		},
	}
	proofStore := &mockProofStore{persistURL: "https://proof.example/42.png"}
	service := &Service{store: store, proofStore: proofStore}

	result, err := service.HandleApproval(t.Context(), "g1", "msg-1", "mod-1")
	if err != nil {
		t.Fatalf("HandleApproval() error = %v", err)
	}
	if !store.approved || !store.upsertCalled {
		t.Fatalf("HandleApproval() approved = %v, upserted record = %v; want both true", store.approved, store.upsertCalled)
	}
	if store.upsertRecord.ProofURL != "https://proof.example/42.png" {
		t.Errorf("HandleApproval() record ProofURL = %q, want the durable URL %q", store.upsertRecord.ProofURL, "https://proof.example/42.png")
	}
	if result.Submission.ProofURL != "https://proof.example/42.png" {
		t.Errorf("HandleApproval().Submission.ProofURL = %q, want the durable URL %q", result.Submission.ProofURL, "https://proof.example/42.png")
	}
	if len(proofStore.deleted) != 1 || proofStore.deleted[0] != 7 {
		t.Errorf("HandleApproval() deleted proofs %v, want [7] (the superseded record)", proofStore.deleted)
	}
}

func TestHandleApproval_BlocksUnavailableProof(t *testing.T) {
	timeText := "00:59.00"
	timeCS := int64(5900)
	store := &approvalMockStore{
		pending: &database.PBSubmission{
			ID:               42,
			GuildID:          "g1",
			CategorySlug:     "inferno",
			DiscordUserID:    "user-1",
			ProofURL:         "https://cdn.discordapp.com/proof.png",
			TimeText:         &timeText,
			TimeCentiseconds: &timeCS,
		},
	}
	proofStore := &mockProofStore{persistErr: proofstorage.ErrUnavailableProof}
	service := &Service{store: store, proofStore: proofStore}

	_, err := service.HandleApproval(t.Context(), "g1", "msg-1", "mod-1")
	if !IsUnavailableSubmissionProof(err) {
		t.Errorf("HandleApproval() error = %v, want an unavailable-proof error", err)
	}
	if store.approved {
		t.Error("HandleApproval() approved the submission, want it blocked")
	}
}

func TestHandleApproval_BlocksNonImprovingSubmission(t *testing.T) {
	timeText := "01:01.00"
	timeCS := int64(6100)
	store := &approvalMockStore{
		pending: &database.PBSubmission{
			ID:               42,
			GuildID:          "g1",
			CategorySlug:     "inferno",
			DiscordUserID:    "user-1",
			ProofURL:         "https://cdn.discordapp.com/proof.png",
			TimeText:         &timeText,
			TimeCentiseconds: &timeCS,
		},
		existing: &database.PBRecord{
			TimeCentiseconds: 6000,
		},
	}
	service := &Service{store: store, proofStore: &mockProofStore{}}

	_, err := service.HandleApproval(t.Context(), "g1", "msg-1", "mod-1")
	if !IsSubmissionNotImproving(err) {
		t.Errorf("HandleApproval() error = %v, want ErrSubmissionNotImproving", err)
	}
	if store.approved {
		t.Error("HandleApproval() approved the submission, want it blocked")
	}
}

func TestHandleApproval_RequiresProofStorage(t *testing.T) {
	timeText := "00:59.00"
	timeCS := int64(5900)
	store := &approvalMockStore{
		pending: &database.PBSubmission{
			ID:               42,
			GuildID:          "g1",
			CategorySlug:     "inferno",
			DiscordUserID:    "user-1",
			ProofURL:         "https://cdn.discordapp.com/proof.png",
			TimeText:         &timeText,
			TimeCentiseconds: &timeCS,
		},
	}
	service := &Service{store: store}

	_, err := service.HandleApproval(t.Context(), "g1", "msg-1", "mod-1")
	if err == nil || !strings.Contains(err.Error(), "proof storage is not configured") {
		t.Errorf("HandleApproval() error = %v, want \"proof storage is not configured\"", err)
	}
}

func TestIsSubmissionNotImproving(t *testing.T) {
	if !IsSubmissionNotImproving(fmt.Errorf("wrapped: %w", ErrSubmissionNotImproving)) {
		t.Error("IsSubmissionNotImproving(wrapped ErrSubmissionNotImproving) = false, want true")
	}
	if IsSubmissionNotImproving(errors.New("other")) {
		t.Error("IsSubmissionNotImproving(other error) = true, want false")
	}
}
