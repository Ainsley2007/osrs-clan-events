// Package scheduler runs the bot's background jobs: weekly event rollover,
// starting weeks, and hourly snapshot refreshes.
package scheduler

import (
	"context"
	"log"
	"sync"
	"time"

	"osrs-events/internal/clock"
)

// Scheduler runs background jobs until Stop is called or the context passed
// to Start is cancelled.
//
// Shutdown is graceful: work that is only a refresh (fetching hiscores to
// update current snapshot values) is aborted immediately, while multi-step
// writes that would leave inconsistent state if cut short (rollover commits,
// initial snapshot creation) run to completion, bounded by their own
// timeouts. No new multi-step work starts once shutdown has begun.
type Scheduler struct {
	store            Store
	events           Events
	snapshots        Snapshots
	points           Points
	votes            Votes
	publisher        Publisher
	proofs           ProofReminder
	ranks            Ranks
	problems         Problems
	notifier         Notifier
	clock            Clock
	missingAccountMu sync.Mutex
	pollResultWait   time.Duration           // how long a rollover waits for final poll results
	clockAhead       time.Duration           // clock.Ahead when the running events were last refreshed for it
	toPublish        map[string]*guildChange // by guild; only used by the week change, never at the same time
	ranksDue         chan struct{}           // asks runRanks for a round
	remindMu         sync.Mutex
	toRemind         map[string]bool // guilds that runRanks reminds of their proofs after a round

	startsDue   chan struct{} // asks runStarts for a round
	changing    sync.Mutex    // held while a week change or a start saves
	startedMu   sync.Mutex
	unpublished map[string]bool // guilds with a started week that Discord may not show yet

	cancel   context.CancelFunc // cancels the context derived in Start
	wg       sync.WaitGroup     // tracks goroutines started by Start
	stopOnce sync.Once
}

// New returns a Scheduler that uses the real clock.
func New(store Store, events Events, snapshots Snapshots, points Points, votes Votes, publisher Publisher, proofs ProofReminder, ranks Ranks, problems Problems, notifier Notifier) *Scheduler {
	return NewWithClock(store, events, snapshots, points, votes, publisher, proofs, ranks, problems, notifier, realClock{})
}

// NewWithClock is like New but takes the clock to use, for tests.
func NewWithClock(store Store, events Events, snapshots Snapshots, points Points, votes Votes, publisher Publisher, proofs ProofReminder, ranks Ranks, problems Problems, notifier Notifier, clock Clock) *Scheduler {
	return &Scheduler{
		store:          store,
		events:         events,
		snapshots:      snapshots,
		points:         points,
		votes:          votes,
		publisher:      publisher,
		proofs:         proofs,
		ranks:          ranks,
		problems:       problems,
		toPublish:      make(map[string]*guildChange),
		ranksDue:       make(chan struct{}, 1),
		toRemind:       make(map[string]bool),
		startsDue:      make(chan struct{}, 1),
		unpublished:    make(map[string]bool),
		notifier:       notifier,
		clock:          clock,
		pollResultWait: 30 * time.Second,
	}
}

// Start processes events that expired while the bot was offline, then starts
// the background loops and returns. The loops stop when ctx is cancelled or
// Stop is called. Start must be called at most once.
func (s *Scheduler) Start(ctx context.Context) {
	log.Println("Starting scheduler...")
	ctx, s.cancel = context.WithCancel(ctx)
	s.clockAhead = clock.Ahead()

	// Process expired active events synchronously on startup (events that ended while bot was offline)
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	expiredEvents, err := s.store.ExpiredActiveEvents(readCtx)
	cancel()
	if err != nil {
		log.Printf("Error getting expired active events on startup: %v", err)
	} else if len(expiredEvents) > 0 {
		log.Printf("Found %d expired active events to process on startup", len(expiredEvents))
		s.processEventCompletionsForEvents(ctx, expiredEvents)
	}

	// Take initial snapshot update for all active events asynchronously (don't block startup)
	s.wg.Go(func() {
		log.Println("Taking initial snapshot update for active events...")
		s.updateAll(ctx)
	})
	s.wg.Go(func() { s.runCompletionCheck(ctx) })
	s.wg.Go(func() { s.runHourlyUpdates(ctx) })
	s.wg.Go(func() { s.runRanks(ctx) })
	s.wg.Go(func() { s.runStarts(ctx) })
}

// Stop cancels in-flight refresh work and blocks until every background
// goroutine has returned, so callers can safely close the store afterwards.
// It is safe to call more than once, and before Start.
func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() {
		log.Println("Stopping scheduler...")
		if s.cancel != nil {
			s.cancel()
		}
		s.wg.Wait()
		log.Println("Scheduler stopped")
	})
}

// detached returns a context that ignores parent's cancellation but keeps
// its values, with its own timeout. Use it for multi-step writes that must
// not be abandoned halfway through when shutdown begins.
func detached(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), timeout)
}
