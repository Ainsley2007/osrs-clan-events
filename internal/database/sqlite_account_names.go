package database

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
)

// AccountKey is the same for two names that the game does not tell apart. The
// queries below compare rsnKey with it.
func AccountKey(rsn string) string {
	return strings.NewReplacer("-", " ", "_", " ").Replace(strings.ToLower(rsn))
}

const rsnKey = `REPLACE(REPLACE(LOWER(rsn), '-', ' '), '_', ' ')`

// AccountClaim is a name that a member wants for an account in a guild.
type AccountClaim struct {
	GuildID       string
	DiscordUserID string
	RSN           string
	StartValues   map[int64]int64 // what the hiscores say now, by event ID
	// OwnersGone are the owners of this name who left the server. They lose it.
	OwnersGone []string
	// StartAgain is for a rename to another account: what the old one did in the
	// running events does not count for it.
	StartAgain bool
}

// ClaimResult tells what happened to an AccountClaim.
type ClaimResult struct {
	Status  ClaimStatus
	Account *Account // with ClaimDone, as it is now
	OwnerID string   // with ClaimTaken
}

// ClaimStatus is what happened to an AccountClaim.
type ClaimStatus int

const (
	ClaimDone  ClaimStatus = iota
	ClaimOwn               // the member has an account with this name already
	ClaimTaken             // another member has it
	ClaimFull              // the member has the most accounts already
	ClaimGone              // the account to rename is gone or has another name
)

// AddAccount gives a member an account with a name that nobody else has. If the
// member has it already, but switched off, it is switched on.
func (s *SQLiteStore) AddAccount(ctx context.Context, claim AccountClaim, most int) (ClaimResult, error) {
	return s.claim(ctx, claim, func(tx *sql.Tx, own *Account) (ClaimResult, error) {
		if own != nil {
			if own.IsActive {
				return ClaimResult{Status: ClaimOwn}, nil
			}
			if _, err := tx.ExecContext(ctx, `UPDATE accounts SET is_active = 1 WHERE id = ?`, own.ID); err != nil {
				return ClaimResult{}, err
			}
			return ClaimResult{Status: ClaimOwn}, saveValues(ctx, tx, own.ID, claim.StartValues)
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE discord_user_id = ?`, claim.DiscordUserID).Scan(&count); err != nil {
			return ClaimResult{}, err
		}
		if count >= most {
			return ClaimResult{Status: ClaimFull}, nil
		}
		account := &Account{RSN: claim.RSN, DiscordUserID: claim.DiscordUserID, IsActive: true}
		res, err := tx.ExecContext(ctx, `INSERT INTO accounts (rsn, discord_user_id, error_count, is_active) VALUES (?, ?, 0, 1)`, account.RSN, account.DiscordUserID)
		if err != nil {
			return ClaimResult{}, err
		}
		if account.ID, err = res.LastInsertId(); err != nil {
			return ClaimResult{}, err
		}
		return ClaimResult{Account: account}, saveValues(ctx, tx, account.ID, claim.StartValues)
	})
}

// RenameAccount changes the name of the account with an ID, if it still has the
// name from. It keeps what the account did this week, unless the claim says to
// start again, and forgets that the old name was missing on the hiscores.
func (s *SQLiteStore) RenameAccount(ctx context.Context, id int64, from string, claim AccountClaim, now time.Time) (ClaimResult, error) {
	return s.claim(ctx, claim, func(tx *sql.Tx, own *Account) (ClaimResult, error) {
		if own != nil && own.ID != id {
			return ClaimResult{Status: ClaimOwn}, nil
		}
		res, err := tx.ExecContext(ctx, `UPDATE accounts SET rsn = ?, is_active = 1 WHERE id = ? AND rsn = ? AND discord_user_id = ?`, claim.RSN, id, from, claim.DiscordUserID)
		if err != nil {
			return ClaimResult{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return ClaimResult{Status: ClaimGone}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE missing_account_notifications SET resolved_at = ? WHERE account_id = ? AND resolved_at IS NULL`, now, id); err != nil {
			return ClaimResult{}, err
		}
		if claim.StartAgain {
			if _, err := tx.ExecContext(ctx, `DELETE FROM snapshots WHERE account_id = ? AND event_id IN (SELECT id FROM events WHERE is_active = 1)`, id); err != nil {
				return ClaimResult{}, fmt.Errorf("delete snapshots: %w", err)
			}
		}
		account := &Account{ID: id, RSN: claim.RSN, DiscordUserID: claim.DiscordUserID, IsActive: true}
		return ClaimResult{Account: account}, saveValues(ctx, tx, id, claim.StartValues)
	})
}

// claim runs use when no other member has the name, with the account of the
// member that has it, if any. Of two claims at the same moment one waits.
func (s *SQLiteStore) claim(ctx context.Context, claim AccountClaim, use func(tx *sql.Tx, own *Account) (ClaimResult, error)) (ClaimResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ClaimResult{}, err
	}
	defer tx.Rollback()
	same, err := accountsWithName(ctx, tx, claim.RSN)
	if err != nil {
		return ClaimResult{}, err
	}
	var own *Account
	var free []*Account
	for _, account := range same {
		switch {
		case account.DiscordUserID == claim.DiscordUserID:
			own = account
		case slices.Contains(claim.OwnersGone, account.DiscordUserID):
			free = append(free, account)
		default:
			return ClaimResult{Status: ClaimTaken, OwnerID: account.DiscordUserID}, nil
		}
	}
	result, err := use(tx, own)
	if err != nil || result.Status != ClaimDone && result.Status != ClaimOwn {
		return ClaimResult{Status: result.Status}, err
	}
	if result.Status == ClaimDone {
		for _, account := range free {
			// The owner may be in another server of the bot, where the account counts.
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM accounts WHERE id = ? AND NOT EXISTS (
					SELECT 1 FROM participants WHERE discord_user_id = accounts.discord_user_id AND guild_id != ?)`, account.ID, claim.GuildID); err != nil {
				return ClaimResult{}, err
			}
		}
	}
	return result, tx.Commit()
}

// AccountsWithName returns the accounts of all members with a name that the game
// does not tell apart from rsn.
func (s *SQLiteStore) AccountsWithName(ctx context.Context, rsn string) ([]*Account, error) {
	return accountsWithName(ctx, s.db, rsn)
}

func accountsWithName(ctx context.Context, q rowsQuerier, rsn string) ([]*Account, error) {
	return queryAccounts(ctx, q, `SELECT id, rsn, discord_user_id, error_count, is_active FROM accounts WHERE `+rsnKey+` = ? ORDER BY id`, AccountKey(rsn))
}

// saveValues stores what the hiscores say about an account. In an event where it
// has no snapshot yet it starts with that.
func saveValues(ctx context.Context, tx *sql.Tx, accountID int64, values map[int64]int64) error {
	for eventID, value := range values {
		res, err := tx.ExecContext(ctx, `UPDATE snapshots SET current_value = ? WHERE event_id = ? AND account_id = ?`, value, eventID, accountID)
		if err != nil {
			return fmt.Errorf("update snapshot: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n > 0 {
			if err != nil {
				return err
			}
			continue
		}
		if err := insertSnapshot(ctx, tx, &Snapshot{EventID: eventID, AccountID: accountID, StartValue: value, CurrentValue: value}); err != nil {
			return fmt.Errorf("create snapshot: %w", err)
		}
	}
	return nil
}
