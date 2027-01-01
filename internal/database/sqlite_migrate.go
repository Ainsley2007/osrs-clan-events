package database

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"
)

func (s *SQLiteStore) dropLegacyPBLeaderboardMessagesTable() error {
	if _, err := s.db.Exec(`DROP TABLE IF EXISTS pb_leaderboard_messages`); err != nil {
		return fmt.Errorf("drop legacy pb_leaderboard_messages table: %w", err)
	}
	return nil
}

func (s *SQLiteStore) runColumnMigrations() error {
	migrations := []string{
		`ALTER TABLE guilds ADD COLUMN pb_category_id TEXT;`,
		`ALTER TABLE guilds ADD COLUMN pb_leaderboard_channel_id TEXT;`,
		`ALTER TABLE guilds ADD COLUMN pb_proofs_channel_id TEXT;`,
	}
	for _, q := range migrations {
		if _, err := s.db.Exec(q); err != nil && !isDuplicateColumnErr(err) {
			log.Printf("Warning: migration query failed (may be expected): %v", err)
		}
	}
	return nil
}

func isDuplicateColumnErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate column")
}

func (s *SQLiteStore) hasTableColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, fmt.Errorf("pragma table_info(%s): %w", table, err)
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var defaultValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultValue, &pk); err != nil {
			return false, fmt.Errorf("scan table_info(%s): %w", table, err)
		}
		if name == column {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return false, nil
}

func (s *SQLiteStore) migratePBCategoryGroupingColumns() error {
	migrations := []struct {
		column string
		ddl    string
	}{
		{column: "group_name", ddl: `ALTER TABLE pb_categories ADD COLUMN group_name TEXT DEFAULT 'Minigames'`},
		{column: "group_order", ddl: `ALTER TABLE pb_categories ADD COLUMN group_order INTEGER DEFAULT 0`},
		{column: "display_order", ddl: `ALTER TABLE pb_categories ADD COLUMN display_order INTEGER DEFAULT 0`},
	}

	for _, migration := range migrations {
		has, err := s.hasTableColumn("pb_categories", migration.column)
		if err != nil {
			return err
		}
		if has {
			continue
		}

		if _, err := s.db.Exec(migration.ddl); err != nil && !isDuplicateColumnErr(err) {
			return fmt.Errorf("add pb_categories.%s: %w", migration.column, err)
		}

		has, err = s.hasTableColumn("pb_categories", migration.column)
		if err != nil {
			return err
		}
		if !has {
			return fmt.Errorf("pb_categories.%s still missing after migration", migration.column)
		}
	}

	return nil
}

func (s *SQLiteStore) migratePBSubmissionLeaderboardDisplayName() error {
	has, err := s.hasTableColumn("pb_submissions", "leaderboard_display_name")
	if err != nil {
		return err
	}
	if has {
		return nil
	}

	if _, err := s.db.Exec(`ALTER TABLE pb_submissions ADD COLUMN leaderboard_display_name TEXT NOT NULL DEFAULT ''`); err != nil && !isDuplicateColumnErr(err) {
		return fmt.Errorf("add pb_submissions.leaderboard_display_name: %w", err)
	}

	_, err = s.db.Exec(`UPDATE pb_submissions SET leaderboard_display_name = display_name WHERE leaderboard_display_name = ''`)
	return err
}

func (s *SQLiteStore) migrateEventPickedBy() error {
	has, err := s.hasTableColumn("events", "picked_by")
	if err != nil || has {
		return err
	}
	_, err = s.db.Exec(`ALTER TABLE events ADD COLUMN picked_by TEXT NOT NULL DEFAULT ''`)
	return err
}

func (s *SQLiteStore) migrateGuildChannels() error {
	for _, column := range []struct{ name, definition string }{
		{"events_category_id", "TEXT NOT NULL DEFAULT ''"},
		{"events_channel_id", "TEXT NOT NULL DEFAULT ''"},
		{"vote_channel_id", "TEXT NOT NULL DEFAULT ''"},
		{"vote_open", "BOOLEAN NOT NULL DEFAULT 0"},
	} {
		has, err := s.hasTableColumn("guilds", column.name)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := s.db.Exec(`ALTER TABLE guilds ADD COLUMN ` + column.name + ` ` + column.definition); err != nil {
			return err
		}
	}
	return nil
}

// migrateWinnersPost adds settled_quarters.winners_post. The quarters that were
// settled before it get no post.
func (s *SQLiteStore) migrateWinnersPost() error {
	has, err := s.hasTableColumn("settled_quarters", "winners_post")
	if err != nil || has {
		return err
	}
	_, err = s.db.Exec(`ALTER TABLE settled_quarters ADD COLUMN winners_post TEXT NOT NULL DEFAULT ''`)
	return err
}

// migrateRemovedPolls adds metric_polls.message_removed. Polls that were
// resolved before that go away together with the old BOTW channel.
func (s *SQLiteStore) migrateRemovedPolls() error {
	has, err := s.hasTableColumn("metric_polls", "message_removed")
	if err != nil || has {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`ALTER TABLE metric_polls ADD COLUMN message_removed BOOLEAN NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE metric_polls SET message_removed = 1 WHERE status IN (?, ?)`, MetricPollClosed, MetricPollFailed); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) migrateRankRoleColor() error {
	has, err := s.hasTableColumn("rank_roles", "color")
	if err != nil || has {
		return err
	}
	_, err = s.db.Exec(`ALTER TABLE rank_roles ADD COLUMN color INTEGER NOT NULL DEFAULT 0`)
	return err
}

// LegacyDonationChannel is a channel that an admin picked with the removed
// /setup-donation-channel command. It is only read by the one-time cleanup
// that deletes these channels before DropLegacyDonationData runs.
type LegacyDonationChannel struct {
	GuildID   string
	ChannelID string
}

// LegacyDonationChannels returns every guild's stored donation channel. It
// returns nothing once DropLegacyDonationData has run, and on databases
// created after the donations feature was removed.
func (s *SQLiteStore) LegacyDonationChannels(ctx context.Context) ([]LegacyDonationChannel, error) {
	has, err := s.hasTableColumn("guilds", "donation_channel_id")
	if err != nil || !has {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT guild_id, donation_channel_id FROM guilds
		WHERE donation_channel_id IS NOT NULL AND donation_channel_id != ''
		ORDER BY guild_id`)
	if err != nil {
		return nil, fmt.Errorf("list legacy donation channels: %w", err)
	}
	defer rows.Close()

	var channels []LegacyDonationChannel
	for rows.Next() {
		var c LegacyDonationChannel
		if err := rows.Scan(&c.GuildID, &c.ChannelID); err != nil {
			return nil, fmt.Errorf("scan legacy donation channel: %w", err)
		}
		channels = append(channels, c)
	}
	return channels, rows.Err()
}

// DropLegacyDonationData removes what is left of the donations feature: the
// donations and donation_spending tables and the guilds.donation_channel_id
// and guilds.donation_msg_id columns. Call it only after the stored donation
// channels have been read and deleted in Discord. It is a no-op when there is
// nothing left to drop. DROP COLUMN needs SQLite 3.35+, which the bundled
// modernc.org/sqlite driver provides.
func (s *SQLiteStore) DropLegacyDonationData(ctx context.Context) error {
	var stmts []string
	for _, column := range []string{"donation_msg_id", "donation_channel_id"} {
		has, err := s.hasTableColumn("guilds", column)
		if err != nil {
			return err
		}
		if has {
			stmts = append(stmts, "ALTER TABLE guilds DROP COLUMN "+column)
		}
	}
	stmts = append(stmts,
		`DROP TABLE IF EXISTS donation_spending`,
		`DROP TABLE IF EXISTS donations`,
	)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("drop legacy donation data (%s): %w", q, err)
		}
	}
	return tx.Commit()
}
