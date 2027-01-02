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
	_, err := insertParticipant(ctx, s.db, discordUserID, guildID)
	return err
}

// EnsureMember makes someone who is in the server a participant, and stores the
// first rank of someone new. From then on every other rank is a rank-up. It
// reports whether there was no row.
func (s *SQLiteStore) EnsureMember(ctx context.Context, guildID, discordUserID string, rankOf func(points int) int) (added bool, err error) {
	// Nearly always there is nothing to do, so this does not wait for the write lock.
	var known bool
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM participants WHERE guild_id = ?1 AND discord_user_id = ?2)
			AND EXISTS (SELECT 1 FROM member_ranks WHERE guild_id = ?1 AND discord_user_id = ?2)`,
		guildID, discordUserID).Scan(&known); err != nil || known {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if added, err = insertParticipant(ctx, tx, discordUserID, guildID); err != nil {
		return false, err
	}
	if err := settleRanks(ctx, tx, rankOf, `r.rank IS NULL AND p.guild_id = ? AND p.discord_user_id = ?`, guildID, discordUserID); err != nil {
		return false, err
	}
	return added, tx.Commit()
}

func insertParticipant(ctx context.Context, db execer, discordUserID, guildID string) (added bool, err error) {
	res, err := db.ExecContext(ctx, `INSERT INTO participants (discord_user_id, guild_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, discordUserID, guildID)
	if err != nil {
		return false, fmt.Errorf("save participant %s: %w", discordUserID, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MemberChanges is how many people SyncMembers added and removed.
type MemberChanges struct {
	New      int
	Returned int // with an account or a rank from before
	Left     int
}

// SyncMembers makes exactly the people in listed the participants of a guild,
// and stores the first rank of those who are new. Participants for whom keep
// returns true stay. Everything else that is stored about someone who left stays too.
func (s *SQLiteStore) SyncMembers(ctx context.Context, guildID string, listed []string, keep func(discordUserID string) bool, rankOf func(points int) int) (MemberChanges, error) {
	var changes MemberChanges
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return changes, err
	}
	defer tx.Rollback()
	left, err := idSet(ctx, tx, `SELECT discord_user_id FROM participants WHERE guild_id = ?`, guildID)
	if err != nil {
		return changes, fmt.Errorf("load participants: %w", err)
	}
	earlier, err := idSet(ctx, tx, `SELECT discord_user_id FROM member_ranks WHERE guild_id = ? UNION SELECT discord_user_id FROM accounts`, guildID)
	if err != nil {
		return changes, fmt.Errorf("load earlier members: %w", err)
	}
	for _, id := range listed {
		if left[id] {
			delete(left, id)
			continue
		}
		added, err := insertParticipant(ctx, tx, id, guildID)
		switch {
		case err != nil:
			return changes, err
		case added && earlier[id]:
			changes.Returned++
		case added:
			changes.New++
		}
	}
	for id := range left {
		if keep(id) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM participants WHERE guild_id = ? AND discord_user_id = ?`, guildID, id); err != nil {
			return changes, fmt.Errorf("remove participant %s: %w", id, err)
		}
		changes.Left++
	}
	if err := settleRanks(ctx, tx, rankOf, `r.rank IS NULL AND p.guild_id = ?`, guildID); err != nil {
		return changes, err
	}
	return changes, tx.Commit()
}

func idSet(ctx context.Context, q rowsQuerier, query string, args ...any) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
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
