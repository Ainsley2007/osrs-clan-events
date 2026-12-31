package competition

import (
	"testing"

	"osrs-events/internal/database"
)

// TestAddAccountsPreservesExistingParticipantPoints is a regression test: AddAccounts
// used to treat any Participant error as "not found" and upsert a zero-point
// row, wiping a member's season points on a transient database error.
func TestAddAccountsPreservesExistingParticipantPoints(t *testing.T) {
	ctx := t.Context()
	store, err := database.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	const guildID, userID = "guild1", "user1"
	if err := store.SaveGuild(ctx, &database.Guild{GuildID: guildID}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	if err := store.EnsureParticipant(ctx, userID, guildID); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	if err := store.SaveParticipant(ctx, &database.Participant{
		DiscordUserID: userID, GuildID: guildID, TotalPointsBOTW: 40, TotalPointsSOTW: 12,
	}); err != nil {
		t.Fatalf("SaveParticipant: %v", err)
	}
	if err := store.SaveAccount(ctx, &database.Account{RSN: "Existing", DiscordUserID: userID, IsActive: true}); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}

	svc := newAccounts(store, &fakeHiscores{})

	for _, rsn := range []string{"Existing", "Brand New"} {
		if _, _, err := svc.AddAccounts(ctx, guildID, userID, []string{rsn}); err != nil {
			t.Fatalf("AddAccounts(%q): %v", rsn, err)
		}
		p, err := store.Participant(ctx, userID, guildID)
		if err != nil {
			t.Fatalf("Participant: %v", err)
		}
		if p.TotalPointsBOTW != 40 || p.TotalPointsSOTW != 12 {
			t.Errorf("after AddAccounts(%q) points = (%d, %d), want (40, 12)", rsn, p.TotalPointsBOTW, p.TotalPointsSOTW)
		}
	}
}
