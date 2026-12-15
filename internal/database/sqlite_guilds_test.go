package database

import (
	"testing"
	"time"
)

func TestDeleteGuildRemovesEvents(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	guildID := "1342212870460411984"
	if err := store.SaveGuild(ctx, &Guild{GuildID: guildID}); err != nil {
		t.Fatalf("save guild: %v", err)
	}

	start := time.Now().UTC()
	event := &Event{
		GuildID: guildID, Type: "botw", WeekNumber: 1, MetricJSONID: "Vorkath",
		StartTime: start, EndTime: start.Add(7 * 24 * time.Hour), IsActive: true,
	}
	if err := store.CreateEvent(ctx, event); err != nil {
		t.Fatalf("create event: %v", err)
	}

	if err := store.DeleteGuild(ctx, guildID); err != nil {
		t.Fatalf("DeleteGuild() error = %v", err)
	}

	events, err := store.AllActiveEvents(ctx)
	if err != nil {
		t.Fatalf("get active events: %v", err)
	}
	for _, e := range events {
		if e.GuildID == guildID {
			t.Errorf("AllActiveEvents() after DeleteGuild(%q) returned event %d of that guild, want none", guildID, e.ID)
		}
	}
}

func TestPurgeOrphanedEvents(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	sqliteStore := store

	guildID := "orphan-guild"
	if err := store.SaveGuild(ctx, &Guild{GuildID: guildID}); err != nil {
		t.Fatalf("save guild: %v", err)
	}
	start := time.Now().UTC()
	event := &Event{
		GuildID: guildID, Type: "sotw", WeekNumber: 1, MetricJSONID: "Attack",
		StartTime: start, EndTime: start.Add(7 * 24 * time.Hour), IsActive: true,
	}
	if err := store.CreateEvent(ctx, event); err != nil {
		t.Fatalf("create event: %v", err)
	}

	// Simulate partial cleanup from before FK was enforced on every connection.
	if _, err := sqliteStore.db.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatalf("disable foreign keys: %v", err)
	}
	if _, err := sqliteStore.db.ExecContext(ctx, `DELETE FROM guilds WHERE guild_id = ?`, guildID); err != nil {
		t.Fatalf("delete guild row only: %v", err)
	}
	if _, err := sqliteStore.db.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("re-enable foreign keys: %v", err)
	}

	n, err := store.PurgeOrphanedEvents(ctx)
	if err != nil {
		t.Fatalf("PurgeOrphanedEvents() error = %v", err)
	}
	if n != 1 {
		t.Errorf("PurgeOrphanedEvents() = %d, want 1", n)
	}

	events, err := store.AllActiveEvents(ctx)
	if err != nil {
		t.Fatalf("get active events: %v", err)
	}
	if len(events) != 0 {
		t.Errorf("AllActiveEvents() after purge returned %d events, want 0", len(events))
	}
}
