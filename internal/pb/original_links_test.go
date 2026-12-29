package pb

import (
	"testing"

	"osrs-events/internal/database"
	"osrs-events/internal/proofstorage"
)

// In dev mode a proof keeps its Discord link, from submission to leaderboard.
func TestOriginalLinksKeepTheDiscordLink(t *testing.T) {
	const link = "https://cdn.discordapp.com/attachments/1/2/proof.png"
	submitted := newSubmitQueueStore()
	submission, _, err := NewService(submitted, proofstorage.OriginalLinks{}, &fakeProofQueue{messageID: "m1"}, nil).SubmitPB(t.Context(), submitInput())
	if err != nil {
		t.Fatalf("SubmitPB: %v", err)
	}
	if submission.ProofURL != link || submitted.proofURL != link {
		t.Errorf("proof link = %q, saved %q, want %q", submission.ProofURL, submitted.proofURL, link)
	}

	store := &approvalMockStore{pending: submission, existing: &database.PBRecord{ProofSubmissionID: 1, TimeCentiseconds: *submission.TimeCentiseconds + 1}}
	if _, err := NewService(store, proofstorage.OriginalLinks{}, nil, nil).HandleApproval(t.Context(), "g1", "m1", "mod"); err != nil {
		t.Fatalf("HandleApproval: %v", err)
	}
	if store.upsertRecord == nil || store.upsertRecord.ProofURL != link {
		t.Errorf("record = %+v, want proof %q", store.upsertRecord, link)
	}
}
