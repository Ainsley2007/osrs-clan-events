package database

import (
	"context"
	"database/sql"
	"fmt"
)

// SettleRanks gives every participant the rank of their total points, unless
// they have a higher one. rankOf returns the rank for a number of points. The
// admins count as knowing the first rank that a member gets.
func (s *SQLiteStore) SettleRanks(ctx context.Context, rankOf func(points int) int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := settleRanks(ctx, tx, rankOf, `1`); err != nil {
		return err
	}
	return tx.Commit()
}

func settleRanks(ctx context.Context, tx *sql.Tx, rankOf func(points int) int, where string, args ...any) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT p.guild_id, p.discord_user_id, COALESCE(r.rank, 0),
			(SELECT COALESCE(SUM(amount), 0) FROM point_payouts o WHERE o.guild_id = p.guild_id AND o.discord_user_id = p.discord_user_id)
		FROM participants p
		JOIN guilds g ON g.guild_id = p.guild_id
		LEFT JOIN member_ranks r ON r.guild_id = p.guild_id AND r.discord_user_id = p.discord_user_id
		WHERE `+where, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var higher []MemberRank
	for rows.Next() {
		var m MemberRank
		var points int
		if err := rows.Scan(&m.GuildID, &m.DiscordUserID, &m.Rank, &points); err != nil {
			return err
		}
		if rank := rankOf(points); rank > m.Rank {
			m.Rank = rank
			higher = append(higher, m)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range higher {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO member_ranks (guild_id, discord_user_id, rank, told_rank) VALUES (?1, ?2, ?3, ?3)
			ON CONFLICT(guild_id, discord_user_id) DO UPDATE SET rank = excluded.rank`, m.GuildID, m.DiscordUserID, m.Rank); err != nil {
			return fmt.Errorf("save rank of %s: %w", m.DiscordUserID, err)
		}
	}
	return nil
}

// SaveCorrection stores the correction of an admin, and gives the member the
// rank of their new total. That is only a lower one if the correction takes so
// many points that they are for a lower rank.
func (s *SQLiteStore) SaveCorrection(ctx context.Context, p *PointPayout, rankOf func(points int) int) (rankChanged bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if rankChanged, err = payAndRank(ctx, tx, p, rankOf); err != nil {
		return false, err
	}
	return rankChanged, tx.Commit()
}

// payAndRank stores a payout and gives the member the rank of their new total.
func payAndRank(ctx context.Context, tx *sql.Tx, p *PointPayout, rankOf func(points int) int) (rankChanged bool, err error) {
	if err := insertPointPayout(ctx, tx, p); err != nil {
		return false, err
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT SUM(amount) FROM point_payouts WHERE guild_id = ? AND discord_user_id = ?`,
		p.GuildID, p.DiscordUserID).Scan(&total); err != nil {
		return false, err
	}
	rank := rankOf(total)
	mayLower := rank < rankOf(total-p.Amount)
	res, err := tx.ExecContext(ctx, `
		UPDATE member_ranks SET rank = ?1
		WHERE guild_id = ?2 AND discord_user_id = ?3 AND (rank < ?1 OR rank > ?1 AND ?4)`,
		rank, p.GuildID, p.DiscordUserID, mayLower)
	if err != nil {
		return false, fmt.Errorf("change the rank of %s: %w", p.DiscordUserID, err)
	}
	changed, err := res.RowsAffected()
	return changed > 0, err
}

const memberRankQuery = `
	SELECT r.guild_id, r.discord_user_id, r.rank, r.told_rank, r.role_rank, r.post_key, r.post_rank, r.post_channel_id, r.post_after
	FROM member_ranks r
	LEFT JOIN participants p ON p.guild_id = r.guild_id AND p.discord_user_id = r.discord_user_id
	WHERE r.guild_id = ? `

func (s *SQLiteStore) memberRanks(ctx context.Context, where string, args ...any) ([]*MemberRank, error) {
	rows, err := s.db.QueryContext(ctx, memberRankQuery+where+` ORDER BY r.discord_user_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []*MemberRank
	for rows.Next() {
		var m MemberRank
		if err := rows.Scan(&m.GuildID, &m.DiscordUserID, &m.Rank, &m.ToldRank, &m.RoleRank,
			&m.PostKey, &m.PostRank, &m.PostChannelID, &m.PostAfter); err != nil {
			return nil, err
		}
		members = append(members, &m)
	}
	return members, rows.Err()
}

// MemberRank returns the rank of a member, or an error wrapping ErrNotFound if
// they never had one.
func (s *SQLiteStore) MemberRank(ctx context.Context, guildID, discordUserID string) (*MemberRank, error) {
	members, err := s.memberRanks(ctx, `AND r.discord_user_id = ?`, guildID, discordUserID)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("rank of member: %w", ErrNotFound)
	}
	return members[0], nil
}

// MemberRanks returns the ranks of the participants of a guild.
func (s *SQLiteStore) MemberRanks(ctx context.Context, guildID string) ([]*MemberRank, error) {
	return s.memberRanks(ctx, `AND p.discord_user_id IS NOT NULL`, guildID)
}

// MembersWithOtherRole returns the members, also former participants, who do
// not have the role of their rank as far as the bot knows.
func (s *SQLiteStore) MembersWithOtherRole(ctx context.Context, guildID string) ([]*MemberRank, error) {
	return s.memberRanks(ctx, `AND r.role_rank != r.rank`, guildID)
}

// SetRoleRank stores which role a member has. It does nothing if the member was
// removed in the meantime.
func (s *SQLiteStore) SetRoleRank(ctx context.Context, guildID, discordUserID string, roleRank int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE member_ranks SET role_rank = ? WHERE guild_id = ? AND discord_user_id = ?`, roleRank, guildID, discordUserID)
	return err
}

// UntoldMemberRanks returns the participants of a guild with a rank that the
// admins do not know of, or with a post that may be on Discord already.
func (s *SQLiteStore) UntoldMemberRanks(ctx context.Context, guildID string) ([]*MemberRank, error) {
	return s.memberRanks(ctx, `AND p.discord_user_id IS NOT NULL AND (r.rank != r.told_rank OR r.post_key != '')`, guildID)
}

// BeginRankPost stores the Post fields of the members of a post before it is
// sent. Whoever had the key of the post but is not in it any more loses the key,
// so that FinishRankPost leaves them untold. It returns false, and stores nothing,
// if one of the members does not have the rank PostRank any more.
func (s *SQLiteStore) BeginRankPost(ctx context.Context, members []*MemberRank) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	for _, m := range members {
		if _, err := tx.ExecContext(ctx, `UPDATE member_ranks SET post_key = '' WHERE guild_id = ? AND post_key = ?`, m.GuildID, m.PostKey); err != nil {
			return false, err
		}
	}
	for _, m := range members {
		res, err := tx.ExecContext(ctx, `
			UPDATE member_ranks SET post_key = ?, post_rank = ?, post_channel_id = ?, post_after = ?
			WHERE guild_id = ? AND discord_user_id = ? AND rank = ?`,
			m.PostKey, m.PostRank, m.PostChannelID, m.PostAfter, m.GuildID, m.DiscordUserID, m.PostRank)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return false, err
		}
	}
	return true, tx.Commit()
}

// FinishRankPost stores that the post with a key is on Discord. It does nothing
// if that is known.
func (s *SQLiteStore) FinishRankPost(ctx context.Context, guildID, postKey string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE member_ranks SET told_rank = post_rank, post_key = '' WHERE guild_id = ? AND post_key = ?`, guildID, postKey)
	return err
}

// CancelRankPost stores that the post with a key is not on Discord and will not come.
func (s *SQLiteStore) CancelRankPost(ctx context.Context, guildID, postKey string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE member_ranks SET post_key = '' WHERE guild_id = ? AND post_key = ?`, guildID, postKey)
	return err
}

// RankRoles returns the roles of a guild by the number of their rank.
func (s *SQLiteStore) RankRoles(ctx context.Context, guildID string) (map[int]*RankRole, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT guild_id, rank, role_id, name, picture_id, color FROM rank_roles WHERE guild_id = ?`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := make(map[int]*RankRole)
	for rows.Next() {
		var r RankRole
		if err := rows.Scan(&r.GuildID, &r.Rank, &r.RoleID, &r.Name, &r.PictureID, &r.Color); err != nil {
			return nil, err
		}
		roles[r.Rank] = &r
	}
	return roles, rows.Err()
}

// SaveRankRole stores the role of a rank, replacing an earlier one. It fails if
// the guild was deleted.
func (s *SQLiteStore) SaveRankRole(ctx context.Context, r *RankRole) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO rank_roles (guild_id, rank, role_id, name, picture_id, color) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(guild_id, rank) DO UPDATE SET
			role_id = excluded.role_id, name = excluded.name, picture_id = excluded.picture_id, color = excluded.color`,
		r.GuildID, r.Rank, r.RoleID, r.Name, r.PictureID, r.Color)
	return err
}
