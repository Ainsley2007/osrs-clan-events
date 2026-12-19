package database

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// createPreRemovalDB writes a database with the guilds, donations and
// donation_spending schema the bot used before the donations feature was
// removed.
func createPreRemovalDB(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer db.Close()

	for _, q := range []string{
		`CREATE TABLE guilds (
			guild_id TEXT PRIMARY KEY,
			log_channel_id TEXT,
			botw_category_id TEXT,
			botw_channel_id TEXT,
			botw_overall_channel_id TEXT,
			botw_msg_id TEXT,
			botw_overall_msg_id TEXT,
			sotw_category_id TEXT,
			sotw_channel_id TEXT,
			sotw_overall_channel_id TEXT,
			sotw_msg_id TEXT,
			sotw_overall_msg_id TEXT,
			pb_category_id TEXT,
			pb_leaderboard_channel_id TEXT,
			pb_proofs_channel_id TEXT,
			donation_channel_id TEXT,
			donation_msg_id TEXT,
			interval_day TEXT DEFAULT 'Sunday',
			interval_time TEXT DEFAULT '22:00'
		)`,
		`CREATE TABLE donations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			guild_id TEXT NOT NULL,
			discord_user_id TEXT NOT NULL,
			amount INTEGER NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			created_by TEXT NOT NULL,
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		)`,
		`CREATE TABLE donation_spending (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			guild_id TEXT NOT NULL,
			amount INTEGER NOT NULL,
			description TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			created_by TEXT NOT NULL,
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		)`,
		`INSERT INTO guilds (guild_id, log_channel_id, donation_channel_id, donation_msg_id) VALUES
			('g1', 'log1', 'dc1', 'dm1'),
			('g2', 'log2', NULL, NULL),
			('g3', 'log3', '', ''),
			('g4', 'log4', 'dc4', NULL)`,
		`INSERT INTO donations (guild_id, discord_user_id, amount, created_by) VALUES ('g1', 'u1', 5000000, 'admin')`,
		`INSERT INTO donation_spending (guild_id, amount, description, created_by) VALUES ('g1', 1000000, 'prizes', 'admin')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("legacy setup %q: %v", q, err)
		}
	}
	return dbPath
}

func tableExists(t *testing.T, s *SQLiteStore, name string) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil {
		t.Fatalf("look up table %s: %v", name, err)
	}
	return n > 0
}

func assertNoLegacyDonationSchema(t *testing.T, s *SQLiteStore) {
	t.Helper()
	for _, table := range []string{"donations", "donation_spending"} {
		if tableExists(t, s, table) {
			t.Errorf("table %s still exists", table)
		}
	}
	for _, column := range []string{"donation_channel_id", "donation_msg_id"} {
		has, err := s.hasTableColumn("guilds", column)
		if err != nil {
			t.Fatalf("hasTableColumn(%s): %v", column, err)
		}
		if has {
			t.Errorf("column guilds.%s still exists", column)
		}
	}
}

func TestLegacyDonationData_ExistingDatabase(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(createPreRemovalDB(t))
	if err != nil {
		t.Fatalf("NewSQLiteStore on pre-removal schema: %v", err)
	}
	defer store.Close()

	// Opening the store must not drop anything: the channel IDs are still
	// needed by the Discord cleanup.
	if !tableExists(t, store, "donations") {
		t.Fatal("NewSQLiteStore dropped the donations table before the channel cleanup")
	}

	// The guild code works while the old columns still exist.
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g5", LogChannelID: "log5", IntervalDay: "Sunday", IntervalTime: "22:00"}); err != nil {
		t.Fatalf("SaveGuild with legacy columns present: %v", err)
	}
	if g, err := store.Guild(ctx, "g5"); err != nil || g.LogChannelID != "log5" {
		t.Fatalf("Guild(g5) = %+v, %v; want log channel log5", g, err)
	}

	got, err := store.LegacyDonationChannels(ctx)
	if err != nil {
		t.Fatalf("LegacyDonationChannels: %v", err)
	}
	want := []LegacyDonationChannel{{GuildID: "g1", ChannelID: "dc1"}, {GuildID: "g4", ChannelID: "dc4"}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("LegacyDonationChannels() mismatch (-want +got):\n%s", diff)
	}

	if err := store.DropLegacyDonationData(ctx); err != nil {
		t.Fatalf("DropLegacyDonationData: %v", err)
	}
	assertNoLegacyDonationSchema(t, store)

	// Other guild data survives.
	if g, err := store.Guild(ctx, "g5"); err != nil || g.LogChannelID != "log5" {
		t.Errorf("Guild(g5) after drop = %+v, %v; want log channel log5", g, err)
	}

	// A restart finds nothing to clean up, and dropping again is a no-op.
	got, err = store.LegacyDonationChannels(ctx)
	if err != nil || len(got) != 0 {
		t.Errorf("LegacyDonationChannels() after drop = %v, %v; want none", got, err)
	}
	if err := store.DropLegacyDonationData(ctx); err != nil {
		t.Errorf("second DropLegacyDonationData: %v", err)
	}
}

func TestLegacyDonationData_DeleteGuildBeforeDrop(t *testing.T) {
	store, err := NewSQLiteStore(createPreRemovalDB(t))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Guilds the bot has left are purged at startup, possibly before the
	// donation tables are dropped; their donation rows cascade away.
	if err := store.DeleteGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("DeleteGuild with legacy donation rows: %v", err)
	}
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM donations`).Scan(&n); err != nil {
		t.Fatalf("count donations: %v", err)
	}
	if n != 0 {
		t.Errorf("donations rows after DeleteGuild = %d, want 0", n)
	}
}

func TestLegacyDonationData_FreshDatabase(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	assertNoLegacyDonationSchema(t, store)
	got, err := store.LegacyDonationChannels(ctx)
	if err != nil || len(got) != 0 {
		t.Errorf("LegacyDonationChannels() on fresh database = %v, %v; want none", got, err)
	}
	if err := store.DropLegacyDonationData(ctx); err != nil {
		t.Errorf("DropLegacyDonationData on fresh database: %v", err)
	}
	assertNoLegacyDonationSchema(t, store)
}
