package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

func (s *Scheduler) runHourlyUpdates(ctx context.Context) {
	ticker := s.clock.NewTicker(1 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C():
			s.updateAll(ctx)
		case <-ctx.Done():
			log.Println("Hourly updater stopped")
			return
		}
	}
}

// updateAll refreshes the running events and what Discord shows of them.
func (s *Scheduler) updateAll(ctx context.Context) {
	s.updateActiveSnapshots(ctx)
	s.publishAll(ctx)
}

// updateActiveSnapshots refreshes current values for all active events. It
// only overwrites current_value, so it is safe to abort at any point and is
// cancelled immediately on shutdown.
func (s *Scheduler) updateActiveSnapshots(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	events, err := s.store.AllActiveEvents(ctx)
	if err != nil {
		log.Printf("Error getting active events: %v", err)
		return
	}

	if len(events) == 0 {
		return
	}

	log.Printf("Updating snapshots for %d active events", len(events))

	guildsMap := make(map[string]*database.Guild)
	var eventsToProcess []*database.Event
	for _, event := range events {
		if guildsMap[event.GuildID] == nil {
			guild, err := s.store.Guild(ctx, event.GuildID)
			if err != nil {
				log.Printf("Guild %s not found for event %d — skipping event", event.GuildID, event.ID)
				continue
			}
			guildsMap[event.GuildID] = guild
		}
		eventsToProcess = append(eventsToProcess, event)
	}
	if len(eventsToProcess) == 0 {
		log.Printf("Hourly snapshot update: no events with valid guild rows (skipped %d orphan event(s))", len(events))
		return
	}
	events = eventsToProcess

	// Update all snapshots efficiently (fetch stats once per account, update all events)
	result, err := s.snapshots.UpdateSnapshotsForEventsWithResult(ctx, events)
	if ctx.Err() != nil {
		// Shutdown or timeout: the partial results are mostly cancellation
		// failures, so don't turn them into notifications or leaderboard posts.
		log.Printf("Hourly snapshot update interrupted: %v", ctx.Err())
		return
	}
	if err != nil {
		log.Printf("Failed to update snapshots: %v", err)
		return
	}

	// One global summary (TotalAccounts is unique accounts across all guilds, not per-guild)
	log.Printf("Hourly snapshot update: %d unique accounts, %d events across %d guilds, completed in %s",
		result.TotalAccounts, len(events), len(guildsMap), result.Duration.Round(time.Millisecond))

	// Per-guild only when there are failures
	for guildID := range guildsMap {
		logFailedUpdates(guildID, result.FailedUpdates)
		logParkedAccounts(guildID, result.ParkedAccounts)
	}

	now := clock.Now()
	s.recordMissingAccounts(ctx, now, result)
	s.deactivateLongMissingAccounts(ctx, guildsMap, now)
	s.sendMissingAccountDMs(ctx)

	decisions := competition.ClassifyFailuresByGuild(result)
	for guildID := range guildsMap {
		if decisions[guildID] == competition.FetchUsable {
			missing, err := s.store.UnresolvedMissingAccountNotificationsByGuild(ctx, guildID)
			if err != nil {
				log.Printf("[Guild %s] Failed to load the missing accounts: %v", guildID, err)
				continue
			}
			s.problems.ReportMissingAccounts(ctx, guildID, missing)
		}
	}
}

// deactivateLongMissingAccounts deactivates accounts missing from the
// hiscores for weeks and logs them per guild.
func (s *Scheduler) deactivateLongMissingAccounts(ctx context.Context, guilds map[string]*database.Guild, now time.Time) {
	guildIDs := make([]string, 0, len(guilds))
	for id := range guilds {
		guildIDs = append(guildIDs, id)
	}
	sort.Strings(guildIDs)
	deactivated, err := s.snapshots.DeactivateLongMissingAccounts(ctx, guildIDs, now)
	if err != nil {
		log.Printf("Failed to deactivate long-missing accounts: %v", err)
	}
	byGuild := make(map[string][]string)
	for _, d := range deactivated {
		byGuild[d.GuildID] = append(byGuild[d.GuildID], d.RSN)
	}
	for _, id := range guildIDs {
		if rsns := byGuild[id]; len(rsns) > 0 {
			sort.Strings(rsns)
			log.Printf("[Guild %s] Deactivated %d accounts missing from the hiscores for 4+ weeks (adding or renaming them reactivates): %s", id, len(rsns), strings.Join(rsns, ", "))
		}
	}
}

// logFailedUpdates logs a guild's failed accounts grouped by reason, e.g.
// "[Guild 1] 10 accounts failed: not on hiscores (9): a, b, ...; rate limited (1): c".
func logFailedUpdates(guildID string, failed []competition.FailedAccountUpdate) {
	byReason := make(map[string][]string)
	count := 0
	for _, f := range failed {
		if f.GuildID != guildID {
			continue
		}
		reason := f.Reason()
		byReason[reason] = append(byReason[reason], f.RSN)
		count++
	}
	if count == 0 {
		return
	}
	reasons := make([]string, 0, len(byReason))
	for reason := range byReason {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	parts := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		rsns := byReason[reason]
		sort.Strings(rsns)
		parts = append(parts, fmt.Sprintf("%s (%d): %s", reason, len(rsns), strings.Join(rsns, ", ")))
	}
	log.Printf("[Guild %s] %d accounts failed: %s", guildID, count, strings.Join(parts, "; "))
}

// logParkedAccounts logs the accounts the update left out because they have
// been missing from the hiscores for days.
func logParkedAccounts(guildID string, parked []competition.ParkedAccount) {
	var rsns []string
	for _, p := range parked {
		if p.GuildID == guildID {
			rsns = append(rsns, p.RSN)
		}
	}
	if len(rsns) == 0 {
		return
	}
	sort.Strings(rsns)
	log.Printf("[Guild %s] %d accounts parked (not on hiscores for 2+ days, rechecked daily): %s", guildID, len(rsns), strings.Join(rsns, ", "))
}

// publishAll updates what every guild shows on Discord. A guild without a
// running week also has channels and waiting proofs.
func (s *Scheduler) publishAll(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	guildIDs, err := s.store.ListGuildIDs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("Error listing guilds to publish: %v", err)
		}
		return
	}
	for _, guildID := range guildIDs {
		if ctx.Err() != nil {
			return
		}
		if err := s.publisher.Publish(ctx, guildID, false); err != nil {
			log.Printf("[Guild %s] Failed to publish: %v", guildID, err)
		}
		s.remindLater(guildID)
	}
	s.settleRanks(ctx)
}

// recordMissingAccounts stores which accounts were not found on the hiscores,
// and which are found again.
func (s *Scheduler) recordMissingAccounts(ctx context.Context, now time.Time, result *competition.UpdateSnapshotsForEventsResult) {
	s.missingAccountMu.Lock()
	defer s.missingAccountMu.Unlock()
	for _, failed := range result.FailedUpdates {
		var notFoundErr *osrs.PlayerNotFoundError
		if !errors.As(failed.Error, &notFoundErr) {
			continue
		}
		if failed.AccountID == 0 || failed.GuildID == "" {
			continue
		}

		notification := &database.MissingAccountNotification{
			AccountID:     failed.AccountID,
			DiscordUserID: failed.DiscordUserID,
			GuildID:       failed.GuildID,
			RSN:           failed.RSN,
			FirstFailedAt: now,
			LastFailedAt:  now,
		}
		if err := s.store.UpsertMissingAccountNotificationFailure(ctx, notification); err != nil {
			log.Printf("Failed to upsert missing account notification for account %d guild %s: %v", failed.AccountID, failed.GuildID, err)
		}
	}

	for _, success := range result.SuccessfulPairs {
		if success.AccountID == 0 || success.GuildID == "" {
			continue
		}
		if err := s.store.ResolveMissingAccountNotification(ctx, success.AccountID, success.GuildID, now); err != nil {
			log.Printf("Failed to resolve missing account notification for account %d guild %s: %v", success.AccountID, success.GuildID, err)
		}
	}
}

// sendMissingAccountDMs tells the owners of missing accounts, once per account.
func (s *Scheduler) sendMissingAccountDMs(ctx context.Context) {
	s.missingAccountMu.Lock()
	defer s.missingAccountMu.Unlock()
	pendingDMs, err := s.store.PendingMissingAccountNotifications(ctx)
	if err != nil {
		log.Printf("Failed to load pending missing account DMs: %v", err)
		return
	}
	for _, pending := range pendingDMs {
		if ctx.Err() != nil {
			return
		}
		if err := s.notifier.SendAccountNotFoundDM(ctx, pending); err != nil {
			if !errors.Is(err, ErrDMUnreachable) {
				log.Printf("Failed to send missing account DM for account %d (%s): %v", pending.AccountID, pending.RSN, err)
				continue
			}
			// Retrying every hour can't help; the weekly admin summary
			// still lists the account.
			log.Printf("Cannot DM user %s about account %d (%s): %v; not retrying", pending.DiscordUserID, pending.AccountID, pending.RSN, err)
		}
		// A sent DM must not be sent again, also when ctx is done by now.
		if err := s.store.MarkMissingAccountNotificationDMSent(context.WithoutCancel(ctx), pending.ID, clock.Now()); err != nil {
			log.Printf("Failed to mark missing account DM as sent for notification %d: %v", pending.ID, err)
		}
	}
}
