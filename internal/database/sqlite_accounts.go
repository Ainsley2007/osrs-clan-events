package database

import (
	"context"
	"database/sql"
	"fmt"
)

// SaveAccount inserts the account and sets its ID, or updates it if it
// already has one.
func (s *SQLiteStore) SaveAccount(ctx context.Context, acc *Account) error {
	if acc.ID == 0 {
		query := `INSERT INTO accounts (rsn, discord_user_id, error_count, is_active) VALUES (?, ?, ?, ?)`
		res, err := s.db.ExecContext(ctx, query, acc.RSN, acc.DiscordUserID, acc.ErrorCount, acc.IsActive)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		acc.ID = id
		return nil
	}

	query := `UPDATE accounts SET rsn = ?, discord_user_id = ?, error_count = ?, is_active = ? WHERE id = ?`
	_, err := s.db.ExecContext(ctx, query, acc.RSN, acc.DiscordUserID, acc.ErrorCount, acc.IsActive, acc.ID)
	return err
}

// Account returns the account with the given ID.
func (s *SQLiteStore) Account(ctx context.Context, id int64) (*Account, error) {
	query := `SELECT id, rsn, discord_user_id, error_count, is_active FROM accounts WHERE id = ?`
	var acc Account
	err := s.db.QueryRowContext(ctx, query, id).Scan(
		&acc.ID, &acc.RSN, &acc.DiscordUserID, &acc.ErrorCount, &acc.IsActive,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("account: %w", ErrNotFound)
	}
	return &acc, err
}

// AccountsByDiscordID returns the accounts linked to a Discord user.
func (s *SQLiteStore) AccountsByDiscordID(ctx context.Context, discordUserID string) ([]*Account, error) {
	return queryAccounts(ctx, s.db, `SELECT id, rsn, discord_user_id, error_count, is_active FROM accounts WHERE discord_user_id = ? ORDER BY id`, discordUserID)
}

// AccountsByGuild returns the active accounts of a guild's participants.
func (s *SQLiteStore) AccountsByGuild(ctx context.Context, guildID string) ([]*Account, error) {
	return queryAccounts(ctx, s.db, `SELECT DISTINCT a.id, a.rsn, a.discord_user_id, a.error_count, a.is_active 
		FROM accounts a
		INNER JOIN participants p ON a.discord_user_id = p.discord_user_id
		WHERE p.guild_id = ? AND a.is_active = 1`, guildID)
}

func queryAccounts(ctx context.Context, q rowsQuerier, query string, args ...any) ([]*Account, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var accounts []*Account
	for rows.Next() {
		var acc Account
		if err := rows.Scan(&acc.ID, &acc.RSN, &acc.DiscordUserID, &acc.ErrorCount, &acc.IsActive); err != nil {
			return nil, err
		}
		accounts = append(accounts, &acc)
	}
	return accounts, rows.Err()
}

// RemoveAccount deletes an account with everything stored about it, if it still
// has this owner and this name.
func (s *SQLiteStore) RemoveAccount(ctx context.Context, id int64, discordUserID, rsn string) (removed bool, err error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM accounts WHERE id = ? AND discord_user_id = ? AND rsn = ?`, id, discordUserID, rsn)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
