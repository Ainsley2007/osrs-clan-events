package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// CreateSplit inserts a split with who sent it in and sets its ID.
func (s *SQLiteStore) CreateSplit(ctx context.Context, split *Split) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO drop_splits (guild_id, drop_name, value, proof_url, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		split.GuildID, split.DropName, split.Value, split.ProofURL, split.Status, split.CreatedAt)
	if err != nil {
		return fmt.Errorf("create split: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("read split id: %w", err)
	}
	if err := splitMembers.save(ctx, tx, id, []ProofMember{split.Member}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit split: %w", err)
	}
	split.ID = id
	return nil
}

// SaveSplitProof stores where the screenshot of a split is and which message in
// the proof queue is about it.
func (s *SQLiteStore) SaveSplitProof(ctx context.Context, splitID int64, proofURL, messageID string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE drop_splits SET proof_url = ?, proof_message_id = ? WHERE id = ?`, proofURL, messageID, splitID); err != nil {
		return fmt.Errorf("save the proof of split %d: %w", splitID, err)
	}
	return nil
}

// SplitByProofMessageID returns the split that a message in the proof queue is
// about, or ErrNotFound.
func (s *SQLiteStore) SplitByProofMessageID(ctx context.Context, guildID, messageID string) (*Split, error) {
	split := &Split{GuildID: guildID, ProofMessageID: messageID}
	err := s.db.QueryRowContext(ctx, `
		SELECT s.id, s.drop_name, s.value, s.proof_url, s.status, COALESCE(s.reviewed_by_discord_id, ''), s.created_at, m.discord_user_id, m.display_name
		FROM drop_splits s JOIN split_members m ON m.submission_id = s.id AND m.position = 0 -- earlier versions stored tagged members after it
		WHERE s.guild_id = ? AND s.proof_message_id = ?`,
		guildID, messageID).Scan(&split.ID, &split.DropName, &split.Value, &split.ProofURL, &split.Status, &split.ReviewedBy, &split.CreatedAt, &split.Member.DiscordUserID, &split.Member.DisplayName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load the split of message %s: %w", messageID, err)
	}
	return split, nil
}

// PendingSplits returns the splits in the proof queue that wait for review,
// oldest first, without who sent them in.
func (s *SQLiteStore) PendingSplits(ctx context.Context, guildID string) ([]*Split, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, drop_name, value, proof_url, proof_message_id, created_at FROM drop_splits
		WHERE guild_id = ? AND status = ? AND proof_message_id IS NOT NULL ORDER BY created_at, id`, guildID, PBSubmissionPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var splits []*Split
	for rows.Next() {
		split := &Split{GuildID: guildID, Status: PBSubmissionPending}
		if err := rows.Scan(&split.ID, &split.DropName, &split.Value, &split.ProofURL, &split.ProofMessageID, &split.CreatedAt); err != nil {
			return nil, err
		}
		splits = append(splits, split)
	}
	return splits, rows.Err()
}

// ApproveSplit approves a pending split and pays award in one transaction; a nil
// award pays nothing. It returns ErrPBSubmissionNotPending if the split was
// reviewed already.
func (s *SQLiteStore) ApproveSplit(ctx context.Context, split *Split, reviewerDiscordID string, reviewedAt time.Time, award *Award) (*AwardResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := reviewSplit(ctx, tx, split.ID, PBSubmissionAccepted, reviewerDiscordID, reviewedAt); err != nil {
		return nil, err
	}
	result := &AwardResult{}
	if award != nil {
		if result, err = payAward(ctx, tx, split.GuildID, award); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit split approval: %w", err)
	}
	return result, nil
}

// RejectSplit rejects a pending split, or returns ErrPBSubmissionNotPending.
func (s *SQLiteStore) RejectSplit(ctx context.Context, splitID int64, reviewerDiscordID string, reviewedAt time.Time) error {
	return reviewSplit(ctx, s.db, splitID, PBSubmissionRejected, reviewerDiscordID, reviewedAt)
}

func reviewSplit(ctx context.Context, db interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, splitID int64, status PBSubmissionStatus, reviewerDiscordID string, reviewedAt time.Time) error {
	res, err := db.ExecContext(ctx, `UPDATE drop_splits SET status = ?, reviewed_by_discord_id = ?, reviewed_at = ? WHERE id = ? AND status = ?`,
		status, reviewerDiscordID, reviewedAt, splitID, PBSubmissionPending)
	if err != nil {
		return fmt.Errorf("review split %d: %w", splitID, err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return ErrPBSubmissionNotPending
	}
	return nil
}
