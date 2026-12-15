package database

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestAccountLifecycle(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)

	acc := mustSaveAccount(t, store, "Zezima", "u1")
	if acc.ID == 0 {
		t.Fatal("SaveAccount() left ID = 0, want the new row ID")
	}

	got, err := store.Account(ctx, acc.ID)
	if err != nil {
		t.Fatalf("Account(%d): %v", acc.ID, err)
	}
	if diff := cmp.Diff(acc, got); diff != "" {
		t.Errorf("Account() mismatch (-want +got):\n%s", diff)
	}

	acc.ErrorCount = 3
	acc.IsActive = false
	if err := store.SaveAccount(ctx, acc); err != nil {
		t.Fatalf("SaveAccount(update): %v", err)
	}
	got, err = store.Account(ctx, acc.ID)
	if err != nil {
		t.Fatalf("Account(%d) after update: %v", acc.ID, err)
	}
	if diff := cmp.Diff(acc, got); diff != "" {
		t.Errorf("Account() after update mismatch (-want +got):\n%s", diff)
	}

	if err := store.UpdateAccountRSN(ctx, acc.ID, "Zezima Two"); err != nil {
		t.Fatalf("UpdateAccountRSN: %v", err)
	}
	got, err = store.AccountByRSN(ctx, "zezima two", "u1")
	if err != nil {
		t.Fatalf("AccountByRSN(lowercase): %v", err)
	}
	if got.ID != acc.ID || got.RSN != "Zezima Two" {
		t.Errorf("AccountByRSN() = {ID: %d, RSN: %q}, want {ID: %d, RSN: %q}", got.ID, got.RSN, acc.ID, "Zezima Two")
	}

	if err := store.DeleteAccount(ctx, acc.ID); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if _, err := store.Account(ctx, acc.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Account() after delete error = %v, want ErrNotFound", err)
	}
}

func TestAccountByRSNIsScopedToUser(t *testing.T) {
	store := newTestStore(t)
	mustSaveAccount(t, store, "Zezima", "u1")

	if got, err := store.AccountByRSN(t.Context(), "Zezima", "u2"); err == nil {
		t.Errorf("AccountByRSN(other user) = %+v, want an error", got)
	}
}

func TestAccountsByDiscordIDAndActiveCount(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	a1 := mustSaveAccount(t, store, "Main", "u1")
	a2 := mustSaveAccount(t, store, "Alt", "u1")
	mustSaveAccount(t, store, "Other", "u2")
	a2.IsActive = false
	if err := store.SaveAccount(ctx, a2); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}

	accounts, err := store.AccountsByDiscordID(ctx, "u1")
	if err != nil {
		t.Fatalf("AccountsByDiscordID: %v", err)
	}
	if diff := cmp.Diff([]int64{a1.ID, a2.ID}, accountIDs(accounts)); diff != "" {
		t.Errorf("AccountsByDiscordID() IDs mismatch (-want +got):\n%s", diff)
	}

	count, err := store.CountActiveAccountsByDiscordID(ctx, "u1")
	if err != nil {
		t.Fatalf("CountActiveAccountsByDiscordID: %v", err)
	}
	if count != 1 {
		t.Errorf("CountActiveAccountsByDiscordID() = %d, want 1", count)
	}
}

func TestAccountsByGuild(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1", "g2")
	mustSaveParticipant(t, store, "u1", "g1")
	mustSaveParticipant(t, store, "u2", "g2")
	mustSaveParticipant(t, store, "u3", "g1")
	inG1 := mustSaveAccount(t, store, "InG1", "u1")
	mustSaveAccount(t, store, "InG2", "u2")
	inactive := mustSaveAccount(t, store, "Inactive", "u3")
	inactive.IsActive = false
	if err := store.SaveAccount(ctx, inactive); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	mustSaveAccount(t, store, "NotAParticipant", "u4")

	accounts, err := store.AccountsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("AccountsByGuild: %v", err)
	}
	if diff := cmp.Diff([]int64{inG1.ID}, accountIDs(accounts)); diff != "" {
		t.Errorf("AccountsByGuild(g1) IDs mismatch (-want +got):\n%s", diff)
	}
}
