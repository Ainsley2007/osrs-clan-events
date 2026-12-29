package competition

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

// Hiscores fetches a player's stats; *osrs.Client implements it.
type Hiscores interface {
	PlayerStats(ctx context.Context, rsn string) (*osrs.PlayerStats, error)
}

// SnapshotService records accounts' KC and XP from the OSRS hiscores.
type SnapshotService struct {
	store    SnapshotStore
	hiscores Hiscores
	now      func() time.Time
}

// NewSnapshotService returns a SnapshotService.
func NewSnapshotService(store SnapshotStore, hiscores Hiscores) *SnapshotService {
	return &SnapshotService{
		store:    store,
		hiscores: hiscores,
		now:      clock.Now,
	}
}

// InitialSnapshotResult reports how creating an event's starting snapshots went.
type InitialSnapshotResult struct {
	SuccessCount int
	FailedRSNs   []string
	Duration     time.Duration
}

// CreateInitialSnapshots is CreateInitialSnapshotsWithResult returning only
// the number of accounts snapshotted.
func (s *SnapshotService) CreateInitialSnapshots(ctx context.Context, eventID int64, guildID, metricName string) (int, error) {
	result, err := s.CreateInitialSnapshotsWithResult(ctx, eventID, guildID, metricName)
	if err != nil {
		return 0, err
	}
	return result.SuccessCount, nil
}

// CreateInitialSnapshotsWithResult records the starting value of the metric
// for every account in the guild.
func (s *SnapshotService) CreateInitialSnapshotsWithResult(ctx context.Context, eventID int64, guildID, metricName string) (*InitialSnapshotResult, error) {
	startTime := time.Now()
	accounts, err := s.store.AccountsByGuild(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("get accounts: %w", err)
	}

	if len(accounts) == 0 {
		return nil, fmt.Errorf("no participants found")
	}

	event, err := s.store.Event(ctx, eventID)
	if err != nil {
		return nil, fmt.Errorf("get event: %w", err)
	}

	var failedRSNs []string
	successCount := 0

	for _, account := range accounts {
		stats, err := s.hiscores.PlayerStats(ctx, account.RSN)
		if err != nil {
			failedRSNs = append(failedRSNs, account.RSN)
			continue
		}

		value, err := s.extractMetricValueFromStats(stats, event)
		if err != nil {
			failedRSNs = append(failedRSNs, account.RSN)
			continue
		}

		snapshot := &database.Snapshot{
			EventID:      eventID,
			AccountID:    account.ID,
			StartValue:   value,
			CurrentValue: value,
		}

		if err := s.store.CreateSnapshot(ctx, snapshot); err != nil {
			failedRSNs = append(failedRSNs, account.RSN)
			continue
		}

		successCount++
	}

	log.Printf("OSRS API initial snapshots: %d ok, %d failed (%s)", successCount, len(failedRSNs), strings.Join(failedRSNs, ", "))

	return &InitialSnapshotResult{
		SuccessCount: successCount,
		FailedRSNs:   failedRSNs,
		Duration:     time.Since(startTime),
	}, nil
}

// CreateSnapshotsForAccount fetches an account's hiscores once and, for each
// event, updates its snapshot or creates one starting at the current value.
func (s *SnapshotService) CreateSnapshotsForAccount(ctx context.Context, events []*database.Event, account *database.Account) error {
	if len(events) == 0 {
		return nil
	}

	stats, err := s.hiscores.PlayerStats(ctx, account.RSN)
	if err != nil {
		return fmt.Errorf("fetch stats for %s: %w", account.RSN, err)
	}

	for _, event := range events {
		value, err := s.extractMetricValueFromStats(stats, event)
		if err != nil {
			return fmt.Errorf("extract metric for event %d: %w", event.ID, err)
		}

		existingSnapshot, err := s.store.Snapshot(ctx, event.ID, account.ID)
		if err == nil {
			if err := s.store.UpdateSnapshotCurrentValue(ctx, existingSnapshot.ID, value); err != nil {
				return fmt.Errorf("update snapshot for %s: %w", account.RSN, err)
			}
			continue
		}
		if !errors.Is(err, database.ErrNotFound) {
			return fmt.Errorf("load snapshot for %s, event %d: %w", account.RSN, event.ID, err)
		}

		snapshot := &database.Snapshot{
			EventID:      event.ID,
			AccountID:    account.ID,
			StartValue:   value,
			CurrentValue: value,
		}

		if err := s.store.CreateSnapshot(ctx, snapshot); err != nil {
			return fmt.Errorf("create snapshot for %s: %w", account.RSN, err)
		}
	}

	return nil
}

// FailedAccountUpdate is an account whose hiscores could not be fetched.
type FailedAccountUpdate struct {
	AccountID     int64
	DiscordUserID string
	RSN           string
	GuildID       string // guild the account/participant belongs to
	Error         error
}

// Reason summarizes why the update failed, for logs: "not on hiscores",
// "rate limited", "hiscores HTTP 503", or the error text.
func (f FailedAccountUpdate) Reason() string {
	var notFound *osrs.PlayerNotFoundError
	var rateLimited *osrs.RateLimitError
	var apiErr *osrs.APIError
	switch {
	case f.Error == nil:
		return "unknown"
	case errors.As(f.Error, &notFound):
		return "not on hiscores"
	case errors.As(f.Error, &rateLimited):
		return "rate limited"
	case errors.As(f.Error, &apiErr):
		return fmt.Sprintf("hiscores HTTP %d", apiErr.StatusCode)
	default:
		return f.Error.Error()
	}
}

// SuccessfulAccountUpdate is an account whose snapshot was refreshed.
type SuccessfulAccountUpdate struct {
	AccountID     int64
	DiscordUserID string
	RSN           string
	GuildID       string
}

// snapData pairs an event with an existing snapshot (or nil if a new snapshot should be created).
type snapData struct {
	snapshot *database.Snapshot // nil means create new entry
	event    *database.Event
}

// UpdateSnapshotsForEventsResult contains the result of updating snapshots with timing information.
// FetchedStats is populated so rollover can reuse the same stats for initial snapshots of new events (1 API call per account).
type UpdateSnapshotsForEventsResult struct {
	FailedUpdates   []FailedAccountUpdate
	SuccessfulPairs []SuccessfulAccountUpdate
	TotalAccounts   int // accounts fetched, not counting parked ones
	Duration        time.Duration
	FetchedStats    map[int64]*osrs.PlayerStats // key = account ID
	ParkedAccounts  []ParkedAccount             // left out, see parkAccounts
	LoadError       error                       // why events or accounts were skipped, if the database failed
}

// UpdateSnapshotsForEventsWithResult refreshes the snapshots of several
// events, fetching each account's hiscores once. Accounts in an event's
// guild that have no snapshot yet get one. On error the result is partial.
func (s *SnapshotService) UpdateSnapshotsForEventsWithResult(ctx context.Context, events []*database.Event) (*UpdateSnapshotsForEventsResult, error) {
	start := time.Now()
	result := &UpdateSnapshotsForEventsResult{}
	if len(events) == 0 {
		result.Duration = time.Since(start)
		return result, nil
	}

	work, loadErr := s.collectAccountWork(ctx, events)
	result.LoadError = loadErr
	err := s.fetchWork(ctx, work, result, s.applyStats)
	result.Duration = time.Since(start)
	return result, err
}

// FetchStatsForNewEvents fetches the hiscores of every account in the guild
// once, for events that are not saved yet. It writes nothing. An account
// without the metric of an event counts as failed.
func (s *SnapshotService) FetchStatsForNewEvents(ctx context.Context, guildID string, events []*database.Event) (*UpdateSnapshotsForEventsResult, error) {
	accounts, err := s.store.AccountsByGuild(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("get accounts: %w", err)
	}
	work := make(map[int64]*accountWork, len(accounts))
	for _, account := range accounts {
		w := &accountWork{account: account}
		for _, event := range events {
			w.snapshots = append(w.snapshots, snapData{event: event})
		}
		work[account.ID] = w
	}
	result := &UpdateSnapshotsForEventsResult{}
	err = s.fetchWork(ctx, work, result, func(_ context.Context, w *accountWork, stats *osrs.PlayerStats) ([]FailedAccountUpdate, error) {
		var failed []FailedAccountUpdate
		for _, sd := range w.snapshots {
			if _, err := s.extractMetricValueFromStats(stats, sd.event); err != nil {
				failed = append(failed, metricFailure(w, sd.event, err))
			}
		}
		return failed, nil
	})
	return result, err
}

// fetchWork fetches every account in work once, except parked ones, passes the
// stats to use and records everything in result. An error of use stops it.
func (s *SnapshotService) fetchWork(ctx context.Context, work map[int64]*accountWork, result *UpdateSnapshotsForEventsResult, use func(context.Context, *accountWork, *osrs.PlayerStats) ([]FailedAccountUpdate, error)) error {
	result.ParkedAccounts = s.parkAccounts(ctx, work, s.now().UTC())
	result.TotalAccounts = len(work)
	result.FetchedStats = make(map[int64]*osrs.PlayerStats, len(work))

	for accountID, w := range work {
		stats, err := s.hiscores.PlayerStats(ctx, w.account.RSN)
		if err != nil {
			result.FailedUpdates = append(result.FailedUpdates, failuresPerGuild(w, err)...)
			continue
		}
		result.FetchedStats[accountID] = stats
		result.SuccessfulPairs = append(result.SuccessfulPairs, successesPerGuild(w)...)

		failed, err := use(ctx, w, stats)
		result.FailedUpdates = append(result.FailedUpdates, failed...)
		if err != nil {
			return err
		}
	}

	s.logFetchSummary(result)
	return nil
}

// collectAccountWork lists every account to fetch for events: those with
// a snapshot in an event, and those in an event's guild without one yet.
// Snapshots or accounts that fail to load are logged and skipped; the error
// tells about those, except accounts that no longer exist.
func (s *SnapshotService) collectAccountWork(ctx context.Context, events []*database.Event) (map[int64]*accountWork, error) {
	var loadErr error
	work := make(map[int64]*accountWork)
	add := func(account *database.Account, sd snapData) {
		if work[account.ID] == nil {
			work[account.ID] = &accountWork{account: account}
		}
		work[account.ID].snapshots = append(work[account.ID].snapshots, sd)
	}

	for _, event := range events {
		snapshots, err := s.store.SnapshotsByEvent(ctx, event.ID)
		if err != nil {
			log.Printf("Failed to get snapshots for event %d: %v", event.ID, err)
			loadErr = errors.Join(loadErr, err)
			continue
		}
		hasSnapshot := make(map[int64]struct{}, len(snapshots))
		for _, snapshot := range snapshots {
			hasSnapshot[snapshot.AccountID] = struct{}{}
			account, err := s.accountFor(ctx, work, snapshot.AccountID)
			if err != nil {
				if !errors.Is(err, database.ErrNotFound) {
					loadErr = errors.Join(loadErr, err)
				}
				log.Printf("Skipping snapshot update for account %d in event %d: %v", snapshot.AccountID, event.ID, err)
				continue
			}
			add(account, snapData{snapshot: snapshot, event: event})
		}

		accounts, err := s.store.AccountsByGuild(ctx, event.GuildID)
		if err != nil {
			log.Printf("Failed to get accounts for guild %s (event %d): %v", event.GuildID, event.ID, err)
			loadErr = errors.Join(loadErr, err)
			continue
		}
		for _, account := range accounts {
			if _, ok := hasSnapshot[account.ID]; !ok {
				add(account, snapData{event: event}) // nil snapshot: create one
			}
		}
	}
	return work, loadErr
}

// accountFor returns the account with id, reusing one already in work.
func (s *SnapshotService) accountFor(ctx context.Context, work map[int64]*accountWork, id int64) (*database.Account, error) {
	if w, ok := work[id]; ok {
		return w.account, nil
	}
	account, err := s.store.Account(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load account %d: %w", id, err)
	}
	return account, nil
}

// failuresPerGuild reports a failed fetch once per guild the account is
// being updated for.
func failuresPerGuild(w *accountWork, err error) []FailedAccountUpdate {
	var out []FailedAccountUpdate
	for gid := range guildsOf(w) {
		out = append(out, FailedAccountUpdate{
			AccountID:     w.account.ID,
			DiscordUserID: w.account.DiscordUserID,
			RSN:           w.account.RSN,
			GuildID:       gid,
			Error:         err,
		})
	}
	return out
}

// successesPerGuild reports a successful fetch once per guild.
func successesPerGuild(w *accountWork) []SuccessfulAccountUpdate {
	var out []SuccessfulAccountUpdate
	for gid := range guildsOf(w) {
		out = append(out, SuccessfulAccountUpdate{
			AccountID:     w.account.ID,
			DiscordUserID: w.account.DiscordUserID,
			RSN:           w.account.RSN,
			GuildID:       gid,
		})
	}
	return out
}

// applyStats writes the account's metric values into its snapshots,
// creating missing ones. Metrics missing from stats are returned as
// failures; a store error stops the update.
func (s *SnapshotService) applyStats(ctx context.Context, w *accountWork, stats *osrs.PlayerStats) ([]FailedAccountUpdate, error) {
	var failed []FailedAccountUpdate
	for _, sd := range w.snapshots {
		value, err := s.extractMetricValueFromStats(stats, sd.event)
		if err != nil {
			failed = append(failed, metricFailure(w, sd.event, err))
			continue
		}
		if sd.snapshot != nil {
			if err := s.store.UpdateSnapshotCurrentValue(ctx, sd.snapshot.ID, value); err != nil {
				return failed, fmt.Errorf("update snapshot for account %d: %w", w.account.ID, err)
			}
			continue
		}
		snapshot := &database.Snapshot{
			EventID:      sd.event.ID,
			AccountID:    w.account.ID,
			StartValue:   value,
			CurrentValue: value,
		}
		if err := s.store.CreateSnapshot(ctx, snapshot); err != nil {
			return failed, fmt.Errorf("create snapshot for account %d, event %d: %w", w.account.ID, sd.event.ID, err)
		}
	}
	return failed, nil
}

func metricFailure(w *accountWork, event *database.Event, err error) FailedAccountUpdate {
	return FailedAccountUpdate{
		AccountID:     w.account.ID,
		DiscordUserID: w.account.DiscordUserID,
		RSN:           w.account.RSN,
		GuildID:       event.GuildID,
		Error:         fmt.Errorf("extract metric for event %d: %w", event.ID, err),
	}
}

// logFetchSummary logs fetch counts; names and reasons are logged per guild
// by the scheduler.
func (s *SnapshotService) logFetchSummary(result *UpdateSnapshotsForEventsResult) {
	failedAccounts := make(map[int64]struct{})
	for _, f := range result.FailedUpdates {
		failedAccounts[f.AccountID] = struct{}{}
	}
	log.Printf("OSRS API: %d fetches OK, %d failed, %d parked", result.TotalAccounts-len(failedAccounts), len(failedAccounts), countAccounts(result.ParkedAccounts))
}

func countAccounts(parked []ParkedAccount) int {
	ids := make(map[int64]struct{})
	for _, p := range parked {
		ids[p.AccountID] = struct{}{}
	}
	return len(ids)
}

// ValidateRolloverCommitReadiness checks that snapshot and account data needed for Rollover Commit
// is readable before any competition state changes.
func (s *SnapshotService) ValidateRolloverCommitReadiness(ctx context.Context, expiringEvents []*database.Event, guildID string) error {
	for _, event := range expiringEvents {
		if _, err := s.store.SnapshotsWithAccounts(ctx, event.ID); err != nil {
			return fmt.Errorf("event %d (%s): %w", event.ID, event.Type, err)
		}
	}
	if _, err := s.store.AccountsByGuild(ctx, guildID); err != nil {
		return fmt.Errorf("guild %s accounts: %w", guildID, err)
	}
	return nil
}

// CreateInitialSnapshotsForEventsFromStats creates initial snapshot rows for the given events using
// pre-fetched stats (e.g. from UpdateSnapshotsForEventsWithResult). No API calls are made.
// Used at rollover so the same fetch that updated final snapshots also seeds the new events.
func (s *SnapshotService) CreateInitialSnapshotsForEventsFromStats(ctx context.Context, events []*database.Event, statsByAccountID map[int64]*osrs.PlayerStats) error {
	for _, event := range events {
		snapshots, err := s.InitialSnapshots(ctx, event, statsByAccountID)
		if err != nil {
			return err
		}
		for _, snapshot := range snapshots {
			if err := s.store.CreateSnapshot(ctx, snapshot); err != nil {
				return fmt.Errorf("create snapshot for account %d, event %d: %w", snapshot.AccountID, event.ID, err)
			}
		}
	}
	return nil
}

// InitialSnapshots returns the snapshots a new event starts with, one for every
// account in its guild that has stats. It saves nothing.
func (s *SnapshotService) InitialSnapshots(ctx context.Context, event *database.Event, statsByAccountID map[int64]*osrs.PlayerStats) ([]*database.Snapshot, error) {
	accounts, err := s.store.AccountsByGuild(ctx, event.GuildID)
	if err != nil {
		return nil, fmt.Errorf("get accounts for guild %s: %w", event.GuildID, err)
	}
	var snapshots []*database.Snapshot
	var noStats, noMetric []string
	for _, account := range accounts {
		stats, ok := statsByAccountID[account.ID]
		if !ok {
			noStats = append(noStats, account.RSN)
			continue
		}
		value, err := s.extractMetricValueFromStats(stats, event)
		if err != nil {
			noMetric = append(noMetric, fmt.Sprintf("%s (%v)", account.RSN, err))
			continue
		}
		snapshots = append(snapshots, &database.Snapshot{EventID: event.ID, AccountID: account.ID, StartValue: value, CurrentValue: value})
	}
	log.Printf("[Guild %s] Initial snapshots for %s event %d (%s): %d", event.GuildID, event.Type, event.ID, event.MetricJSONID, len(snapshots))
	if len(noStats) > 0 {
		log.Printf("[Guild %s] No initial snapshot for %d accounts without fetched stats: %s", event.GuildID, len(noStats), strings.Join(noStats, ", "))
	}
	if len(noMetric) > 0 {
		log.Printf("[Guild %s] No initial snapshot for %d accounts missing the metric: %s", event.GuildID, len(noMetric), strings.Join(noMetric, ", "))
	}
	return snapshots, nil
}

// extractMetricValueFromStats extracts the metric value from already-fetched PlayerStats
func (s *SnapshotService) extractMetricValueFromStats(stats *osrs.PlayerStats, event *database.Event) (int64, error) {
	if event.Type == database.EventTypeSOTW {
		metricNameLower := strings.ToLower(event.MetricJSONID)
		for _, skill := range stats.Skills {
			if strings.ToLower(skill.Name) == metricNameLower {
				return int64(skill.XP), nil
			}
		}
		return 0, fmt.Errorf("skill %s not found", event.MetricJSONID)
	}

	if event.Type == database.EventTypeBOTW {
		var bossesToTrack []string
		if err := json.Unmarshal([]byte(event.BossesToTrack), &bossesToTrack); err != nil {
			return 0, fmt.Errorf("unmarshal bosses to track: %w", err)
		}

		var totalKC int64
		for _, bossName := range bossesToTrack {
			bossNameLower := strings.ToLower(bossName)
			for _, activity := range stats.Activities {
				if strings.ToLower(activity.Name) == bossNameLower {
					totalKC += int64(activity.Score)
					break
				}
			}
		}

		return totalKC, nil
	}

	return 0, fmt.Errorf("invalid event type: %s", event.Type)
}
