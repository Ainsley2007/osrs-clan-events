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
			s.updateActiveSnapshots(ctx)
		case <-ctx.Done():
			log.Println("Hourly updater stopped")
			return
		}
	}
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
	s.processMissingAccountNotifications(ctx, now, result)
	s.deactivateLongMissingAccounts(ctx, guildsMap, now)

	for guildID := range guildsMap {
		if err := s.leaderboards.UpdateWeeklyLeaderboard(ctx, guildID, database.EventTypeBOTW); err != nil {
			log.Printf("[Guild %s] Failed to update BOTW weekly leaderboard: %v", guildID, err)
		}
		if err := s.leaderboards.UpdateWeeklyLeaderboard(ctx, guildID, database.EventTypeSOTW); err != nil {
			log.Printf("[Guild %s] Failed to update SOTW weekly leaderboard: %v", guildID, err)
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
			log.Printf("[Guild %s] Deactivated %d accounts missing from the hiscores for 4+ weeks (/add or /rename reactivates): %s", id, len(rsns), strings.Join(rsns, ", "))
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

func (s *Scheduler) processMissingAccountNotifications(ctx context.Context, now time.Time, result *competition.UpdateSnapshotsForEventsResult) {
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

	pendingDMs, err := s.store.PendingMissingAccountNotifications(ctx)
	if err != nil {
		log.Printf("Failed to load pending missing account DMs: %v", err)
	} else {
		for _, pending := range pendingDMs {
			if err := s.notifier.SendAccountNotFoundDM(pending.DiscordUserID, pending.GuildID, pending.RSN); err != nil {
				if !errors.Is(err, ErrDMUnreachable) {
					log.Printf("Failed to send missing account DM for account %d (%s): %v", pending.AccountID, pending.RSN, err)
					continue
				}
				// Retrying every hour can't help; the weekly admin summary
				// still lists the account.
				log.Printf("Cannot DM user %s about account %d (%s): %v; not retrying", pending.DiscordUserID, pending.AccountID, pending.RSN, err)
			}
			if err := s.store.MarkMissingAccountNotificationDMSent(ctx, pending.ID, now); err != nil {
				log.Printf("Failed to mark missing account DM as sent for notification %d: %v", pending.ID, err)
			}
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
