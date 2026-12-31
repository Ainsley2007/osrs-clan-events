package scheduler

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
)

// startRetry is a bit less than ten minutes, because a round starts every minute.
const startRetry = 10*time.Minute - 30*time.Second

// startWeeksSoon asks runStarts for a round.
func (s *Scheduler) startWeeksSoon() {
	select {
	case s.startsDue <- struct{}{}:
	default: // the next round is already due
	}
}

// runStarts starts the Boss and the Skill of the Week where they do not run. That
// is the first week in a server, and what a week change that broke off left. It
// has a goroutine of its own, because looking up every account can take minutes.
func (s *Scheduler) runStarts(ctx context.Context) {
	nextTry := make(map[string]time.Time) // by guild, in the real time
	for {
		select {
		case <-s.startsDue:
		case <-ctx.Done():
			return
		}
		guildIDs, err := s.store.ListGuildIDs(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("Error listing guilds to start a week: %v", err)
			}
			continue
		}
		for _, guildID := range guildIDs {
			if ctx.Err() != nil {
				return
			}
			if realNow().Before(nextTry[guildID]) || !s.publisher.IsIn(guildID) {
				continue
			}
			delete(nextTry, guildID)
			if !s.startWeek(ctx, guildID) {
				nextTry[guildID] = realNow().Add(startRetry)
			}
		}
	}
}

func realNow() time.Time { return clock.ToReal(clock.Now()) }

// startWeek starts what does not run in a guild. It returns false if that failed.
func (s *Scheduler) startWeek(ctx context.Context, guildID string) bool {
	started, err := s.events.StartWeek(ctx, guildID, &s.changing)
	var running *competition.WeekRunningError
	if errors.As(err, &running) {
		return true
	}
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[Guild %s] The week did not start: %v", guildID, err)
			s.problems.WeekNotStarted(ctx, guildID, err)
		}
		return false
	}
	log.Printf("[Guild %s] Started a week with %d events", guildID, len(started.Events))
	s.problems.WeekStarted(ctx, guildID, started)

	publish, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := s.publisher.Publish(publish, guildID, true); err != nil {
		log.Printf("[Guild %s] Failed to publish the started week, trying again in a minute: %v", guildID, err)
		s.startedMu.Lock()
		s.unpublished[guildID] = true
		s.startedMu.Unlock()
	}
	return true
}

func (s *Scheduler) takeUnpublished() []string {
	s.startedMu.Lock()
	defer s.startedMu.Unlock()
	guildIDs := slices.Collect(maps.Keys(s.unpublished))
	clear(s.unpublished)
	return guildIDs
}
