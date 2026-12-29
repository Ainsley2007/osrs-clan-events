package database

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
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

func TestGuildRoundTripAndList(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g2")
	want := &Guild{
		GuildID: "g1", LogChannelID: "log", EventsCategoryID: "ec", EventsChannelID: "ech",
		BOTWCategoryID: "bc", BOTWChannelID: "bch", BOTWOverallChannelID: "bo",
		SOTWCategoryID: "sc", SOTWChannelID: "sch", SOTWOverallChannelID: "so",
		PBCategoryID: "pc", PBLeaderboardChannelID: "pl", PBProofsChannelID: "pp",
		IntervalDay: "monday", IntervalTime: "12:00",
	}
	if err := store.SaveGuild(ctx, want); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}

	got, err := store.Guild(ctx, "g1")
	if err != nil {
		t.Fatalf("Guild: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Guild() mismatch (-want +got):\n%s", diff)
	}

	// A setup that loaded the guild earlier must not undo the choice of an admin.
	if err := store.SetLogChannel(ctx, "g1", "new log"); err != nil {
		t.Fatalf("SetLogChannel: %v", err)
	}
	if err := store.CreateGuild(ctx, "g1"); err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	if err := store.SaveGuild(ctx, want); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	want.LogChannelID = "new log"
	if got, err := store.Guild(ctx, "g1"); err != nil || !cmp.Equal(want, got) {
		t.Errorf("Guild() = %+v, %v, want %+v", got, err, want)
	}

	if _, err := store.Guild(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Guild(missing) error = %v, want ErrNotFound", err)
	}

	ids, err := store.ListGuildIDs(ctx)
	if err != nil {
		t.Fatalf("ListGuildIDs: %v", err)
	}
	if diff := cmp.Diff([]string{"g1", "g2"}, ids, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
		t.Errorf("ListGuildIDs() mismatch (-want +got):\n%s", diff)
	}
}

// A database from before the Clan Events category keeps its guild, gets the new
// columns, and does not look for the messages of polls that are over.
func TestEventsChannelsMigrationOnExistingDatabase(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	for _, q := range []string{
		`DROP TABLE weekly_posts`, `DROP TABLE admin_problems`,
		`ALTER TABLE guilds DROP COLUMN events_category_id`, `ALTER TABLE guilds DROP COLUMN events_channel_id`,
		`ALTER TABLE metric_polls DROP COLUMN message_removed`,
		`INSERT INTO guilds (guild_id, log_channel_id, botw_category_id, botw_channel_id, botw_overall_channel_id, botw_msg_id, botw_overall_msg_id,
			sotw_category_id, sotw_channel_id, sotw_overall_channel_id, sotw_msg_id, sotw_overall_msg_id, pb_category_id)
			VALUES ('g1', 'log', 'bc', 'b', 'bo', 'bm', 'bom', 'sc', 's', 'so', 'sm', 'som', 'pc')`,
		`INSERT INTO metric_polls (guild_id, type, closes_at, channel_id, message_id, status, repeat_metric, mystery_metric) VALUES
			('g1', 'botw', '2026-12-20 00:00:00 +0000 UTC', 'b', 'old', 'closed', 'A', 'B'),
			('g1', 'botw', '2026-12-27 00:00:00 +0000 UTC', 'b', 'open', 'open', 'A', 'B')`,
	} {
		if _, err := store.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	store.Close()

	for range 2 {
		store, err = NewSQLiteStore(path)
		if err != nil {
			t.Fatalf("NewSQLiteStore on the old database: %v", err)
		}
		t.Cleanup(func() { store.Close() })
		got, err := store.Guild(ctx, "g1")
		if err != nil {
			t.Fatalf("Guild: %v", err)
		}
		want := &Guild{
			GuildID: "g1", LogChannelID: "log",
			BOTWCategoryID: "bc", BOTWChannelID: "b", BOTWOverallChannelID: "bo",
			SOTWCategoryID: "sc", SOTWChannelID: "s", SOTWOverallChannelID: "so",
			PBCategoryID: "pc", IntervalDay: "Sunday", IntervalTime: "22:00",
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Guild() mismatch (-want +got):\n%s", diff)
		}
		if polls, err := store.MetricPollsToRemove(ctx); err != nil || len(polls) != 0 {
			t.Errorf("MetricPollsToRemove() = %v, %v, want none", polls, err)
		}
		if polls, err := store.UnresolvedMetricPolls(ctx); err != nil || len(polls) != 1 || polls[0].MessageID != "open" {
			t.Errorf("UnresolvedMetricPolls() = %v, %v, want the open poll", polls, err)
		}
		store.Close()
	}
}

// The version before this one reads the message columns without expecting NULL.
func TestNewGuildCanBeReadByTheOldVersion(t *testing.T) {
	store := newTestStore(t, "saved")
	if err := store.CreateGuild(t.Context(), "created"); err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	for _, id := range []string{"saved", "created"} {
		var ids [4]string
		if err := store.db.QueryRow(`SELECT botw_msg_id, botw_overall_msg_id, sotw_msg_id, sotw_overall_msg_id FROM guilds WHERE guild_id = ?`, id).Scan(&ids[0], &ids[1], &ids[2], &ids[3]); err != nil {
			t.Errorf("guild %s: %v", id, err)
		}
	}
}
