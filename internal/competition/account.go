package competition

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
	"osrs-events/internal/ranks"
)

const (
	// MaxAccounts is how many accounts a member can have.
	MaxAccounts = 25
	// MaxNameLength is the length of the longest name in the game.
	MaxNameLength = 12

	// lookupTime limits all lookups for one window, and oneLookupTime each of them.
	lookupTime    = 2 * time.Minute
	oneLookupTime = 20 * time.Second
)

// AccountStatus is an account of a member.
type AccountStatus struct {
	*database.Account
	Missing bool // the last check did not find it, or it is switched off
}

// NameProblem is why a name cannot be used for an account. The zero value means
// that it can.
type NameProblem int

const (
	NameNotFound NameProblem = iota + 1 // not on the hiscores, or not a name at all
	NameTaken                           // an account of somebody else
	NameOwn                             // an account of the member already
	NameNotChecked                      // only for a rename: the hiscores did not answer about the old name
)

// NameResult is what happened to a name that a member sent in.
type NameResult struct {
	Name      string
	Problem   NameProblem
	OwnerID   string            // with NameTaken
	Account   *database.Account // without a problem; nil if nothing changed
	Unchecked bool              // the hiscores did not answer
	// OtherAccount means that the old name is still on the hiscores, so that this
	// is not a new name of the same account.
	OtherAccount bool
}

// ErrAccountGone means that an account is removed or renamed in the meantime.
var ErrAccountGone = errors.New("the account is gone or has another name")

// AccountService links OSRS accounts to Discord users and keeps their
// event snapshots in step.
type AccountService struct {
	store     AccountStore
	snapshots *SnapshotService
	// hasLeft reports whether a member is certainly not in the server any more.
	hasLeft func(ctx context.Context, guildID, discordUserID string) bool
}

// NewAccountService returns an AccountService.
func NewAccountService(store AccountStore, snapshots *SnapshotService, hasLeft func(ctx context.Context, guildID, discordUserID string) bool) *AccountService {
	return &AccountService{store: store, snapshots: snapshots, hasLeft: hasLeft}
}

// Accounts returns the accounts of a member, the oldest first.
func (s *AccountService) Accounts(ctx context.Context, guildID, discordUserID string) ([]AccountStatus, error) {
	accounts, err := s.store.AccountsByDiscordID(ctx, discordUserID)
	if err != nil {
		return nil, fmt.Errorf("get accounts: %w", err)
	}
	if len(accounts) == 0 {
		return nil, nil
	}
	notifications, err := s.store.UnresolvedMissingAccountNotificationsByGuild(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("get missing accounts: %w", err)
	}
	statuses := make([]AccountStatus, 0, len(accounts))
	for _, account := range accounts {
		missing := !account.IsActive || slices.ContainsFunc(notifications, func(n *database.MissingAccountNotification) bool {
			return n.AccountID == account.ID && strings.EqualFold(n.RSN, account.RSN)
		})
		statuses = append(statuses, AccountStatus{account, missing})
	}
	return statuses, nil
}

// SplitNames takes apart what somebody typed: one name per line or between
// commas. Of names that the game does not tell apart only the first is in it.
func SplitNames(text string) []string {
	var names []string
	known := make(map[string]bool)
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' }) {
		name := cleanName(part)
		if key := database.AccountKey(name); name != "" && !known[key] {
			known[key] = true
			names = append(names, name)
		}
	}
	return names
}

func cleanName(name string) string { return strings.Join(strings.Fields(name), " ") }

// isName reports whether the game allows a name.
func isName(name string) bool {
	return name != "" && len(name) <= MaxNameLength && !strings.ContainsFunc(name, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune(" -_", r)
	})
}

// AddAccounts gives a member an account for every name that is on the hiscores,
// also when these do not answer, with a start value for the running events. It
// returns the names in the same order, and how many did not fit any more. A name
// that the member has already is not in the results.
func (s *AccountService) AddAccounts(ctx context.Context, guildID, discordUserID string, names []string) (results []NameResult, tooMany int, err error) {
	looking, cancel := context.WithTimeout(ctx, lookupTime)
	defer cancel()
	ctx = context.WithoutCancel(ctx)
	accounts, err := s.store.AccountsByDiscordID(ctx, discordUserID)
	if err != nil {
		return nil, 0, fmt.Errorf("get accounts: %w", err)
	}
	room := MaxAccounts - len(accounts)
	for _, name := range names {
		var own *database.Account
		if i := slices.IndexFunc(accounts, func(a *database.Account) bool {
			return database.AccountKey(a.RSN) == database.AccountKey(name)
		}); i >= 0 {
			if own = accounts[i]; own.IsActive {
				continue
			}
			name = own.RSN
		}
		if own == nil && !isName(name) {
			results = append(results, NameResult{Name: name, Problem: NameNotFound})
			continue
		}
		if own == nil && room <= 0 {
			tooMany++
			continue
		}
		result, status, err := s.add(ctx, looking, guildID, discordUserID, name)
		switch {
		case err != nil:
			return results, tooMany, err
		case status == database.ClaimFull:
			tooMany++
		case status == database.ClaimDone && result.Problem == 0:
			room--
			results = append(results, result)
		case result.Problem != 0:
			results = append(results, result)
		}
	}
	return results, tooMany, nil
}

// AddTestAccount adds an account with a name that the game does not allow.
func (s *AccountService) AddTestAccount(ctx context.Context, guildID, discordUserID, name string) error {
	if _, err := s.store.EnsureMember(ctx, guildID, discordUserID, ranks.For); err != nil {
		return fmt.Errorf("create participant: %w", err)
	}
	_, _, err := s.add(ctx, ctx, guildID, discordUserID, name)
	return err
}

func (s *AccountService) add(ctx, looking context.Context, guildID, discordUserID, name string) (NameResult, database.ClaimStatus, error) {
	claim, result, err := s.check(ctx, looking, guildID, discordUserID, name)
	if err != nil || result.Problem != 0 {
		return result, 0, err
	}
	claimed, err := s.store.AddAccount(ctx, claim, MaxAccounts)
	if err != nil {
		return result, 0, fmt.Errorf("add account %s: %w", name, err)
	}
	result.Account = claimed.Account
	if claimed.Status == database.ClaimTaken {
		result = NameResult{Name: name, Problem: NameTaken, OwnerID: claimed.OwnerID}
	}
	return result, claimed.Status, nil
}

// RenameAccount gives an account of a member another name and keeps what it did
// this week. If the old name is still on the hiscores it is another account, which
// starts at zero. If the new name has a problem, or the hiscores do not answer
// about the old one, nothing changes.
func (s *AccountService) RenameAccount(ctx context.Context, guildID, discordUserID string, accountID int64, from, to string) (NameResult, error) {
	looking, cancel := context.WithTimeout(ctx, lookupTime)
	defer cancel()
	ctx = context.WithoutCancel(ctx)
	to = cleanName(to)
	accounts, err := s.store.AccountsByDiscordID(ctx, discordUserID)
	if err != nil {
		return NameResult{}, fmt.Errorf("get accounts: %w", err)
	}
	if !slices.ContainsFunc(accounts, func(a *database.Account) bool { return a.ID == accountID && a.RSN == from }) {
		return NameResult{}, ErrAccountGone
	}
	if !isName(to) {
		return NameResult{Name: to, Problem: NameNotFound}, nil
	}
	if slices.ContainsFunc(accounts, func(a *database.Account) bool {
		return a.RSN == to || a.ID != accountID && database.AccountKey(a.RSN) == database.AccountKey(to)
	}) {
		return NameResult{Name: to, Problem: NameOwn}, nil
	}
	claim, result, err := s.check(ctx, looking, guildID, discordUserID, to)
	if err != nil || result.Problem != 0 {
		return result, err
	}
	if database.AccountKey(from) != database.AccountKey(to) {
		exists, err := s.isOnHiscores(looking, from)
		if err != nil {
			log.Printf("The hiscores did not answer about %s, so it is not renamed: %v", from, err)
			return NameResult{Name: to, Problem: NameNotChecked}, nil
		}
		claim.StartAgain, result.OtherAccount = exists, exists
	}
	claimed, err := s.store.RenameAccount(ctx, accountID, from, claim, clock.Now())
	if err != nil {
		return result, fmt.Errorf("rename account %d: %w", accountID, err)
	}
	switch claimed.Status {
	case database.ClaimGone:
		return NameResult{}, ErrAccountGone
	case database.ClaimTaken:
		return NameResult{Name: to, Problem: NameTaken, OwnerID: claimed.OwnerID}, nil
	case database.ClaimOwn:
		return NameResult{Name: to, Problem: NameOwn}, nil
	}
	result.Account = claimed.Account
	return result, nil
}

// check finds out whether a member may have a name, and looks it up if so.
func (s *AccountService) check(ctx, looking context.Context, guildID, discordUserID, name string) (database.AccountClaim, NameResult, error) {
	claim := database.AccountClaim{GuildID: guildID, DiscordUserID: discordUserID, RSN: name}
	result := NameResult{Name: name}
	same, err := s.store.AccountsWithName(ctx, name)
	if err != nil {
		return claim, result, fmt.Errorf("look for the owner of %s: %w", name, err)
	}
	for _, account := range same {
		if account.DiscordUserID == discordUserID {
			continue
		}
		if !s.hasLeft(ctx, guildID, account.DiscordUserID) {
			result.Problem, result.OwnerID = NameTaken, account.DiscordUserID
			return claim, result, nil
		}
		claim.OwnersGone = append(claim.OwnersGone, account.DiscordUserID)
	}

	one, cancel := context.WithTimeout(looking, oneLookupTime)
	defer cancel()
	stats, err := s.snapshots.hiscores.PlayerStats(one, name)
	var notFound *osrs.PlayerNotFoundError
	switch {
	case errors.As(err, &notFound):
		result.Problem = NameNotFound
		return claim, result, nil
	case err != nil:
		log.Printf("The hiscores did not answer about %s, so the next hourly check does it: %v", name, err)
		result.Unchecked = true
		return claim, result, nil
	}
	events, err := s.runningEvents(ctx, guildID)
	if err != nil {
		return claim, result, err
	}
	claim.StartValues = s.snapshots.startValues(events, stats)
	return claim, result, nil
}

func (s *AccountService) isOnHiscores(looking context.Context, name string) (bool, error) {
	ctx, cancel := context.WithTimeout(looking, oneLookupTime)
	defer cancel()
	_, err := s.snapshots.hiscores.PlayerStats(ctx, name)
	var notFound *osrs.PlayerNotFoundError
	if errors.As(err, &notFound) {
		return false, nil
	}
	return err == nil, err
}

// runningEvents returns the boss and the skill of this week, if they have started.
func (s *AccountService) runningEvents(ctx context.Context, guildID string) ([]*database.Event, error) {
	var running []*database.Event
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		event, err := s.store.ActiveEvent(ctx, guildID, eventType)
		if errors.Is(err, database.ErrNoActiveEvent) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("get active %s event: %w", eventType, err)
		}
		if !event.StartTime.After(clock.Now()) {
			running = append(running, event)
		}
	}
	return running, nil
}

// RemoveAccount deletes an account of a member with what it did this week.
func (s *AccountService) RemoveAccount(ctx context.Context, discordUserID string, accountID int64, name string) error {
	removed, err := s.store.RemoveAccount(ctx, accountID, discordUserID, name)
	if err != nil {
		return fmt.Errorf("remove account %d: %w", accountID, err)
	}
	if !removed {
		return ErrAccountGone
	}
	return nil
}
