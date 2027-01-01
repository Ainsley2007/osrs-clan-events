package scheduler

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

func (s *Scheduler) runCompletionCheck(ctx context.Context) {
	ticker := s.clock.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	s.publishChanges(ctx) // of a week change at the start

	for {
		select {
		case <-ticker.C():
			ahead := clock.Ahead()
			s.processEventCompletions(ctx)
			s.settleQuarters(ctx)
			s.processPendingEventStarts(ctx)
			s.publishChanges(ctx)
			s.startWeeksSoon()
			s.processPolls(ctx)
			s.settleRanks(ctx)
			s.refreshAfterJump(ctx, ahead)
		case <-ctx.Done():
			log.Println("Completion checker stopped")
			return
		}
	}
}

// refreshAfterJump updates the running events and their boards if the bot's
// clock jumped, because the hourly update runs on the real time.
func (s *Scheduler) refreshAfterJump(ctx context.Context, ahead time.Duration) {
	if ahead == s.clockAhead {
		return
	}
	s.clockAhead = ahead
	s.updateAll(ctx)
}

// settleQuarters pays the bonuses of quarters whose last week is paid.
func (s *Scheduler) settleQuarters(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	work, cancel := detached(ctx, time.Minute)
	defer cancel()
	guildIDs, err := s.points.SettleQuarters(work)
	if err != nil {
		log.Printf("Failed to settle quarters: %v", err)
	}
	for _, guildID := range guildIDs {
		s.changeOf(guildID)
	}
}

// processPolls posts the weekly polls when they are due, reads closed polls that
// no rollover is waiting for, and removes used polls. Posting is not interrupted
// by shutdown, so the bot knows which message it posted.
func (s *Scheduler) processPolls(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	work, cancel := detached(ctx, time.Minute)
	defer cancel()
	now := clock.Now()
	s.votes.ClosePolls(work, now, 0)
	for _, guildID := range s.votes.OpenPolls(work, now) {
		s.changeOf(guildID) // opens the channel for the vote
	}
	s.votes.RemoveUsedPolls(work, now)
}

// processPendingEventStarts creates initial snapshots for events whose start
// time has passed. Snapshot creation for an event is not interrupted by
// shutdown: a partial set would make later ticks skip the event, leaving the
// missing accounts without a start value for the whole week.
func (s *Scheduler) processPendingEventStarts(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	work, cancel := detached(ctx, 2*time.Minute)
	defer cancel()

	events, err := s.store.PendingStartEvents(work)
	if err != nil {
		log.Printf("Error getting pending start events: %v", err)
		return
	}

	for _, event := range events {
		if ctx.Err() != nil {
			log.Printf("Shutting down: deferring initial snapshots for remaining pending events")
			return
		}
		ctx := work // everything below must finish once started

		// Check if snapshots already exist for this event
		snapshots, err := s.store.SnapshotsByEvent(ctx, event.ID)
		if err != nil {
			log.Printf("Error checking snapshots for event %d: %v", event.ID, err)
			continue
		}

		// If snapshots don't exist, create them now
		if len(snapshots) == 0 {
			created, err := s.snapshots.CreateInitialSnapshots(ctx, event.ID, event.GuildID, event.MetricJSONID)
			if err != nil {
				log.Printf("Failed to create initial snapshots for event %d: %v", event.ID, err)
				continue
			}

			if created > 0 {
				s.changeOf(event.GuildID)
			}
		}
	}
}

func (s *Scheduler) processEventCompletions(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}

	// First, clean up any stale active events (safety mechanism)
	s.cleanupStaleActiveEvents(ctx)
	if ctx.Err() != nil {
		return
	}

	readCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	events, err := s.store.ExpiredActiveEvents(readCtx)
	cancel()
	if err != nil {
		log.Printf("Error getting expired active events: %v", err)
		return
	}

	s.processEventCompletionsForEvents(ctx, events)
}

// cleanupStaleActiveEvents is a safety mechanism to handle cases where multiple active events
// of the same type exist for a guild (should be prevented by unique index, but this handles legacy data).
// Completing one stale event is not interrupted by shutdown, but no new one is started.
func (s *Scheduler) cleanupStaleActiveEvents(shutdown context.Context) {
	ctx, cancel := detached(shutdown, 2*time.Minute)
	defer cancel()

	// Get all active events grouped by guild and type
	allActiveEvents, err := s.store.AllActiveEvents(ctx)
	if err != nil {
		log.Printf("Error getting active events for cleanup: %v", err)
		return
	}

	// Group by guild_id + type
	type eventKey struct {
		guildID   string
		eventType database.EventType
	}
	eventsByKey := make(map[eventKey][]*database.Event)
	for _, event := range allActiveEvents {
		key := eventKey{guildID: event.GuildID, eventType: event.Type}
		eventsByKey[key] = append(eventsByKey[key], event)
	}

	// Check for duplicates and deactivate older ones
	for key, events := range eventsByKey {
		if len(events) <= 1 {
			continue
		}

		log.Printf("WARNING: Found %d active %s events for guild %s - cleaning up", len(events), key.eventType, key.guildID)

		// Sort by start time descending (newest first)
		sort.Slice(events, func(i, j int) bool {
			return events[i].StartTime.After(events[j].StartTime)
		})

		// Keep the newest, properly complete all others (calculate points, then deactivate)
		// Do NOT start new events - if duplicates exist, a newer event already exists
		for i := 1; i < len(events); i++ {
			if shutdown.Err() != nil {
				log.Printf("Shutting down: deferring remaining stale event cleanup")
				return
			}
			oldEvent := events[i]
			log.Printf("  Completing stale active event ID %d (week %d, started %s)",
				oldEvent.ID, oldEvent.WeekNumber, oldEvent.StartTime.Format("2006-01-02 15:04"))

			// Calculate and award points (do NOT start a new event)
			payout, err := s.points.PayWeek(ctx, oldEvent)
			if err != nil {
				log.Printf("  Failed to calculate points for stale event %d: %v", oldEvent.ID, err)
				continue
			}

			s.changeOf(oldEvent.GuildID)

			// Deactivate the event
			if err := s.store.DeactivateEvent(ctx, oldEvent.ID); err != nil {
				log.Printf("  Failed to deactivate stale event %d: %v", oldEvent.ID, err)
			} else {
				log.Printf("  Successfully completed stale event %d (%s)", oldEvent.ID, payout)
			}
		}
	}
}

// processEventCompletionsForEvents refreshes final snapshots and rolls each
// guild over to its next events.
//
// The snapshot refresh is cancelled by shutdown (the rollover is then simply
// deferred to the next start). A guild's rollover commit is not: points are
// awarded, the old event deactivated and the new one created as one unit, and
// stopping between those steps would leave the guild without an active event.
// Once shutdown begins, no further guild rollover is started.
func (s *Scheduler) processEventCompletionsForEvents(shutdown context.Context, events []*database.Event) {
	if len(events) > 0 {
		// Before the time limit of the fetch starts, so waiting for Discord
		// can't use it up.
		s.votes.ClosePolls(shutdown, clock.Now(), s.pollResultWait)
	}

	fetch, cancel := context.WithTimeout(shutdown, competition.FetchTimeout)
	defer cancel()

	var snapshotResult *competition.UpdateSnapshotsForEventsResult
	if len(events) > 0 {
		var err error
		snapshotResult, err = s.snapshots.UpdateSnapshotsForEventsWithResult(fetch, events)
		if shutdown.Err() != nil {
			log.Printf("Shutting down: final snapshot refresh interrupted - deferring rollover to next start")
			return
		}
		if err != nil {
			log.Printf("Failed to batch update final snapshots before completion: %v - skipping rollover", err)
			for guildID := range groupEventsByGuild(events) {
				s.changeOf(guildID).problem = competition.FetchProblem(fetch, guildID, nil, err).Error()
			}
			return
		}
	}

	fetchedStats := make(map[int64]*osrs.PlayerStats)
	if snapshotResult != nil && snapshotResult.FetchedStats != nil {
		fetchedStats = snapshotResult.FetchedStats
	}

	if snapshotResult != nil {
		save, cancel := detached(shutdown, competition.CommitTimeout)
		s.recordMissingAccounts(save, clock.Now(), snapshotResult)
		cancel()
	}

	decisions := competition.ClassifyFailuresByGuild(snapshotResult)

	for guildID, guildEvents := range groupEventsByGuild(events) {
		switch decisions[guildID] {
		case competition.FetchFailed:
			log.Printf("[Guild %s] Deferring rollover: transient snapshot failures (429/5xx)", guildID)
			s.changeOf(guildID).problem = competition.FetchProblem(fetch, guildID, snapshotResult, nil).Error()
			continue
		case competition.FetchTooFewFound:
			log.Printf("[Guild %s] Deferring rollover: too few successful hiscores fetches (likely API issue)", guildID)
			s.changeOf(guildID).problem = competition.ErrTooFewFound.Error()
			continue
		}
		if shutdown.Err() != nil {
			log.Printf("[Guild %s] Shutting down: deferring rollover to next start", guildID)
			continue
		}
		sort.Slice(guildEvents, func(i, j int) bool {
			return guildEvents[i].Type < guildEvents[j].Type
		})
		s.rolloverGuild(shutdown, guildID, guildEvents, fetchedStats)
	}
}

func (s *Scheduler) rolloverGuild(shutdown context.Context, guildID string, events []*database.Event, fetchedStats map[int64]*osrs.PlayerStats) {
	prepare, cancel := detached(shutdown, competition.CommitTimeout)
	defer cancel()
	eventTypes := make([]string, len(events))
	for i, e := range events {
		eventTypes[i] = string(e.Type)
	}
	log.Printf("[Guild %s] Starting rollover (%d events: %s)", guildID, len(events), strings.Join(eventTypes, ", "))

	change := s.changeOf(guildID)
	change.weekChanged = true
	prepared := make([]*competition.PreparedRolloverEvent, len(events))
	for i, event := range events {
		p, err := s.events.PrepareRolloverEvent(prepare, event.GuildID, event.Type, event.EndTime)
		if err != nil {
			log.Printf("[Guild %s] CRITICAL: rollover preparation failed for %s: %v — deferring entire guild", guildID, event.Type, err)
			change.problem = fmt.Sprintf("the next %s could not be picked: %v", eventName(event.Type), err)
			return
		}
		prepared[i] = p
	}

	if err := s.snapshots.ValidateRolloverCommitReadiness(prepare, events, guildID); err != nil {
		log.Printf("[Guild %s] CRITICAL: rollover commit readiness check failed: %v — deferring entire guild", guildID, err)
		change.problem = err.Error()
		return
	}

	s.changing.Lock()
	defer s.changing.Unlock()
	ctx, cancel := detached(shutdown, competition.CommitTimeout)
	defer cancel()
	var completedEvents, newEvents []RolloverEvent
	for i, event := range events {
		payout, err := s.points.PayWeek(ctx, event)
		if err != nil {
			log.Printf("[Guild %s] CRITICAL: failed to award points for event %d (%s): %v — aborting rollover", guildID, event.ID, event.Type, err)
			change.problem = fmt.Sprintf("the points of the %s could not be paid: %v", eventName(event.Type), err)
			return
		}

		if err := s.store.DeactivateEvent(ctx, event.ID); err != nil {
			log.Printf("[Guild %s] CRITICAL: failed to deactivate event %d (%s): %v — aborting rollover", guildID, event.ID, event.Type, err)
			change.problem = fmt.Sprintf("the %s could not be closed: %v", eventName(event.Type), err)
			return
		}

		if err := s.events.CommitRolloverEvent(ctx, prepared[i], fetchedStats); err != nil {
			log.Printf("[Guild %s] CRITICAL: failed to commit new %s event: %v — aborting rollover", guildID, event.Type, err)
			change.notStarted = append(change.notStarted, notStarted{event.Type, err})
			return
		}

		completedEvents = append(completedEvents, RolloverEvent{
			EventType:  event.Type,
			MetricName: event.MetricJSONID,
			WeekNumber: event.WeekNumber,
			Payout:     payout,
		})
		newEvents = append(newEvents, RolloverEvent{
			EventType:  event.Type,
			MetricName: prepared[i].MetricName,
			WeekNumber: prepared[i].Event.WeekNumber,
			PickedBy:   prepared[i].Event.PickedBy,
			PickNotes:  prepared[i].PickNotes,
		})
	}

	log.Printf("[Guild %s] Rollover commit complete (%d events)", guildID, len(completedEvents))
	s.ranks.CheckAll(guildID)

	if len(events) == 1 {
		completed, started := s.otherHalf(ctx, events[0])
		completedEvents = append(completedEvents, completed...)
		newEvents = append(newEvents, started...)
		byType := func(a, b RolloverEvent) int { return strings.Compare(string(a.EventType), string(b.EventType)) }
		slices.SortStableFunc(completedEvents, byType)
		slices.SortStableFunc(newEvents, byType)
	}
	change.problem = ""
	change.reports = append(change.reports, rolloverReport{completedEvents, newEvents, s.unresolvedMissingAccountRSNs(ctx, guildID)})
}

// otherHalf returns what the Rollover Log says about the Boss if event is the
// Skill, and the other way round, if an earlier week change broke off after it.
func (s *Scheduler) otherHalf(ctx context.Context, event *database.Event) (completed, started []RolloverEvent) {
	otherType := database.EventTypeBOTW
	if event.Type == otherType {
		otherType = database.EventTypeSOTW
	}
	events, err := s.store.AllEventsByGuildAndType(ctx, event.GuildID, otherType)
	if err != nil {
		log.Printf("[Guild %s] Failed to load the %s events for the Rollover Log: %v", event.GuildID, otherType, err)
		return nil, nil
	}
	for _, other := range events {
		switch {
		case !other.IsActive && other.EndTime.Equal(event.EndTime):
			payout, err := s.points.PaidWeek(ctx, other)
			if err != nil {
				log.Printf("[Guild %s] Failed to load the payout of event %d: %v", event.GuildID, other.ID, err)
			}
			completed = append(completed, RolloverEvent{EventType: otherType, MetricName: other.MetricJSONID, WeekNumber: other.WeekNumber, Payout: payout})
		case other.StartTime.Equal(event.EndTime):
			started = append(started, RolloverEvent{EventType: otherType, MetricName: other.MetricJSONID, WeekNumber: other.WeekNumber, PickedBy: other.PickedBy})
		}
	}
	if len(completed) == 0 {
		return nil, nil
	}
	return completed, started
}

func (s *Scheduler) unresolvedMissingAccountRSNs(ctx context.Context, guildID string) []string {
	unresolved, err := s.store.UnresolvedMissingAccountNotificationsByGuild(ctx, guildID)
	if err != nil {
		log.Printf("Failed to load unresolved missing account notifications for guild %s: %v", guildID, err)
		return nil
	}
	rsns := make([]string, 0, len(unresolved))
	for _, notification := range unresolved {
		rsns = append(rsns, notification.RSN)
	}
	return rsns
}

func groupEventsByGuild(events []*database.Event) map[string][]*database.Event {
	byGuild := make(map[string][]*database.Event, len(events))
	for _, event := range events {
		byGuild[event.GuildID] = append(byGuild[event.GuildID], event)
	}
	return byGuild
}
