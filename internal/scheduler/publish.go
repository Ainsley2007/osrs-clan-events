package scheduler

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"time"

	"osrs-events/internal/database"
)

// publishTimeout limits the time per minute for Discord. A slow Discord must
// not delay the next week change.
const publishTimeout = 40 * time.Second

// problemWeekChange is the problem that the new week could not start.
const problemWeekChange = "week-change"

// ProblemNotStarted is the problem that no event of a type runs since a week
// change broke off. The next start solves it.
func ProblemNotStarted(eventType database.EventType) string {
	return "not-started/" + string(eventType)
}

// guildChange is what happened in a guild and Discord does not show yet. The
// week change only collects it, so that Discord cannot hold it up.
type guildChange struct {
	weekChanged bool
	reports     []rolloverReport
	problem     string // why the new week could not start; empty if it did
	notStarted  []notStarted
}

type rolloverReport struct {
	completed, started []RolloverEvent
	unresolvedRSNs     []string
}

type notStarted struct {
	eventType database.EventType
	err       error
}

// changeOf returns what is still to publish for a guild, and makes sure that
// it is published.
func (s *Scheduler) changeOf(guildID string) *guildChange {
	if s.toPublish[guildID] == nil {
		s.toPublish[guildID] = &guildChange{}
	}
	return s.toPublish[guildID]
}

// publishChanges shows the changes on Discord. The admins hear about a week
// change even during a shutdown; the rest is done again at the next start.
func (s *Scheduler) publishChanges(shutdown context.Context) {
	for _, guildID := range s.takeUnpublished() {
		s.changeOf(guildID).weekChanged = true
	}
	if len(s.toPublish) == 0 {
		return
	}
	work, cancel := detached(shutdown, publishTimeout)
	defer cancel()
	guildIDs := slices.Sorted(maps.Keys(s.toPublish))
	for _, guildID := range guildIDs {
		s.tellAdmins(work, guildID, s.toPublish[guildID])
	}

	ctx, cancel := context.WithTimeout(shutdown, publishTimeout)
	defer cancel()
	for _, guildID := range guildIDs {
		if ctx.Err() != nil {
			return
		}
		if err := s.publisher.Publish(ctx, guildID, s.toPublish[guildID].weekChanged); err != nil {
			log.Printf("[Guild %s] Failed to publish, trying again in a minute: %v", guildID, err)
			s.toPublish[guildID] = &guildChange{weekChanged: s.toPublish[guildID].weekChanged}
			continue
		}
		delete(s.toPublish, guildID)
	}
	s.sendMissingAccountDMs(ctx)
}

func (s *Scheduler) tellAdmins(ctx context.Context, guildID string, change *guildChange) {
	for _, failed := range change.notStarted {
		s.problems.Report(ctx, guildID, ProblemNotStarted(failed.eventType),
			fmt.Sprintf("⚠️ The %s ended, but the next one could not start: %v. The bot tries again by itself", eventName(failed.eventType), failed.err))
	}
	if change.problem != "" {
		s.problems.Report(ctx, guildID, problemWeekChange,
			fmt.Sprintf("⚠️ The new week could not start: %s. The bot tries again every minute.", change.problem))
	}
	change.notStarted, change.problem = nil, ""
	if len(change.reports) == 0 {
		return
	}
	s.problems.Solve(ctx, guildID, problemWeekChange, "✅ The new week has started.")
	guild, err := s.store.Guild(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load guild for the Rollover Log: %v", guildID, err)
	} else if guild.LogChannelID == "" {
		log.Printf("[Guild %s] Rollover complete but no log channel configured — skipping Rollover Log", guildID)
	} else {
		for _, report := range change.reports {
			s.notifier.SendRolloverCompleteLog(ctx, guild.LogChannelID, report.completed, report.started, report.unresolvedRSNs)
			log.Printf("[Guild %s] Rollover Log sent (%d unresolved missing account(s))", guildID, len(report.unresolvedRSNs))
		}
	}
	change.reports = nil
}

func eventName(eventType database.EventType) string {
	if eventType == database.EventTypeBOTW {
		return "Boss of the Week"
	}
	return "Skill of the Week"
}
