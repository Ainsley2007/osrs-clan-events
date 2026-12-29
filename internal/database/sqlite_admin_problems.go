package database

import (
	"context"
	"time"
)

// SaveAdminProblem remembers that the admins were told about a problem at
// reportedAt.
func (s *SQLiteStore) SaveAdminProblem(ctx context.Context, guildID, problem string, reportedAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO admin_problems (guild_id, problem, reported_at) VALUES (?, ?, ?)
		ON CONFLICT(guild_id, problem) DO UPDATE SET reported_at = excluded.reported_at`, guildID, problem, reportedAt)
	return err
}

// DeleteAdminProblem forgets a problem.
func (s *SQLiteStore) DeleteAdminProblem(ctx context.Context, guildID, problem string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM admin_problems WHERE guild_id = ? AND problem = ?`, guildID, problem)
	return err
}

// AdminProblems returns when the admins were told about each open problem.
func (s *SQLiteStore) AdminProblems(ctx context.Context, guildID string) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT problem, reported_at FROM admin_problems WHERE guild_id = ?`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	problems := make(map[string]time.Time)
	for rows.Next() {
		var problem string
		var reportedAt time.Time
		if err := rows.Scan(&problem, &reportedAt); err != nil {
			return nil, err
		}
		problems[problem] = reportedAt
	}
	return problems, rows.Err()
}
