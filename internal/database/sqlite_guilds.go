package database

import (
	"context"
	"database/sql"
	"fmt"
)

// CreateGuild adds a guild without any channels. It does nothing if the guild
// exists.
func (s *SQLiteStore) CreateGuild(ctx context.Context, guildID string) error {
	// An older version of the bot cannot read NULL in these columns.
	_, err := s.db.ExecContext(ctx, `INSERT INTO guilds (
			guild_id, log_channel_id, botw_category_id, botw_channel_id, botw_overall_channel_id, botw_msg_id, botw_overall_msg_id,
			sotw_category_id, sotw_channel_id, sotw_overall_channel_id, sotw_msg_id, sotw_overall_msg_id,
			pb_category_id, pb_leaderboard_channel_id, pb_proofs_channel_id, interval_day, interval_time
		) VALUES (?, '', '', '', '', '', '', '', '', '', '', '', '', '', '', 'Sunday', '22:00')
		ON CONFLICT DO NOTHING`, guildID)
	return err
}

// SaveGuild inserts a guild, or updates everything except its log channel and
// whether the vote is open: those can change while the bot works with an older
// copy. Use SetLogChannel and SetVoteOpen for them.
func (s *SQLiteStore) SaveGuild(ctx context.Context, g *Guild) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO guilds (guild_id, log_channel_id, botw_msg_id, botw_overall_msg_id, sotw_msg_id, sotw_overall_msg_id)
		VALUES (?, ?, '', '', '', '') ON CONFLICT DO NOTHING`, g.GuildID, g.LogChannelID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE guilds SET
			events_category_id = ?, events_channel_id = ?, vote_channel_id = ?,
			botw_category_id = ?, botw_channel_id = ?, botw_overall_channel_id = ?,
			sotw_category_id = ?, sotw_channel_id = ?, sotw_overall_channel_id = ?,
			pb_category_id = ?, pb_leaderboard_channel_id = ?, pb_proofs_channel_id = ?,
			interval_day = ?, interval_time = ?
		WHERE guild_id = ?`,
		g.EventsCategoryID, g.EventsChannelID, g.VoteChannelID,
		g.BOTWCategoryID, g.BOTWChannelID, g.BOTWOverallChannelID,
		g.SOTWCategoryID, g.SOTWChannelID, g.SOTWOverallChannelID,
		g.PBCategoryID, g.PBLeaderboardChannelID, g.PBProofsChannelID,
		g.IntervalDay, g.IntervalTime, g.GuildID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetLogChannel changes the channel for admin messages of an existing guild.
func (s *SQLiteStore) SetLogChannel(ctx context.Context, guildID, channelID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE guilds SET log_channel_id = ? WHERE guild_id = ?`, channelID, guildID)
	return err
}

// SetVoteOpen stores whether members can vote in the vote channel.
func (s *SQLiteStore) SetVoteOpen(ctx context.Context, guildID string, open bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE guilds SET vote_open = ? WHERE guild_id = ?`, open, guildID)
	return err
}

// Guild returns a guild's configuration.
func (s *SQLiteStore) Guild(ctx context.Context, guildID string) (*Guild, error) {
	query := `SELECT guild_id, log_channel_id, events_category_id, events_channel_id, vote_channel_id, vote_open,
		botw_category_id, botw_channel_id, botw_overall_channel_id,
		sotw_category_id, sotw_channel_id, sotw_overall_channel_id,
		COALESCE(pb_category_id, ''), COALESCE(pb_leaderboard_channel_id, ''), COALESCE(pb_proofs_channel_id, ''),
		interval_day, interval_time
		FROM guilds WHERE guild_id = ?`

	var g Guild
	err := s.db.QueryRowContext(ctx, query, guildID).Scan(
		&g.GuildID, &g.LogChannelID, &g.EventsCategoryID, &g.EventsChannelID, &g.VoteChannelID, &g.VoteOpen,
		&g.BOTWCategoryID, &g.BOTWChannelID, &g.BOTWOverallChannelID,
		&g.SOTWCategoryID, &g.SOTWChannelID, &g.SOTWOverallChannelID,
		&g.PBCategoryID, &g.PBLeaderboardChannelID, &g.PBProofsChannelID,
		&g.IntervalDay, &g.IntervalTime,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("guild %s: %w", guildID, ErrNotFound)
	}
	return &g, err
}

// DeleteGuild deletes a guild and all of its data in one transaction.
func (s *SQLiteStore) DeleteGuild(ctx context.Context, guildID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := deleteGuildData(ctx, tx, guildID); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteGuildData(ctx context.Context, tx *sql.Tx, guildID string) error {
	queries := []string{
		`DELETE FROM snapshots WHERE event_id IN (SELECT id FROM events WHERE guild_id = ?)`,
		`DELETE FROM events WHERE guild_id = ?`,
		`DELETE FROM metric_weeks WHERE guild_id = ?`,
		`DELETE FROM metric_polls WHERE guild_id = ?`,
		`DELETE FROM forced_metrics WHERE guild_id = ?`,
		`DELETE FROM point_payouts WHERE guild_id = ?`,
		`DELETE FROM settled_quarters WHERE guild_id = ?`,
		`DELETE FROM weekly_posts WHERE guild_id = ?`,
		`DELETE FROM admin_problems WHERE guild_id = ?`,
		`DELETE FROM rank_roles WHERE guild_id = ?`,
		`DELETE FROM member_ranks WHERE guild_id = ?`,
		`DELETE FROM missing_account_notifications WHERE guild_id = ?`,
		`DELETE FROM missing_account_weekly_summaries WHERE guild_id = ?`,
		`DELETE FROM pb_records WHERE guild_id = ?`,
		`DELETE FROM pb_teammates WHERE submission_id IN (SELECT id FROM pb_submissions WHERE guild_id = ?)`,
		`DELETE FROM pb_submissions WHERE guild_id = ?`,
		`DELETE FROM split_members WHERE submission_id IN (SELECT id FROM drop_splits WHERE guild_id = ?)`,
		`DELETE FROM drop_splits WHERE guild_id = ?`,
		`DELETE FROM pb_group_bundle_messages WHERE guild_id = ?`,
		`DELETE FROM participants WHERE guild_id = ?`,
		`DELETE FROM guilds WHERE guild_id = ?`,
	}
	for _, q := range queries {
		if _, err := tx.ExecContext(ctx, q, guildID); err != nil {
			return fmt.Errorf("delete guild %s: %w", guildID, err)
		}
	}
	return nil
}

// ListGuildIDs returns the IDs of all configured guilds.
func (s *SQLiteStore) ListGuildIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT guild_id FROM guilds`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// PurgeOrphanedEvents deletes the data of guilds that have events but no
// guild row. It returns how many guilds it purged.
func (s *SQLiteStore) PurgeOrphanedEvents(ctx context.Context) (int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT e.guild_id FROM events e
		LEFT JOIN guilds g ON e.guild_id = g.guild_id
		WHERE g.guild_id IS NULL`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var guildIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		guildIDs = append(guildIDs, id)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	purged := 0
	for _, guildID := range guildIDs {
		if err := s.DeleteGuild(ctx, guildID); err != nil {
			return purged, err
		}
		purged++
	}
	return purged, nil
}
