package database

import "testing"

// newTestStore opens an in-memory store with one guild per ID.
func newTestStore(t *testing.T, guildIDs ...string) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	for _, id := range guildIDs {
		if err := store.SaveGuild(t.Context(), &Guild{GuildID: id}); err != nil {
			t.Fatalf("SaveGuild(%q): %v", id, err)
		}
	}
	return store
}

// mustSaveAccount saves an active account for a Discord user.
func mustSaveAccount(t *testing.T, store *SQLiteStore, rsn, discordUserID string) *Account {
	t.Helper()
	acc := &Account{RSN: rsn, DiscordUserID: discordUserID, IsActive: true}
	if err := store.SaveAccount(t.Context(), acc); err != nil {
		t.Fatalf("SaveAccount(%q): %v", rsn, err)
	}
	return acc
}

// mustSaveParticipant adds a Discord user to a guild.
func mustSaveParticipant(t *testing.T, store *SQLiteStore, discordUserID, guildID string) {
	t.Helper()
	if err := store.SaveParticipant(t.Context(), &Participant{DiscordUserID: discordUserID, GuildID: guildID}); err != nil {
		t.Fatalf("SaveParticipant(%q, %q): %v", discordUserID, guildID, err)
	}
}

// mustCreateEvent inserts an event.
func mustCreateEvent(t *testing.T, store *SQLiteStore, e *Event) *Event {
	t.Helper()
	if err := store.CreateEvent(t.Context(), e); err != nil {
		t.Fatalf("CreateEvent(%+v): %v", e, err)
	}
	return e
}

// accountIDs returns the IDs of accounts, in order.
func accountIDs(accounts []*Account) []int64 {
	var ids []int64
	for _, a := range accounts {
		ids = append(ids, a.ID)
	}
	return ids
}

// eventIDs returns the IDs of events, in order.
func eventIDs(events []*Event) []int64 {
	var ids []int64
	for _, e := range events {
		ids = append(ids, e.ID)
	}
	return ids
}
