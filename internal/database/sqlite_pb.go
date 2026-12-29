package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ActivePBCategories returns the active PB categories in display order.
func (s *SQLiteStore) ActivePBCategories(ctx context.Context) ([]*PBCategory, error) {
	query := `
		SELECT id, slug, display_name, group_name, group_order, display_order, is_active, embed_image_url
		FROM pb_categories
		WHERE is_active = 1
		ORDER BY group_order ASC, display_order ASC, id ASC`

	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query active pb categories: %w", err)
	}
	defer rows.Close()

	var categories []*PBCategory
	for rows.Next() {
		var category PBCategory
		if err := rows.Scan(
			&category.ID,
			&category.Slug,
			&category.DisplayName,
			&category.GroupName,
			&category.GroupOrder,
			&category.DisplayOrder,
			&category.IsActive,
			&category.EmbedImageURL,
		); err != nil {
			return nil, fmt.Errorf("scan pb category: %w", err)
		}
		categories = append(categories, &category)
	}
	return categories, rows.Err()
}

// PBCategoryBySlug returns the PB category with the given slug.
func (s *SQLiteStore) PBCategoryBySlug(ctx context.Context, slug string) (*PBCategory, error) {
	query := `
		SELECT id, slug, display_name, group_name, group_order, display_order, is_active, embed_image_url
		FROM pb_categories
		WHERE slug = ?`

	var category PBCategory
	if err := s.db.QueryRowContext(ctx, query, slug).Scan(
		&category.ID,
		&category.Slug,
		&category.DisplayName,
		&category.GroupName,
		&category.GroupOrder,
		&category.DisplayOrder,
		&category.IsActive,
		&category.EmbedImageURL,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("pb category: %w", ErrNotFound)
		}
		return nil, fmt.Errorf("load pb category: %w", err)
	}
	return &category, nil
}

// CreatePBSubmission inserts a submission with its teammates and sets its ID.
func (s *SQLiteStore) CreatePBSubmission(ctx context.Context, submission *PBSubmission) error {
	query := `
		INSERT INTO pb_submissions (
			guild_id, category_slug, discord_user_id, display_name, leaderboard_display_name,
			time_text, time_centiseconds, proof_url, proof_message_id, status,
			reviewed_by_discord_id, reviewed_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	var timeText any
	if submission.TimeText != nil {
		timeText = *submission.TimeText
	}
	var timeCentiseconds any
	if submission.TimeCentiseconds != nil {
		timeCentiseconds = *submission.TimeCentiseconds
	}
	var proofMessageID any
	if submission.ProofMessageID != nil {
		proofMessageID = *submission.ProofMessageID
	}
	var reviewedBy any
	if submission.ReviewedByDiscordID != nil {
		reviewedBy = *submission.ReviewedByDiscordID
	}
	var reviewedAt any
	if submission.ReviewedAt != nil {
		reviewedAt = *submission.ReviewedAt
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pb submission transaction: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(
		ctx,
		query,
		submission.GuildID,
		submission.CategorySlug,
		submission.DiscordUserID,
		submission.DisplayName,
		submission.LeaderboardDisplayName,
		timeText,
		timeCentiseconds,
		submission.ProofURL,
		proofMessageID,
		submission.Status,
		reviewedBy,
		reviewedAt,
		submission.CreatedAt,
		submission.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create pb submission: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("read pb submission id: %w", err)
	}
	if err := pbTeammates.save(ctx, tx, id, submission.Teammates); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit pb submission: %w", err)
	}
	submission.ID = id
	return nil
}

// UpdatePBSubmissionProofMessageID sets the proof-queue message for a submission.
func (s *SQLiteStore) UpdatePBSubmissionProofMessageID(ctx context.Context, submissionID int64, messageID string, updatedAt time.Time) error {
	query := `
		UPDATE pb_submissions
		SET proof_message_id = ?, updated_at = ?
		WHERE id = ?`
	if _, err := s.db.ExecContext(ctx, query, messageID, updatedAt, submissionID); err != nil {
		return fmt.Errorf("update pb proof message id: %w", err)
	}
	return nil
}

const pbSubmissionByMessageQuery = `
	SELECT
		id, guild_id, category_slug, discord_user_id, display_name, leaderboard_display_name,
		time_text, time_centiseconds, proof_url, proof_message_id, status,
		reviewed_by_discord_id, reviewed_at, created_at, updated_at
	FROM pb_submissions
	WHERE guild_id = ? AND proof_message_id = ? `

// PBSubmissionByProofMessageID returns the submission that a proof-queue message
// is about, also if it is reviewed.
func (s *SQLiteStore) PBSubmissionByProofMessageID(ctx context.Context, guildID, proofMessageID string) (*PBSubmission, error) {
	return s.getPBSubmissionWithArgs(ctx, pbSubmissionByMessageQuery, guildID, proofMessageID)
}

// PendingPBSubmissionByProofMessageID returns the pending submission shown by a proof-queue message.
func (s *SQLiteStore) PendingPBSubmissionByProofMessageID(ctx context.Context, guildID, proofMessageID string) (*PBSubmission, error) {
	return s.getPBSubmissionWithArgs(ctx, pbSubmissionByMessageQuery+`AND status = ?`, guildID, proofMessageID, PBSubmissionPending)
}

// PendingPBSubmissions returns a guild's submissions that wait for review in the
// proof queue, oldest first.
func (s *SQLiteStore) PendingPBSubmissions(ctx context.Context, guildID string) ([]*PBSubmission, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, category_slug, display_name, proof_message_id, created_at FROM pb_submissions
		WHERE guild_id = ? AND status = ? AND proof_message_id IS NOT NULL ORDER BY created_at, id`, guildID, PBSubmissionPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var submissions []*PBSubmission
	for rows.Next() {
		p := PBSubmission{GuildID: guildID, Status: PBSubmissionPending}
		if err := rows.Scan(&p.ID, &p.CategorySlug, &p.DisplayName, &p.ProofMessageID, &p.CreatedAt); err != nil {
			return nil, err
		}
		submissions = append(submissions, &p)
	}
	return submissions, rows.Err()
}

// RejectPBSubmission marks a pending submission rejected. It returns
// ErrPBSubmissionNotPending if the submission was already reviewed.
func (s *SQLiteStore) RejectPBSubmission(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time) error {
	return s.updatePBSubmissionStatus(ctx, submissionID, PBSubmissionRejected, reviewerDiscordID, reviewedAt)
}

func (s *SQLiteStore) updatePBSubmissionStatus(ctx context.Context, submissionID int64, status PBSubmissionStatus, reviewerDiscordID string, reviewedAt time.Time) error {
	query := `
		UPDATE pb_submissions
		SET status = ?, reviewed_by_discord_id = ?, reviewed_at = ?, updated_at = ?
		WHERE id = ? AND status = ?`
	res, err := s.db.ExecContext(
		ctx,
		query,
		status,
		reviewerDiscordID,
		reviewedAt,
		reviewedAt,
		submissionID,
		PBSubmissionPending,
	)
	if err != nil {
		return fmt.Errorf("update pb submission status: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("read pb submission update rows: %w", err)
	}
	if rows == 0 {
		return ErrPBSubmissionNotPending
	}
	return nil
}

// UpsertPBRecordIfBetter saves record if the user has no record for the
// category yet, or if record is strictly faster than the stored one. It
// reports whether the stored record changed.
func (s *SQLiteStore) UpsertPBRecordIfBetter(ctx context.Context, record *PBRecord) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin pb record transaction: %w", err)
	}
	defer tx.Rollback()

	improved, err := upsertPBRecordIfBetterTx(ctx, tx, record)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit pb record: %w", err)
	}
	return improved, nil
}

// ApprovePBSubmissionWithRecord marks a pending submission as accepted and
// saves record as the user's new PB in a single transaction, so the two can
// never disagree. awardFor gets the PBs of the category after that, and what it
// returns is paid in the same transaction; nil pays nothing. If record is not
// faster than the stored PB, nothing is written, the submission stays pending
// (it can still be rejected), and an error wrapping ErrPBRecordNotImproved is
// returned. If the submission is no longer pending, ErrPBSubmissionNotPending
// is returned.
func (s *SQLiteStore) ApprovePBSubmissionWithRecord(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time, record *PBRecord, awardFor func(board []*PBRecord) *Award) (*AwardResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin pb approval transaction: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		UPDATE pb_submissions
		SET status = ?, reviewed_by_discord_id = ?, reviewed_at = ?, updated_at = ?
		WHERE id = ? AND status = ?`,
		PBSubmissionAccepted, reviewerDiscordID, reviewedAt, reviewedAt,
		submissionID, PBSubmissionPending,
	)
	if err != nil {
		return nil, fmt.Errorf("approve pb submission: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("read pb approval rows: %w", err)
	}
	if rows == 0 {
		return nil, ErrPBSubmissionNotPending
	}

	improved, err := upsertPBRecordIfBetterTx(ctx, tx, record)
	if err != nil {
		return nil, err
	}
	if !improved {
		return nil, fmt.Errorf("pb submission %d: %w", submissionID, ErrPBRecordNotImproved)
	}

	board, err := pbRecordsByCategory(ctx, tx, record.GuildID, record.CategorySlug)
	if err != nil {
		return nil, err
	}
	result := &AwardResult{}
	if award := awardFor(board); award != nil {
		if result, err = payAward(ctx, tx, record.GuildID, award); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit pb approval: %w", err)
	}
	return result, nil
}

// upsertPBRecordIfBetterTx is UpsertPBRecordIfBetter inside a caller-owned
// transaction. It never commits or rolls back tx.
func upsertPBRecordIfBetterTx(ctx context.Context, tx *sql.Tx, record *PBRecord) (bool, error) {
	var existingID int64
	var existingTimeCS int64
	query := `
		SELECT id, time_centiseconds
		FROM pb_records
		WHERE guild_id = ? AND category_slug = ? AND discord_user_id = ?`
	err := tx.QueryRowContext(ctx, query, record.GuildID, record.CategorySlug, record.DiscordUserID).
		Scan(&existingID, &existingTimeCS)
	if errors.Is(err, sql.ErrNoRows) {
		insertQuery := `
			INSERT INTO pb_records (
				guild_id, category_slug, discord_user_id, display_name,
				time_text, time_centiseconds, proof_submission_id, proof_url, updated_at, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		if _, err := tx.ExecContext(
			ctx,
			insertQuery,
			record.GuildID,
			record.CategorySlug,
			record.DiscordUserID,
			record.DisplayName,
			record.TimeText,
			record.TimeCentiseconds,
			record.ProofSubmissionID,
			record.ProofURL,
			record.UpdatedAt,
			record.CreatedAt,
		); err != nil {
			return false, fmt.Errorf("insert pb record: %w", err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("query existing pb record: %w", err)
	}

	if existingTimeCS <= record.TimeCentiseconds {
		return false, nil
	}

	updateQuery := `
		UPDATE pb_records
		SET display_name = ?, time_text = ?, time_centiseconds = ?,
			proof_submission_id = ?, proof_url = ?, updated_at = ?
		WHERE id = ?`
	if _, err := tx.ExecContext(
		ctx,
		updateQuery,
		record.DisplayName,
		record.TimeText,
		record.TimeCentiseconds,
		record.ProofSubmissionID,
		record.ProofURL,
		record.UpdatedAt,
		existingID,
	); err != nil {
		return false, fmt.Errorf("update pb record: %w", err)
	}
	return true, nil
}

// UpdatePBSubmissionProofURL replaces a submission's proof link, e.g. with
// the durable R2 copy of the image.
func (s *SQLiteStore) UpdatePBSubmissionProofURL(ctx context.Context, submissionID int64, proofURL string, updatedAt time.Time) error {
	query := `
		UPDATE pb_submissions
		SET proof_url = ?, updated_at = ?
		WHERE id = ?`
	if _, err := s.db.ExecContext(ctx, query, proofURL, updatedAt, submissionID); err != nil {
		return fmt.Errorf("update pb proof url: %w", err)
	}
	return nil
}

// PBRecordByUserAndCategory returns a user's PB in a category, or ErrPBRecordNotFound.
func (s *SQLiteStore) PBRecordByUserAndCategory(ctx context.Context, guildID, categorySlug, discordUserID string) (*PBRecord, error) {
	query := `
		SELECT
			id, guild_id, category_slug, discord_user_id, display_name,
			time_text, time_centiseconds, proof_submission_id, proof_url, updated_at, created_at
		FROM pb_records
		WHERE guild_id = ? AND category_slug = ? AND discord_user_id = ?`

	var record PBRecord
	err := s.db.QueryRowContext(ctx, query, guildID, categorySlug, discordUserID).Scan(
		&record.ID,
		&record.GuildID,
		&record.CategorySlug,
		&record.DiscordUserID,
		&record.DisplayName,
		&record.TimeText,
		&record.TimeCentiseconds,
		&record.ProofSubmissionID,
		&record.ProofURL,
		&record.UpdatedAt,
		&record.CreatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, ErrPBRecordNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("query pb record: %w", err)
	}
	return &record, nil
}

// PBRecordsByCategory returns a category's PBs in a guild, fastest first.
func (s *SQLiteStore) PBRecordsByCategory(ctx context.Context, guildID, categorySlug string) ([]*PBRecord, error) {
	return pbRecordsByCategory(ctx, s.db, guildID, categorySlug)
}

func pbRecordsByCategory(ctx context.Context, q rowsQuerier, guildID, categorySlug string) ([]*PBRecord, error) {
	query := `
		SELECT
			id, guild_id, category_slug, discord_user_id, display_name,
			time_text, time_centiseconds, proof_submission_id, proof_url, updated_at, created_at
		FROM pb_records
		WHERE guild_id = ? AND category_slug = ?
		ORDER BY time_centiseconds ASC, updated_at ASC`
	rows, err := q.QueryContext(ctx, query, guildID, categorySlug)
	if err != nil {
		return nil, fmt.Errorf("query pb records: %w", err)
	}
	defer rows.Close()

	var records []*PBRecord
	for rows.Next() {
		var record PBRecord
		if err := rows.Scan(
			&record.ID,
			&record.GuildID,
			&record.CategorySlug,
			&record.DiscordUserID,
			&record.DisplayName,
			&record.TimeText,
			&record.TimeCentiseconds,
			&record.ProofSubmissionID,
			&record.ProofURL,
			&record.UpdatedAt,
			&record.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan pb record: %w", err)
		}
		records = append(records, &record)
	}
	return records, rows.Err()
}

// PBGroupBundleMessage returns the message that shows a leaderboard group.
func (s *SQLiteStore) PBGroupBundleMessage(ctx context.Context, guildID, groupName string) (*PBLeaderboardMessage, error) {
	query := `
		SELECT guild_id, group_name, channel_id, message_id, updated_at
		FROM pb_group_bundle_messages
		WHERE guild_id = ? AND group_name = ?`

	var message PBLeaderboardMessage
	if err := s.db.QueryRowContext(ctx, query, guildID, groupName).Scan(
		&message.GuildID,
		&message.GroupName,
		&message.ChannelID,
		&message.MessageID,
		&message.UpdatedAt,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("pb group bundle message: %w", ErrNotFound)
		}
		return nil, fmt.Errorf("load pb group bundle message: %w", err)
	}
	return &message, nil
}

// UpsertPBGroupBundleMessage saves the message that shows a leaderboard group.
func (s *SQLiteStore) UpsertPBGroupBundleMessage(ctx context.Context, message *PBLeaderboardMessage) error {
	query := `
		INSERT INTO pb_group_bundle_messages (guild_id, group_name, channel_id, message_id, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(guild_id, group_name) DO UPDATE SET
			channel_id = excluded.channel_id,
			message_id = excluded.message_id,
			updated_at = excluded.updated_at`
	if _, err := s.db.ExecContext(
		ctx,
		query,
		message.GuildID,
		message.GroupName,
		message.ChannelID,
		message.MessageID,
		message.UpdatedAt,
	); err != nil {
		return fmt.Errorf("upsert pb group bundle message: %w", err)
	}
	return nil
}

// ListPBGroupBundleMessagesByGuild returns a guild's leaderboard group messages.
func (s *SQLiteStore) ListPBGroupBundleMessagesByGuild(ctx context.Context, guildID string) ([]*PBLeaderboardMessage, error) {
	query := `
		SELECT guild_id, group_name, channel_id, message_id, updated_at
		FROM pb_group_bundle_messages
		WHERE guild_id = ?
		ORDER BY group_name ASC`
	rows, err := s.db.QueryContext(ctx, query, guildID)
	if err != nil {
		return nil, fmt.Errorf("list pb group bundle messages: %w", err)
	}
	defer rows.Close()

	var messages []*PBLeaderboardMessage
	for rows.Next() {
		var message PBLeaderboardMessage
		if err := rows.Scan(
			&message.GuildID,
			&message.GroupName,
			&message.ChannelID,
			&message.MessageID,
			&message.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan pb group bundle message: %w", err)
		}
		messages = append(messages, &message)
	}
	return messages, rows.Err()
}

// DeletePBGroupBundleMessagesByGuild forgets a guild's leaderboard group messages.
func (s *SQLiteStore) DeletePBGroupBundleMessagesByGuild(ctx context.Context, guildID string) error {
	query := `DELETE FROM pb_group_bundle_messages WHERE guild_id = ?`
	if _, err := s.db.ExecContext(ctx, query, guildID); err != nil {
		return fmt.Errorf("delete pb group bundle messages: %w", err)
	}
	return nil
}

func (s *SQLiteStore) getPBSubmissionWithArgs(ctx context.Context, query string, args ...any) (*PBSubmission, error) {
	var submission PBSubmission
	var timeText sql.NullString
	var timeCentiseconds sql.NullInt64
	var proofMessageID sql.NullString
	var reviewedBy sql.NullString
	var reviewedAt sql.NullTime

	err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&submission.ID,
		&submission.GuildID,
		&submission.CategorySlug,
		&submission.DiscordUserID,
		&submission.DisplayName,
		&submission.LeaderboardDisplayName,
		&timeText,
		&timeCentiseconds,
		&submission.ProofURL,
		&proofMessageID,
		&submission.Status,
		&reviewedBy,
		&reviewedAt,
		&submission.CreatedAt,
		&submission.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("pb submission: %w", ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("query pb submission: %w", err)
	}

	if timeText.Valid {
		t := timeText.String
		submission.TimeText = &t
	}
	if timeCentiseconds.Valid {
		t := timeCentiseconds.Int64
		submission.TimeCentiseconds = &t
	}
	if proofMessageID.Valid {
		t := proofMessageID.String
		submission.ProofMessageID = &t
	}
	if reviewedBy.Valid {
		t := reviewedBy.String
		submission.ReviewedByDiscordID = &t
	}
	if reviewedAt.Valid {
		t := reviewedAt.Time
		submission.ReviewedAt = &t
	}
	if submission.Teammates, err = pbTeammates.load(ctx, s.db, submission.ID); err != nil {
		return nil, err
	}
	return &submission, nil
}
