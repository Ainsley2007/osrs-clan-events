package database

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ownerInServer leaves out the notifications of members who left the server.
const ownerInServer = `
	EXISTS (SELECT 1 FROM participants p
		WHERE p.guild_id = missing_account_notifications.guild_id AND p.discord_user_id = missing_account_notifications.discord_user_id)`

const stillNamed = `EXISTS (SELECT 1 FROM accounts WHERE id = ? AND rsn = ?)`

// UpsertMissingAccountNotificationFailure records a failed hiscore lookup,
// updating the account's open notification or creating one. If the account was
// renamed or removed during the lookup, it does nothing.
func (s *SQLiteStore) UpsertMissingAccountNotificationFailure(ctx context.Context, notification *MissingAccountNotification) error {
	updateQuery := `
		UPDATE missing_account_notifications
		SET last_failed_at = ?, rsn = ?, discord_user_id = ?
		WHERE account_id = ? AND guild_id = ? AND resolved_at IS NULL AND ` + stillNamed

	res, err := s.db.ExecContext(
		ctx,
		updateQuery,
		notification.LastFailedAt,
		notification.RSN,
		notification.DiscordUserID,
		notification.AccountID,
		notification.GuildID,
		notification.AccountID,
		notification.RSN,
	)
	if err != nil {
		return fmt.Errorf("update missing account notification: %w", err)
	}

	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("read update rows affected: %w", err)
	}
	if rows > 0 {
		return nil
	}

	insertQuery := `
		INSERT INTO missing_account_notifications (
			account_id, discord_user_id, guild_id, rsn, first_failed_at, last_failed_at
		) SELECT ?, ?, ?, ?, ?, ? WHERE ` + stillNamed

	_, err = s.db.ExecContext(
		ctx,
		insertQuery,
		notification.AccountID,
		notification.DiscordUserID,
		notification.GuildID,
		notification.RSN,
		notification.FirstFailedAt,
		notification.LastFailedAt,
		notification.AccountID,
		notification.RSN,
	)
	if err != nil {
		return fmt.Errorf("insert missing account notification: %w", err)
	}

	return nil
}

// PendingMissingAccountNotifications returns open notifications whose owner is
// in the server and has not been sent a DM yet.
func (s *SQLiteStore) PendingMissingAccountNotifications(ctx context.Context) ([]*MissingAccountNotification, error) {
	query := `
		SELECT id, account_id, discord_user_id, guild_id, rsn, first_failed_at, last_failed_at, dm_sent_at, resolved_at
		FROM missing_account_notifications
		WHERE resolved_at IS NULL AND dm_sent_at IS NULL AND ` + ownerInServer + `
		ORDER BY first_failed_at ASC`

	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query pending missing account notifications: %w", err)
	}
	defer rows.Close()

	var result []*MissingAccountNotification
	for rows.Next() {
		notification, err := scanMissingAccountNotification(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, notification)
	}

	return result, rows.Err()
}

// MarkMissingAccountNotificationDMSent records that the owner was sent a DM.
func (s *SQLiteStore) MarkMissingAccountNotificationDMSent(ctx context.Context, notificationID int64, sentAt time.Time) error {
	query := `
		UPDATE missing_account_notifications
		SET dm_sent_at = ?
		WHERE id = ?`
	if _, err := s.db.ExecContext(ctx, query, sentAt, notificationID); err != nil {
		return fmt.Errorf("mark missing account notification DM sent: %w", err)
	}
	return nil
}

// ResolveMissingAccountNotification closes a notification once the account is found again.
func (s *SQLiteStore) ResolveMissingAccountNotification(ctx context.Context, accountID int64, guildID string, resolvedAt time.Time) error {
	query := `
		UPDATE missing_account_notifications
		SET resolved_at = ?
		WHERE account_id = ? AND guild_id = ? AND resolved_at IS NULL`
	if _, err := s.db.ExecContext(ctx, query, resolvedAt, accountID, guildID); err != nil {
		return fmt.Errorf("resolve missing account notification: %w", err)
	}
	return nil
}

// UnresolvedMissingAccountNotificationsByGuild returns the open
// notifications of the members in a guild.
func (s *SQLiteStore) UnresolvedMissingAccountNotificationsByGuild(ctx context.Context, guildID string) ([]*MissingAccountNotification, error) {
	query := `
		SELECT id, account_id, discord_user_id, guild_id, rsn, first_failed_at, last_failed_at, dm_sent_at, resolved_at
		FROM missing_account_notifications
		WHERE guild_id = ? AND resolved_at IS NULL AND ` + ownerInServer + `
		ORDER BY last_failed_at DESC`

	rows, err := s.db.QueryContext(ctx, query, guildID)
	if err != nil {
		return nil, fmt.Errorf("query unresolved missing account notifications: %w", err)
	}
	defer rows.Close()

	var result []*MissingAccountNotification
	for rows.Next() {
		notification, err := scanMissingAccountNotification(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, notification)
	}

	return result, rows.Err()
}

func scanMissingAccountNotification(scanner interface {
	Scan(dest ...any) error
}) (*MissingAccountNotification, error) {
	var notification MissingAccountNotification
	var dmSentAt sql.NullTime
	var resolvedAt sql.NullTime

	if err := scanner.Scan(
		&notification.ID,
		&notification.AccountID,
		&notification.DiscordUserID,
		&notification.GuildID,
		&notification.RSN,
		&notification.FirstFailedAt,
		&notification.LastFailedAt,
		&dmSentAt,
		&resolvedAt,
	); err != nil {
		return nil, fmt.Errorf("scan missing account notification: %w", err)
	}

	if dmSentAt.Valid {
		t := dmSentAt.Time
		notification.DMSentAt = &t
	}
	if resolvedAt.Valid {
		t := resolvedAt.Time
		notification.ResolvedAt = &t
	}

	return &notification, nil
}
