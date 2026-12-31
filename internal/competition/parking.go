package competition

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"osrs-events/internal/database"
)

// Accounts that have been missing from the hiscores for a long time (usually
// renamed) are parked: the hourly snapshot update leaves them out instead of
// failing on them every hour. A parked account is still fetched once a day,
// and the existing missing-account flow resolves it when that succeeds. It
// is unparked as soon as its owner renames it.
//
// Parking reads the missing_account_notifications rows the scheduler already
// keeps, so it needs no extra state.
//
// An account still missing after deactivateAfter is deactivated: it is no
// longer fetched at all and its notification is resolved, so the Rollover
// Log stops listing it. Adding or renaming it reactivates it.
const (
	// parkAfter is how long an account must have been failing.
	parkAfter = 48 * time.Hour
	// parkedRecheck is how often a parked account is fetched anyway.
	parkedRecheck = 24 * time.Hour
	// maxParkedShare caps parking per guild. Mass "not found" responses
	// usually mean a hiscores outage, which the rollover checks must see
	// rather than have parked away.
	maxParkedShare = 0.5
	// deactivateAfter is how long an account must have been missing to be
	// deactivated.
	deactivateAfter = 28 * 24 * time.Hour
	// deactivateConfirmedWithin requires a recent "not found" as well, so an
	// old record is not acted on without fresh evidence.
	deactivateConfirmedWithin = 48 * time.Hour
)

// ParkedAccount is an account a snapshot update left out because it has not
// been on the hiscores since Since.
type ParkedAccount struct {
	AccountID int64
	RSN       string
	GuildID   string
	Since     time.Time
}

// accountWork is one account to fetch and the event snapshots its stats
// update.
type accountWork struct {
	account   *database.Account
	snapshots []snapData
}

// isParked reports whether an unresolved missing-account record keeps its
// account out of the fetch at now.
func isParked(n *database.MissingAccountNotification, now time.Time) bool {
	return now.Sub(n.FirstFailedAt) >= parkAfter && now.Sub(n.LastFailedAt) < parkedRecheck
}

// parkAccounts removes parked accounts from work and returns them. An
// account in several guilds is only parked if it is parked in all of them.
func (s *SnapshotService) parkAccounts(ctx context.Context, work map[int64]*accountWork, now time.Time) []ParkedAccount {
	accountsByGuild := make(map[string]map[int64]struct{})
	for id, w := range work {
		for _, sd := range w.snapshots {
			gid := sd.event.GuildID
			if accountsByGuild[gid] == nil {
				accountsByGuild[gid] = make(map[int64]struct{})
			}
			accountsByGuild[gid][id] = struct{}{}
		}
	}

	parked := make(map[string]map[int64]*database.MissingAccountNotification)
	for gid, ids := range accountsByGuild {
		notifications, err := s.store.UnresolvedMissingAccountNotificationsByGuild(ctx, gid)
		if err != nil {
			log.Printf("[Guild %s] Not parking any accounts: load missing-account records: %v", gid, err)
			continue
		}
		byAccount := make(map[int64]*database.MissingAccountNotification)
		for _, n := range notifications {
			w, ok := work[n.AccountID]
			if !ok || !strings.EqualFold(n.RSN, w.account.RSN) || !isParked(n, now) {
				continue
			}
			byAccount[n.AccountID] = n
		}
		if float64(len(byAccount)) > maxParkedShare*float64(len(ids)) {
			log.Printf("[Guild %s] Not parking any accounts: %d of %d would be parked, which looks like a hiscores outage", gid, len(byAccount), len(ids))
			continue
		}
		parked[gid] = byAccount
	}

	var out []ParkedAccount
	for id, w := range work {
		var found []ParkedAccount
		for gid := range guildsOf(w) {
			n, ok := parked[gid][id]
			if !ok {
				found = nil
				break
			}
			found = append(found, ParkedAccount{AccountID: id, RSN: w.account.RSN, GuildID: gid, Since: n.FirstFailedAt})
		}
		if len(found) > 0 {
			out = append(out, found...)
			delete(work, id)
		}
	}
	return out
}

func guildsOf(w *accountWork) map[string]struct{} {
	guilds := make(map[string]struct{})
	for _, sd := range w.snapshots {
		guilds[sd.event.GuildID] = struct{}{}
	}
	return guilds
}

// DeactivatedAccount is an account deactivated after being missing from the
// hiscores since Since.
type DeactivatedAccount struct {
	AccountID int64
	RSN       string
	GuildID   string
	Since     time.Time
}

// DeactivateLongMissingAccounts deactivates the guilds' accounts that have
// been missing from the hiscores for deactivateAfter, and resolves their
// missing-account notifications.
func (s *SnapshotService) DeactivateLongMissingAccounts(ctx context.Context, guildIDs []string, now time.Time) ([]DeactivatedAccount, error) {
	var out []DeactivatedAccount
	for _, gid := range guildIDs {
		notifications, err := s.store.UnresolvedMissingAccountNotificationsByGuild(ctx, gid)
		if err != nil {
			return out, fmt.Errorf("guild %s: load missing-account records: %w", gid, err)
		}
		for _, n := range notifications {
			if now.Sub(n.FirstFailedAt) < deactivateAfter || now.Sub(n.LastFailedAt) >= deactivateConfirmedWithin {
				continue
			}
			acc, err := s.store.Account(ctx, n.AccountID)
			if err != nil {
				return out, fmt.Errorf("guild %s: load account %d: %w", gid, n.AccountID, err)
			}
			if !strings.EqualFold(acc.RSN, n.RSN) {
				continue // renamed since; the record is about the old name
			}
			if acc.IsActive {
				acc.IsActive = false
				if err := s.store.SaveAccount(ctx, acc); err != nil {
					return out, fmt.Errorf("deactivate account %d: %w", acc.ID, err)
				}
			}
			if err := s.store.ResolveMissingAccountNotification(ctx, acc.ID, gid, now); err != nil {
				return out, fmt.Errorf("resolve missing-account record for account %d: %w", acc.ID, err)
			}
			out = append(out, DeactivatedAccount{AccountID: acc.ID, RSN: acc.RSN, GuildID: gid, Since: n.FirstFailedAt})
		}
	}
	return out, nil
}
