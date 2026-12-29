package scheduler

import (
	"context"
	"log"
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
		s.ranks.Publish(ctx)
	}
}
