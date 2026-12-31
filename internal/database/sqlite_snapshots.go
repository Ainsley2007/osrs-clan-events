package database

import (
	"context"
	"database/sql"
	"fmt"
)

// CreateSnapshot inserts a snapshot and sets its ID. It does nothing if the
// account has one already or is gone: both can happen while its hiscores are
// looked up.
func (s *SQLiteStore) CreateSnapshot(ctx context.Context, snap *Snapshot) error {
	return insertSnapshotIf(ctx, s.db, snap, `EXISTS (SELECT 1 FROM accounts WHERE id = ?2) AND NOT EXISTS (SELECT 1 FROM snapshots WHERE event_id = ?1 AND account_id = ?2)`)
}

func insertSnapshot(ctx context.Context, db execer, snap *Snapshot) error {
	return insertSnapshotIf(ctx, db, snap, `TRUE`)
}

func insertSnapshotIf(ctx context.Context, db execer, snap *Snapshot, condition string) error {
	res, err := db.ExecContext(ctx, `
		INSERT INTO snapshots (event_id, account_id, start_value, current_value)
		SELECT ?1, ?2, ?3, ?4 WHERE `+condition, snap.EventID, snap.AccountID, snap.StartValue, snap.CurrentValue)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	snap.ID, err = res.LastInsertId()
	return err
}

// Snapshot returns an account's snapshot for an event.
func (s *SQLiteStore) Snapshot(ctx context.Context, eventID, accountID int64) (*Snapshot, error) {
	query := `SELECT id, event_id, account_id, start_value, current_value 
		FROM snapshots WHERE event_id = ? AND account_id = ?`

	var snap Snapshot
	err := s.db.QueryRowContext(ctx, query, eventID, accountID).Scan(
		&snap.ID, &snap.EventID, &snap.AccountID, &snap.StartValue, &snap.CurrentValue,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("snapshot: %w", ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

// SnapshotsByEvent returns an event's snapshots.
func (s *SQLiteStore) SnapshotsByEvent(ctx context.Context, eventID int64) ([]*Snapshot, error) {
	query := `SELECT id, event_id, account_id, start_value, current_value FROM snapshots WHERE event_id = ?`
	rows, err := s.db.QueryContext(ctx, query, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var snapshots []*Snapshot
	for rows.Next() {
		var snap Snapshot
		if err := rows.Scan(&snap.ID, &snap.EventID, &snap.AccountID, &snap.StartValue, &snap.CurrentValue); err != nil {
			return nil, err
		}
		snapshots = append(snapshots, &snap)
	}
	return snapshots, rows.Err()
}

// UpdateSnapshotCurrentValue sets a snapshot's latest value.
func (s *SQLiteStore) UpdateSnapshotCurrentValue(ctx context.Context, snapshotID int64, currentValue int64) error {
	query := `UPDATE snapshots SET current_value = ? WHERE id = ?`
	_, err := s.db.ExecContext(ctx, query, currentValue, snapshotID)
	return err
}

// SnapshotsWithAccounts returns an event's snapshots with their accounts. It
// leaves out members who are not in the server any more.
func (s *SQLiteStore) SnapshotsWithAccounts(ctx context.Context, eventID int64) ([]*SnapshotWithAccount, error) {
	query := `SELECT s.id, s.event_id, s.account_id, s.start_value, s.current_value,
		a.id, a.rsn, a.discord_user_id, a.error_count, a.is_active
		FROM snapshots s
		JOIN accounts a ON s.account_id = a.id
		JOIN events e ON e.id = s.event_id
		JOIN participants p ON p.guild_id = e.guild_id AND p.discord_user_id = a.discord_user_id
		WHERE s.event_id = ?`

	rows, err := s.db.QueryContext(ctx, query, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*SnapshotWithAccount
	for rows.Next() {
		var snap Snapshot
		var acc Account
		if err := rows.Scan(&snap.ID, &snap.EventID, &snap.AccountID, &snap.StartValue, &snap.CurrentValue, &acc.ID, &acc.RSN, &acc.DiscordUserID, &acc.ErrorCount, &acc.IsActive); err != nil {
			return nil, err
		}
		result = append(result, &SnapshotWithAccount{Snapshot: &snap, Account: &acc})
	}
	return result, rows.Err()
}
