package database

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// SavePointPayout stores one payout that may happen more than once, such as an
// admin correction.
func (s *SQLiteStore) SavePointPayout(ctx context.Context, p *PointPayout) error {
	return insertPointPayout(ctx, s.db, p)
}

// SavePointPayoutsOnce stores payouts, all or none. It stores nothing and
// returns false if the guild already has a payout of source for onceKey.
func (s *SQLiteStore) SavePointPayoutsOnce(ctx context.Context, guildID string, source PointSource, onceKey string, payouts []*PointPayout) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	paid, err := hasPointPayout(ctx, tx, guildID, source, onceKey)
	if err != nil || paid {
		return false, err
	}
	for _, p := range payouts {
		if err := insertPointPayout(ctx, tx, p); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// HasPointPayout reports whether anyone in the guild was paid by source for onceKey.
func (s *SQLiteStore) HasPointPayout(ctx context.Context, guildID string, source PointSource, onceKey string) (bool, error) {
	return hasPointPayout(ctx, s.db, guildID, source, onceKey)
}

func hasPointPayout(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, guildID string, source PointSource, onceKey string) (bool, error) {
	var paid bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM point_payouts WHERE guild_id = ? AND source = ? AND once_key = ?)`,
		guildID, source, onceKey).Scan(&paid)
	return paid, err
}

func insertPointPayout(ctx context.Context, e execer, p *PointPayout) error {
	_, err := e.ExecContext(ctx, `
		INSERT INTO point_payouts (guild_id, discord_user_id, source, amount, quarter, once_key, reason, paid_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		p.GuildID, p.DiscordUserID, p.Source, p.Amount, p.Quarter, sql.NullString{String: p.OnceKey, Valid: p.OnceKey != ""}, p.Reason, p.PaidAt)
	if err != nil {
		return fmt.Errorf("save %s payout for %s: %w", p.Source, p.DiscordUserID, err)
	}
	return nil
}

// SettleQuarter stores the bonuses of a quarter and marks it as settled, in one
// transaction. It stores nothing and returns false if it was settled before.
func (s *SQLiteStore) SettleQuarter(ctx context.Context, guildID, quarter string, bonuses []*PointPayout, settledAt time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO settled_quarters (guild_id, quarter, settled_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		guildID, quarter, settledAt)
	if err != nil {
		return false, fmt.Errorf("mark %s as settled: %w", quarter, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	for _, p := range bonuses {
		if err := insertPointPayout(ctx, tx, p); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// UnsettledQuarters returns the quarters with payouts that SettleQuarter has
// not settled yet, including running ones.
func (s *SQLiteStore) UnsettledQuarters(ctx context.Context) ([]GuildQuarter, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT guild_id, quarter FROM point_payouts p
		WHERE NOT EXISTS (SELECT 1 FROM settled_quarters q WHERE q.guild_id = p.guild_id AND q.quarter = p.quarter)
		ORDER BY guild_id, quarter`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var quarters []GuildQuarter
	for rows.Next() {
		var q GuildQuarter
		if err := rows.Scan(&q.GuildID, &q.Quarter); err != nil {
			return nil, err
		}
		quarters = append(quarters, q)
	}
	return quarters, rows.Err()
}

// QuarterScores returns the points in a quarter of every participant with a
// payout in it, highest first. A joined week is a week with a Boss or Skill
// minimum payout. Someone who left with /exit is not a participant.
func (s *SQLiteStore) QuarterScores(ctx context.Context, guildID, quarter string) ([]QuarterScore, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.discord_user_id, SUM(p.amount) AS points,
			COUNT(DISTINCT CASE WHEN p.source IN (?, ?) THEN p.once_key END)
		FROM point_payouts p
		JOIN participants m ON m.guild_id = p.guild_id AND m.discord_user_id = p.discord_user_id
		WHERE p.guild_id = ? AND p.quarter = ?
		GROUP BY p.discord_user_id
		ORDER BY points DESC, p.discord_user_id`,
		PointSourceBOTWMinimum, PointSourceSOTWMinimum, guildID, quarter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var scores []QuarterScore
	for rows.Next() {
		var score QuarterScore
		if err := rows.Scan(&score.DiscordUserID, &score.Points, &score.JoinedWeeks); err != nil {
			return nil, err
		}
		scores = append(scores, score)
	}
	return scores, rows.Err()
}

// PaidMembers returns how many members source paid for onceKey.
func (s *SQLiteStore) PaidMembers(ctx context.Context, guildID string, source PointSource, onceKey string) (int, error) {
	var members int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT discord_user_id) FROM point_payouts WHERE guild_id = ? AND source = ? AND once_key = ?`,
		guildID, source, onceKey).Scan(&members)
	return members, err
}

// QuarterBonuses returns who got a bonus for a quarter, highest first.
func (s *SQLiteStore) QuarterBonuses(ctx context.Context, guildID, quarter string) ([]QuarterScore, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT discord_user_id, amount FROM point_payouts
		WHERE guild_id = ? AND quarter = ? AND source = ? ORDER BY amount DESC, discord_user_id`,
		guildID, quarter, PointSourceQuarterTop3)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bonuses []QuarterScore
	for rows.Next() {
		var bonus QuarterScore
		if err := rows.Scan(&bonus.DiscordUserID, &bonus.Points); err != nil {
			return nil, err
		}
		bonuses = append(bonuses, bonus)
	}
	return bonuses, rows.Err()
}

// TotalPoints returns a member's points over all quarters.
func (s *SQLiteStore) TotalPoints(ctx context.Context, guildID, discordUserID string) (int, error) {
	var total int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount), 0) FROM point_payouts WHERE guild_id = ? AND discord_user_id = ?`,
		guildID, discordUserID).Scan(&total)
	return total, err
}
