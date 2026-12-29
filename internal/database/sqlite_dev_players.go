package database

import (
	"context"
	"fmt"
)

// DeleteMembersWithPrefix deletes the participants of a guild whose Discord
// user ID starts with prefix, with everything stored about them, and returns
// how many there were. It also takes them out of the members who reached the
// minimum in past weeks.
func (s *SQLiteStore) DeleteMembersWithPrefix(ctx context.Context, guildID, prefix string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	const isMember = `substr(discord_user_id, 1, length(?1)) = ?1`
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM participants WHERE guild_id = ?2 AND `+isMember, prefix, guildID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count members: %w", err)
	}
	for _, query := range []string{
		`UPDATE metric_weeks SET members_reached = MAX(0, members_reached - (
			SELECT COUNT(*) FROM (
				SELECT SUM(MAX(s.current_value - s.start_value, 0)) AS gain,
					COALESCE(CASE e.type WHEN 'botw' THEN e.threshold_kc ELSE e.xp_threshold END, 0) AS minimum
				FROM events e
				JOIN snapshots s ON s.event_id = e.id
				JOIN accounts a ON a.id = s.account_id
				WHERE e.is_active = 0 AND e.guild_id = metric_weeks.guild_id AND e.type = metric_weeks.type
				AND e.start_time = metric_weeks.start_time AND ` + isMember + `
				GROUP BY a.discord_user_id
			) WHERE gain >= minimum
		)) WHERE guild_id = ?2`,
		`DELETE FROM point_payouts WHERE guild_id = ?2 AND ` + isMember,
		`DELETE FROM member_ranks WHERE guild_id = ?2 AND ` + isMember,
		`DELETE FROM missing_account_notifications WHERE guild_id = ?2 AND ` + isMember,
		`DELETE FROM participants WHERE guild_id = ?2 AND ` + isMember,
		`DELETE FROM accounts WHERE ` + isMember, // and their snapshots
	} {
		if _, err := tx.ExecContext(ctx, query, prefix, guildID); err != nil {
			return 0, fmt.Errorf("delete members: %w", err)
		}
	}
	return count, tx.Commit()
}
