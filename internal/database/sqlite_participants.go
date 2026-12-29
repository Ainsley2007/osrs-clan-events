package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SaveParticipant inserts a participant or overwrites its point totals.
func (s *SQLiteStore) SaveParticipant(ctx context.Context, p *Participant) error {
	query := `INSERT INTO participants (discord_user_id, guild_id, total_points_botw, total_points_sotw)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(discord_user_id, guild_id) DO UPDATE SET
		total_points_botw = excluded.total_points_botw,
		total_points_sotw = excluded.total_points_sotw;`

	_, err := s.db.ExecContext(ctx, query, p.DiscordUserID, p.GuildID, p.TotalPointsBOTW, p.TotalPointsSOTW)
	return err
}

// EnsureParticipant creates a zero-point participant row for the user in the
// guild if one does not already exist. An existing row, including its points,
// is left untouched.
func (s *SQLiteStore) EnsureParticipant(ctx context.Context, discordUserID, guildID string) error {
	query := `INSERT INTO participants (discord_user_id, guild_id, total_points_botw, total_points_sotw)
		VALUES (?, ?, 0, 0)
		ON CONFLICT(discord_user_id, guild_id) DO NOTHING;`

	if _, err := s.db.ExecContext(ctx, query, discordUserID, guildID); err != nil {
		return fmt.Errorf("ensure participant: %w", err)
	}
	return nil
}

// Participant returns the participant row for the user in the guild.
// It returns an error wrapping ErrNotFound if no such row exists.
func (s *SQLiteStore) Participant(ctx context.Context, discordUserID, guildID string) (*Participant, error) {
	query := `SELECT discord_user_id, guild_id, total_points_botw, total_points_sotw
		FROM participants WHERE discord_user_id = ? AND guild_id = ?`

	var p Participant
	err := s.db.QueryRowContext(ctx, query, discordUserID, guildID).Scan(
		&p.DiscordUserID, &p.GuildID, &p.TotalPointsBOTW, &p.TotalPointsSOTW,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("participant: %w", ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// ParticipantsByGuild returns a guild's participants.
func (s *SQLiteStore) ParticipantsByGuild(ctx context.Context, guildID string) ([]*Participant, error) {
	query := `SELECT discord_user_id, guild_id, total_points_botw, total_points_sotw
		FROM participants WHERE guild_id = ?`
	rows, err := s.db.QueryContext(ctx, query, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var participants []*Participant
	for rows.Next() {
		var p Participant
		if err := rows.Scan(&p.DiscordUserID, &p.GuildID, &p.TotalPointsBOTW, &p.TotalPointsSOTW); err != nil {
			return nil, err
		}
		participants = append(participants, &p)
	}
	return participants, rows.Err()
}

// DeleteParticipant removes a participant from a guild.
func (s *SQLiteStore) DeleteParticipant(ctx context.Context, discordUserID, guildID string) error {
	query := `DELETE FROM participants WHERE discord_user_id = ? AND guild_id = ?`
	_, err := s.db.ExecContext(ctx, query, discordUserID, guildID)
	return err
}
