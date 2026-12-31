package database

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
)

type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// payAward gives the members of an approved proof their points and the rank that
// belongs to them, in the transaction of the approval.
func payAward(ctx context.Context, tx *sql.Tx, guildID string, award *Award) (*AwardResult, error) {
	result := &AwardResult{}
	for _, member := range award.Members {
		paid := MemberAward{ProofMember: member}
		var inQuarter int
		if err := tx.QueryRowContext(ctx, `
			SELECT
				EXISTS (SELECT 1 FROM participants WHERE guild_id = ?1 AND discord_user_id = ?2),
				(SELECT COALESCE(SUM(amount), 0) FROM point_payouts
					WHERE guild_id = ?1 AND discord_user_id = ?2 AND quarter = ?3 AND source IN (?4, ?5)),
				(SELECT COALESCE(SUM(p.amount), 0) FROM point_payouts p
					JOIN pb_submissions s ON s.id = CAST(p.once_key AS INTEGER)
					WHERE p.guild_id = ?1 AND p.discord_user_id = ?2 AND p.quarter = ?3 AND p.source = ?4 AND s.category_slug = ?6)`,
			guildID, member.DiscordUserID, award.Quarter, PointSourcePB, PointSourceSplit, award.CategorySlug,
		).Scan(&paid.InServer, &inQuarter, &paid.PaidBefore); err != nil {
			return nil, fmt.Errorf("load earlier points of %s: %w", member.DiscordUserID, err)
		}
		if slices.Contains(award.Absent, member.DiscordUserID) {
			paid.InServer = false
		}
		if paid.InServer {
			owed := max(award.Points-paid.PaidBefore, 0)
			paid.Points = min(owed, max(award.QuarterLimit-inQuarter, 0))
			paid.Limited = paid.Points < owed
		}
		if paid.Points > 0 {
			rankChanged, err := payAndRank(ctx, tx, &PointPayout{
				GuildID: guildID, DiscordUserID: member.DiscordUserID, Source: award.Source, Amount: paid.Points,
				Quarter: award.Quarter, OnceKey: proofOnceKey(award.SubmissionID), Reason: award.Reason, PaidAt: award.PaidAt,
			}, award.RankOf)
			if err != nil {
				return nil, err
			}
			result.RankChanged = result.RankChanged || rankChanged
		}
		result.Members = append(result.Members, paid)
	}
	return result, nil
}

// proofOnceKey makes a member get points only once for a submission. payAward
// finds the category of an earlier PB with it.
func proofOnceKey(submissionID int64) string { return strconv.FormatInt(submissionID, 10) }

// PaidForProof returns what each of the members was paid for a submission.
func (s *SQLiteStore) PaidForProof(ctx context.Context, guildID string, source PointSource, submissionID int64, members []ProofMember) ([]MemberAward, error) {
	var paid []MemberAward
	for _, member := range members {
		award := MemberAward{ProofMember: member}
		if err := s.db.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(amount), 0) FROM point_payouts
			WHERE guild_id = ? AND discord_user_id = ? AND source = ? AND once_key = ?`,
			guildID, member.DiscordUserID, source, proofOnceKey(submissionID)).Scan(&award.Points); err != nil {
			return nil, err
		}
		paid = append(paid, award)
	}
	return paid, nil
}

// proofMemberTable is a table that stores the members of submissions in order.
type proofMemberTable string

const (
	pbTeammates  proofMemberTable = "pb_teammates"
	splitMembers proofMemberTable = "split_members"
)

func (table proofMemberTable) save(ctx context.Context, tx *sql.Tx, submissionID int64, members []ProofMember) error {
	for i, member := range members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+string(table)+` (submission_id, position, discord_user_id, display_name) VALUES (?, ?, ?, ?)`,
			submissionID, i, member.DiscordUserID, member.DisplayName); err != nil {
			return fmt.Errorf("save a member of submission %d: %w", submissionID, err)
		}
	}
	return nil
}

func (table proofMemberTable) load(ctx context.Context, q rowsQuerier, submissionID int64) ([]ProofMember, error) {
	rows, err := q.QueryContext(ctx, `SELECT discord_user_id, display_name FROM `+string(table)+` WHERE submission_id = ? ORDER BY position`, submissionID)
	if err != nil {
		return nil, fmt.Errorf("load the members of submission %d: %w", submissionID, err)
	}
	defer rows.Close()
	var members []ProofMember
	for rows.Next() {
		var member ProofMember
		if err := rows.Scan(&member.DiscordUserID, &member.DisplayName); err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}
