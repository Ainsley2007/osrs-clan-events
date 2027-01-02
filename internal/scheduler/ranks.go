package scheduler

import (
	"context"
	"log"
	"maps"
	"slices"
	"time"
)

// settleRanks gives the members the ranks of their points and asks runRanks to
// show them. It runs after all payouts of the minute, so that several payouts
// give one change of rank.
func (s *Scheduler) settleRanks(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	work, cancel := detached(ctx, time.Minute)
	defer cancel()
	if err := s.ranks.Settle(work); err != nil {
		log.Printf("Failed to settle the ranks, trying again in a minute: %v", err)
		return
	}
	select {
	case s.ranksDue <- struct{}{}:
	default: // the next round is already due
	}
}

// runRanks shows the ranks on Discord. It has a goroutine of its own, because
// giving many roles takes longer than anything else may wait. It is the only place
// that calls Publish, so two rounds never run at the same time.
func (s *Scheduler) runRanks(ctx context.Context) {
	for {
		select {
		case <-s.ranksDue:
		case <-s.ranks.Due():
		case <-ctx.Done():
			return
		}
		reminders := s.takeReminders()
		unfinished := s.ranks.Publish(ctx)
		for _, guildID := range reminders {
			if ctx.Err() != nil {
				return
			}
			if slices.Contains(unfinished, guildID) {
				s.remindLater(guildID)
				continue
			}
			limited, cancel := context.WithTimeout(ctx, time.Minute)
			s.proofs.Remind(limited, guildID)
			cancel()
		}
	}
}

// remindLater makes the next round of runRanks remind the admins of the proofs
// that wait, so that this is below the new ranks.
func (s *Scheduler) remindLater(guildID string) {
	s.remindMu.Lock()
	defer s.remindMu.Unlock()
	s.toRemind[guildID] = true
}

func (s *Scheduler) takeReminders() []string {
	s.remindMu.Lock()
	defer s.remindMu.Unlock()
	guildIDs := slices.Sorted(maps.Keys(s.toRemind))
	clear(s.toRemind)
	return guildIDs
}
