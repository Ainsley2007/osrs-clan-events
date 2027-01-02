package database

import (
	"fmt"
	"log"
)

func (s *SQLiteStore) init() error {
	// journal_mode is persisted in the database file, so setting it once
	// through any connection is enough.
	if _, err := s.db.Exec("PRAGMA journal_mode = WAL;"); err != nil {
		return fmt.Errorf("enable WAL mode: %w", err)
	}
	if _, err := s.db.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		return fmt.Errorf("enable foreign keys: %w", err)
	}

	queries := []string{
		`CREATE TABLE IF NOT EXISTS guilds (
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
			interval_day TEXT DEFAULT 'Sunday',
			interval_time TEXT DEFAULT '22:00',
			events_category_id TEXT NOT NULL DEFAULT '',
			events_channel_id TEXT NOT NULL DEFAULT '',
			vote_channel_id TEXT NOT NULL DEFAULT '',
			vote_open BOOLEAN NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS participants (
			discord_user_id TEXT,
			guild_id TEXT,
			total_points_botw INTEGER DEFAULT 0,
			total_points_sotw INTEGER DEFAULT 0,
			PRIMARY KEY (discord_user_id, guild_id),
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS accounts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rsn TEXT NOT NULL,
			discord_user_id TEXT NOT NULL,
			error_count INTEGER DEFAULT 0,
			is_active BOOLEAN DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			guild_id TEXT,
			type TEXT,
			week_number INTEGER,
			metric_json_id TEXT,
			bosses_to_track TEXT,
			start_time DATETIME,
			end_time DATETIME,
			is_active BOOLEAN DEFAULT 1,
			points_per_kc REAL,
			points_per_xp REAL,
			threshold_kc INTEGER,
			xp_threshold INTEGER,
			picked_by TEXT NOT NULL DEFAULT '',
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS snapshots (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id INTEGER,
			account_id INTEGER,
			start_value INTEGER,
			current_value INTEGER,
			FOREIGN KEY (event_id) REFERENCES events(id) ON DELETE CASCADE,
			FOREIGN KEY (account_id) REFERENCES accounts(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS missing_account_notifications (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id INTEGER NOT NULL,
			discord_user_id TEXT NOT NULL,
			guild_id TEXT NOT NULL,
			rsn TEXT NOT NULL,
			first_failed_at DATETIME NOT NULL,
			last_failed_at DATETIME NOT NULL,
			dm_sent_at DATETIME,
			resolved_at DATETIME,
			FOREIGN KEY (account_id) REFERENCES accounts(id) ON DELETE CASCADE,
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS missing_account_weekly_summaries (
			guild_id TEXT PRIMARY KEY,
			last_sent_week TEXT NOT NULL,
			last_sent_at DATETIME NOT NULL,
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_missing_account_unresolved
			ON missing_account_notifications(account_id, guild_id)
			WHERE resolved_at IS NULL;`,
		`CREATE INDEX IF NOT EXISTS idx_missing_account_notifications_guild_resolved
			ON missing_account_notifications(guild_id, resolved_at);`,
		`CREATE INDEX IF NOT EXISTS idx_missing_account_notifications_pending_dm
			ON missing_account_notifications(dm_sent_at, resolved_at);`,
		`CREATE TABLE IF NOT EXISTS pb_categories (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			slug TEXT NOT NULL UNIQUE,
			display_name TEXT NOT NULL,
			group_name TEXT NOT NULL DEFAULT 'Minigames',
			group_order INTEGER NOT NULL DEFAULT 0,
			display_order INTEGER NOT NULL DEFAULT 0,
			is_active BOOLEAN NOT NULL DEFAULT 1,
			embed_image_url TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS pb_submissions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			guild_id TEXT NOT NULL,
			category_slug TEXT NOT NULL,
			discord_user_id TEXT NOT NULL,
			display_name TEXT NOT NULL,
			leaderboard_display_name TEXT NOT NULL DEFAULT '',
			time_text TEXT,
			time_centiseconds INTEGER,
			proof_url TEXT NOT NULL,
			proof_message_id TEXT,
			status TEXT NOT NULL,
			reviewed_by_discord_id TEXT,
			reviewed_at DATETIME,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE,
			FOREIGN KEY (category_slug) REFERENCES pb_categories(slug) ON DELETE RESTRICT
		);`,
		`CREATE TABLE IF NOT EXISTS pb_records (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			guild_id TEXT NOT NULL,
			category_slug TEXT NOT NULL,
			discord_user_id TEXT NOT NULL,
			display_name TEXT NOT NULL,
			time_text TEXT NOT NULL,
			time_centiseconds INTEGER NOT NULL,
			proof_submission_id INTEGER NOT NULL,
			proof_url TEXT NOT NULL,
			updated_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL,
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE,
			FOREIGN KEY (category_slug) REFERENCES pb_categories(slug) ON DELETE RESTRICT,
			FOREIGN KEY (proof_submission_id) REFERENCES pb_submissions(id) ON DELETE RESTRICT
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_pb_records_unique_user_category
			ON pb_records(guild_id, category_slug, discord_user_id);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_pb_submissions_proof_message
			ON pb_submissions(guild_id, proof_message_id)
			WHERE proof_message_id IS NOT NULL;`,
		`CREATE TABLE IF NOT EXISTS pb_group_bundle_messages (
			guild_id TEXT NOT NULL,
			group_name TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			message_id TEXT NOT NULL,
			updated_at DATETIME NOT NULL,
			PRIMARY KEY (guild_id, group_name),
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		);`,
		`CREATE INDEX IF NOT EXISTS idx_pb_submissions_pending_message
			ON pb_submissions(guild_id, status, proof_message_id);`,
		`CREATE TABLE IF NOT EXISTS metric_weeks (
			guild_id TEXT NOT NULL,
			type TEXT NOT NULL,
			metric_json_id TEXT NOT NULL,
			start_time DATETIME NOT NULL,
			members_reached INTEGER NOT NULL,
			PRIMARY KEY (guild_id, type, start_time)
		);`,
		`CREATE TABLE IF NOT EXISTS metric_polls (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			guild_id TEXT NOT NULL,
			type TEXT NOT NULL,
			closes_at DATETIME NOT NULL,
			channel_id TEXT NOT NULL,
			message_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			favourite_metric TEXT NOT NULL DEFAULT '',
			repeat_metric TEXT NOT NULL,
			mystery_metric TEXT NOT NULL,
			favourite_votes INTEGER NOT NULL DEFAULT 0,
			repeat_votes INTEGER NOT NULL DEFAULT 0,
			mystery_votes INTEGER NOT NULL DEFAULT 0,
			message_removed BOOLEAN NOT NULL DEFAULT 0,
			UNIQUE (guild_id, type, closes_at)
		);`,
		`CREATE TABLE IF NOT EXISTS forced_metrics (
			guild_id TEXT NOT NULL,
			type TEXT NOT NULL,
			week_start DATETIME NOT NULL,
			metric_json_id TEXT NOT NULL,
			PRIMARY KEY (guild_id, type)
		);`,
		`CREATE TABLE IF NOT EXISTS point_payouts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			guild_id TEXT NOT NULL,
			discord_user_id TEXT NOT NULL,
			source TEXT NOT NULL,
			amount INTEGER NOT NULL,
			quarter TEXT NOT NULL,
			once_key TEXT,
			reason TEXT NOT NULL,
			paid_at DATETIME NOT NULL,
			UNIQUE (guild_id, discord_user_id, source, once_key)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_point_payouts_quarter
			ON point_payouts(guild_id, quarter);`,
		`CREATE TABLE IF NOT EXISTS settled_quarters (
			guild_id TEXT NOT NULL,
			quarter TEXT NOT NULL,
			settled_at DATETIME NOT NULL,
			winners_post TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (guild_id, quarter)
		);`,
		`CREATE TABLE IF NOT EXISTS weekly_posts (
			guild_id TEXT NOT NULL,
			week_start DATETIME NOT NULL,
			channel_id TEXT NOT NULL,
			message_id TEXT NOT NULL,
			finished BOOLEAN NOT NULL DEFAULT 0,
			PRIMARY KEY (guild_id, week_start)
		);`,
		`CREATE TABLE IF NOT EXISTS admin_problems (
			guild_id TEXT NOT NULL,
			problem TEXT NOT NULL,
			reported_at DATETIME NOT NULL,
			PRIMARY KEY (guild_id, problem)
		);`,
		`CREATE TABLE IF NOT EXISTS rank_roles (
			guild_id TEXT NOT NULL,
			rank INTEGER NOT NULL,
			role_id TEXT NOT NULL,
			name TEXT NOT NULL,
			picture_id TEXT NOT NULL,
			color INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (guild_id, rank),
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS member_ranks (
			guild_id TEXT NOT NULL,
			discord_user_id TEXT NOT NULL,
			rank INTEGER NOT NULL,
			told_rank INTEGER NOT NULL,
			role_rank INTEGER NOT NULL DEFAULT 0,
			post_key TEXT NOT NULL DEFAULT '',
			post_rank INTEGER NOT NULL DEFAULT 0,
			post_channel_id TEXT NOT NULL DEFAULT '',
			post_after TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (guild_id, discord_user_id),
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS pb_teammates (
			submission_id INTEGER NOT NULL,
			position INTEGER NOT NULL,
			discord_user_id TEXT NOT NULL,
			display_name TEXT NOT NULL,
			PRIMARY KEY (submission_id, discord_user_id),
			FOREIGN KEY (submission_id) REFERENCES pb_submissions(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS drop_splits (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			guild_id TEXT NOT NULL,
			drop_name TEXT NOT NULL,
			value INTEGER NOT NULL,
			proof_url TEXT NOT NULL,
			proof_message_id TEXT,
			status TEXT NOT NULL,
			reviewed_by_discord_id TEXT,
			reviewed_at DATETIME,
			created_at DATETIME NOT NULL,
			FOREIGN KEY (guild_id) REFERENCES guilds(guild_id) ON DELETE CASCADE
		);`,
		`CREATE INDEX IF NOT EXISTS idx_drop_splits_message ON drop_splits(guild_id, proof_message_id);`,
		`CREATE TABLE IF NOT EXISTS split_members (
			submission_id INTEGER NOT NULL,
			position INTEGER NOT NULL,
			discord_user_id TEXT NOT NULL,
			display_name TEXT NOT NULL,
			PRIMARY KEY (submission_id, discord_user_id),
			FOREIGN KEY (submission_id) REFERENCES drop_splits(id) ON DELETE CASCADE
		);`,
	}

	for _, query := range queries {
		if _, err := s.db.Exec(query); err != nil {
			return fmt.Errorf("execute query %q: %w", query, err)
		}
	}
	if err := s.runColumnMigrations(); err != nil {
		return err
	}
	if err := s.migratePBCategoryGroupingColumns(); err != nil {
		return fmt.Errorf("migrate pb category grouping columns: %w", err)
	}
	if err := s.migratePBSubmissionLeaderboardDisplayName(); err != nil {
		return fmt.Errorf("migrate pb submission leaderboard display name: %w", err)
	}
	if err := s.migrateEventPickedBy(); err != nil {
		return fmt.Errorf("migrate event picked by: %w", err)
	}
	if err := s.migrateGuildChannels(); err != nil {
		return fmt.Errorf("migrate events channels: %w", err)
	}
	if err := s.migrateWinnersPost(); err != nil {
		return fmt.Errorf("migrate winners post: %w", err)
	}
	if err := s.migrateRemovedPolls(); err != nil {
		return fmt.Errorf("migrate removed polls: %w", err)
	}
	if err := s.migrateRankRoleColor(); err != nil {
		return fmt.Errorf("migrate rank role color: %w", err)
	}
	if err := s.seedPBCategories(); err != nil {
		return err
	}
	if err := s.dropLegacyPBLeaderboardMessagesTable(); err != nil {
		return err
	}
	s.ensureUniqueActiveEventIndex()
	if _, err := s.db.Exec(recordFinishedWeeksSQL); err != nil {
		return fmt.Errorf("record finished weeks: %w", err)
	}
	return nil
}

func (s *SQLiteStore) ensureUniqueActiveEventIndex() {
	q := `CREATE UNIQUE INDEX IF NOT EXISTS idx_unique_active_event ON events(guild_id, type, is_active) WHERE is_active = 1;`
	if _, err := s.db.Exec(q); err != nil {
		log.Printf("Warning: failed to create unique active event index: %v", err)
	}
}
