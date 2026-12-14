package services

import (
	"context"
	"errors"
	"log"
	"testing"

	"osrs-events/internal/database"
)

// TestAddAccountPreservesExistingParticipantPoints is a regression test: AddAccount
// used to treat any GetParticipant error as "not found" and upsert a zero-point
// row, wiping a member's season points on a transient database error.
func TestAddAccountPreservesExistingParticipantPoints(t *testing.T) {
	ctx := context.Background()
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
	if err := store.UpdateParticipantPoints(ctx, []*database.ParticipantPointUpdate{
		{DiscordUserID: userID, GuildID: guildID, BotwPoints: 40, SotwPoints: 12},
	}); err != nil {
		t.Fatalf("UpdateParticipantPoints: %v", err)
	}
	if err := store.SaveAccount(ctx, &database.Account{RSN: "Existing", DiscordUserID: userID, IsActive: true}); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}

	svc := NewAccountService(store, nil, nil, log.Default())

	for _, rsn := range []string{"Existing", "Brand New"} {
		if _, err := svc.AddAccount(ctx, userID, guildID, rsn); err != nil {
			t.Fatalf("AddAccount(%q): %v", rsn, err)
		}
		p, err := store.GetParticipant(ctx, userID, guildID)
		if err != nil {
			t.Fatalf("GetParticipant: %v", err)
		}
		if p.TotalPointsBotw != 40 || p.TotalPointsSotw != 12 {
			t.Errorf("after AddAccount(%q) points = (%d, %d), want (40, 12)", rsn, p.TotalPointsBotw, p.TotalPointsSotw)
		}
	}
}

// failingAccountStore returns errBoom from GetAccountByRSN and records writes.
type failingAccountStore struct {
	AccountStore // nil; panics if an unexpected method is called
	ensured      bool
	saved        bool
}

var errBoom = errors.New("database is locked")

func (f *failingAccountStore) GetAccountByRSN(context.Context, string, string) (*database.Account, error) {
	return nil, errBoom
}

func (f *failingAccountStore) EnsureParticipant(context.Context, string, string) error {
	f.ensured = true
	return nil
}

func (f *failingAccountStore) SaveAccount(context.Context, *database.Account) error {
	f.saved = true
	return nil
}

// TestAddAccountLookupErrorWritesNothing checks that a database error while
// looking up the RSN aborts, rather than being mistaken for "not found" and
// creating a duplicate account.
func TestAddAccountLookupErrorWritesNothing(t *testing.T) {
	store := &failingAccountStore{}
	svc := NewAccountService(store, nil, nil, log.Default())

	_, err := svc.AddAccount(context.Background(), "user1", "guild1", "Someone")
	if !errors.Is(err, errBoom) {
		t.Fatalf("AddAccount err = %v, want %v", err, errBoom)
	}
	if store.ensured || store.saved {
		t.Errorf("AddAccount wrote after a lookup error (ensured=%v, saved=%v)", store.ensured, store.saved)
	}
}
