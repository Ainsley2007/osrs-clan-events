package competition

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/ranks"
	"osrs-events/internal/usererr"
)

// ErrAccountNotFound is returned when a member has no account with a name.
var ErrAccountNotFound = errors.New("account not found")

const errNameEmpty = usererr.Error("the name is empty")

// LeaderboardRefresher redraws a guild's leaderboards after its accounts
// change. Package discord implements it.
type LeaderboardRefresher interface {
	RefreshLeaderboards(ctx context.Context, guildID string)
}

// AccountService links OSRS accounts to Discord users and keeps their
// event snapshots in step.
type AccountService struct {
	store              AccountStore
	snapshotService    *SnapshotService
	leaderboardService LeaderboardRefresher
}

// NewAccountService returns an AccountService.
func NewAccountService(store AccountStore, snapshotService *SnapshotService, leaderboardService LeaderboardRefresher) *AccountService {
	return &AccountService{
		store:              store,
		snapshotService:    snapshotService,
		leaderboardService: leaderboardService,
	}
}

// AddAccountResult indicates whether the account was new or the user joined this guild with an existing account.
type AddAccountResult struct {
	JoinedGuild bool // true if account already existed and user was added as participant to this guild
}

// AddAccount links rsn to a Discord user in a guild and snapshots it for
// any running events.
func (s *AccountService) AddAccount(ctx context.Context, discordUserID, guildID, rsn string) (*AddAccountResult, error) {
	rsn = strings.TrimSpace(rsn)
	if rsn == "" {
		return nil, errNameEmpty
	}

	existing, err := s.store.AccountByRSN(ctx, rsn, discordUserID)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		return nil, fmt.Errorf("look up account %s: %w", rsn, err)
	}

	// EnsureParticipant never overwrites an existing row, so a returning
	// member keeps their accumulated points.
	if err := s.store.EnsureParticipant(ctx, discordUserID, guildID); err != nil {
		return nil, fmt.Errorf("create participant: %w", err)
	}
	// From here on every other rank is a rank-up.
	if err := s.store.SettleNewMemberRank(ctx, guildID, discordUserID, ranks.For); err != nil {
		return nil, fmt.Errorf("save first rank: %w", err)
	}

	if existing != nil {
		if err := s.reactivate(ctx, existing); err != nil {
			return nil, err
		}
		if err := s.createSnapshotsForActiveEvents(ctx, existing, guildID); err != nil {
			log.Printf("Warning: failed to create snapshots for existing account %s in guild: %v", rsn, err)
		}
		return &AddAccountResult{JoinedGuild: true}, nil
	}

	account := &database.Account{
		RSN:           rsn,
		DiscordUserID: discordUserID,
		ErrorCount:    0,
		IsActive:      true,
	}

	if err := s.store.SaveAccount(ctx, account); err != nil {
		return nil, fmt.Errorf("add account: %w", err)
	}

	if err := s.createSnapshotsForActiveEvents(ctx, account, guildID); err != nil {
		log.Printf("Warning: failed to create snapshots for new account %s: %v", rsn, err)
	}

	return &AddAccountResult{JoinedGuild: false}, nil
}

func (s *AccountService) createSnapshotsForActiveEvents(ctx context.Context, account *database.Account, guildID string) error {
	botwEvent, err := s.store.ActiveEvent(ctx, guildID, database.EventTypeBOTW)
	if err != nil {
		if !isNoActiveEventErr(err) {
			return fmt.Errorf("get active BOTW event: %w", err)
		}
		botwEvent = nil
	}

	sotwEvent, err := s.store.ActiveEvent(ctx, guildID, database.EventTypeSOTW)
	if err != nil {
		if !isNoActiveEventErr(err) {
			return fmt.Errorf("get active SOTW event: %w", err)
		}
		sotwEvent = nil
	}

	now := clock.Now()
	var eventsToCreate []*database.Event

	if botwEvent != nil {
		eventStartUTC := botwEvent.StartTime.UTC()
		if eventStartUTC.Before(now) || eventStartUTC.Equal(now) {
			eventsToCreate = append(eventsToCreate, botwEvent)
		}
	}
	if sotwEvent != nil {
		eventStartUTC := sotwEvent.StartTime.UTC()
		if eventStartUTC.Before(now) || eventStartUTC.Equal(now) {
			eventsToCreate = append(eventsToCreate, sotwEvent)
		}
	}

	if len(eventsToCreate) == 0 {
		return nil
	}

	// Single combined log line per account
	var parts []string
	for _, e := range eventsToCreate {
		if e.Type == database.EventTypeBOTW {
			parts = append(parts, fmt.Sprintf("BOTW week %d", e.WeekNumber))
		} else {
			parts = append(parts, fmt.Sprintf("SOTW week %d", e.WeekNumber))
		}
	}
	log.Printf("Account %s: creating snapshots for %s", account.RSN, strings.Join(parts, ", "))

	if err := s.snapshotService.CreateSnapshotsForAccount(ctx, eventsToCreate, account); err != nil {
		return fmt.Errorf("create snapshots: %w", err)
	}

	return nil
}

// RemoveAccount unlinks rsn from a Discord user. It returns the name as it was stored.
func (s *AccountService) RemoveAccount(ctx context.Context, discordUserID, guildID, rsn string) (removed string, err error) {
	rsn = strings.TrimSpace(rsn)
	if rsn == "" {
		return "", errNameEmpty
	}

	account, err := s.store.AccountByRSN(ctx, rsn, discordUserID)
	if errors.Is(err, database.ErrNotFound) {
		return "", ErrAccountNotFound
	}
	if err != nil {
		return "", fmt.Errorf("look up account %s: %w", rsn, err)
	}

	if err := s.store.DeleteAccount(ctx, account.ID); err != nil {
		return "", fmt.Errorf("remove account: %w", err)
	}

	s.leaderboardService.RefreshLeaderboards(ctx, guildID)

	return account.RSN, nil
}

// RenameAccount changes a linked account's RSN and re-snapshots it. It returns
// both names as they are stored.
func (s *AccountService) RenameAccount(ctx context.Context, discordUserID, guildID, oldRSN, newRSN string) (from, to string, err error) {
	oldRSN = strings.TrimSpace(oldRSN)
	newRSN = strings.TrimSpace(newRSN)

	if oldRSN == "" || newRSN == "" {
		return "", "", errNameEmpty
	}

	account, err := s.store.AccountByRSN(ctx, oldRSN, discordUserID)
	if errors.Is(err, database.ErrNotFound) {
		return "", "", ErrAccountNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("look up account %s: %w", oldRSN, err)
	}

	if err := s.store.UpdateAccountRSN(ctx, account.ID, newRSN); err != nil {
		return "", "", fmt.Errorf("rename account: %w", err)
	}

	from = account.RSN
	account.RSN = newRSN
	if err := s.reactivate(ctx, account); err != nil {
		return "", "", err
	}

	if err := s.createSnapshotsForActiveEvents(ctx, account, guildID); err != nil {
		log.Printf("Warning: failed to create snapshots after rename: %v", err)
	}

	s.leaderboardService.RefreshLeaderboards(ctx, guildID)
	return from, newRSN, nil
}

// TrackedAccounts returns the accounts linked to a Discord user.
func (s *AccountService) TrackedAccounts(ctx context.Context, discordUserID string) ([]*database.Account, error) {
	accounts, err := s.store.AccountsByDiscordID(ctx, discordUserID)
	if err != nil {
		return nil, fmt.Errorf("get accounts: %w", err)
	}
	return accounts, nil
}

// ExitCompetition deletes all of a user's accounts and removes them as a
// participant in the guild.
func (s *AccountService) ExitCompetition(ctx context.Context, discordUserID, guildID string) error {
	accounts, err := s.store.AccountsByDiscordID(ctx, discordUserID)
	if err != nil {
		return fmt.Errorf("get accounts: %w", err)
	}

	for _, account := range accounts {
		if err := s.store.DeleteAccount(ctx, account.ID); err != nil {
			return fmt.Errorf("delete account: %w", err)
		}
	}

	if err := s.store.DeleteParticipant(ctx, discordUserID, guildID); err != nil {
		return fmt.Errorf("exit competition: %w", err)
	}

	s.leaderboardService.RefreshLeaderboards(ctx, guildID)

	return nil
}

// reactivate turns a deactivated account (see DeactivateLongMissingAccounts)
// back on when its owner adds or renames it.
func (s *AccountService) reactivate(ctx context.Context, account *database.Account) error {
	if account.IsActive {
		return nil
	}
	account.IsActive = true
	if err := s.store.SaveAccount(ctx, account); err != nil {
		return fmt.Errorf("reactivate account %s: %w", account.RSN, err)
	}
	log.Printf("Account %s reactivated", account.RSN)
	return nil
}

func isNoActiveEventErr(err error) bool {
	return errors.Is(err, database.ErrNoActiveEvent)
}
