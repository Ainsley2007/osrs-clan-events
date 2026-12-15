package discord

import (
	"context"
	"sync"
	"time"

	"osrs-events/internal/pb"
)

const (
	pbLeaderboardRefreshDebounce = 2 * time.Second
	pbModerationFollowUpTimeout  = 2 * time.Minute
)

// guildWorkDebouncer runs work for a guild once a burst of schedule calls
// for that guild has been quiet for delay. Call stop before shutdown.
type guildWorkDebouncer struct {
	mu      sync.Mutex
	delay   time.Duration
	pending map[string]*time.Timer
	work    func(guildID string)
	closed  bool
	wg      sync.WaitGroup // one count per pending or running timer
}

func newGuildWorkDebouncer(delay time.Duration, work func(guildID string)) *guildWorkDebouncer {
	return &guildWorkDebouncer{
		delay:   delay,
		pending: make(map[string]*time.Timer),
		work:    work,
	}
}

// schedule (re)starts the guild's quiet-period timer. It does nothing after
// stop.
func (d *guildWorkDebouncer) schedule(guildID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}

	if timer, ok := d.pending[guildID]; ok && timer.Stop() {
		d.wg.Done() // the stopped timer will never run
	}

	d.wg.Add(1)
	var timer *time.Timer
	timer = time.AfterFunc(d.delay, func() {
		defer d.wg.Done()
		d.mu.Lock()
		// A newer timer may have replaced this one after it fired.
		if d.pending[guildID] == timer {
			delete(d.pending, guildID)
		}
		d.mu.Unlock()
		d.work(guildID)
	})
	d.pending[guildID] = timer
}

// stop cancels pending work, waits for running work to finish and makes
// later schedule calls no-ops.
func (d *guildWorkDebouncer) stop() {
	d.mu.Lock()
	d.closed = true
	for guildID, timer := range d.pending {
		if timer.Stop() {
			d.wg.Done()
		}
		delete(d.pending, guildID)
	}
	d.mu.Unlock()
	d.wg.Wait()
}

// RunApprovalFollowUp updates the proof-queue message and leaderboards for
// an approved submission in the background.
func (b *pbBoard) RunApprovalFollowUp(channelID string, result *pb.ModerationResult, reviewerDiscordID string, reviewedAt time.Time) {
	if result == nil || result.Submission == nil {
		return
	}
	guildID := result.Submission.GuildID

	b.wg.Go(func() {
		if err := b.MarkProofSubmissionAccepted(channelID, result, reviewerDiscordID, reviewedAt); err != nil && b.logger != nil {
			b.logger.Printf("failed to mark accepted pb proof message for submission %d: %v", result.Submission.ID, err)
		}
		b.leaderboardRefreshDebouncer.schedule(guildID)
	})
}

// stop waits for running follow-ups and cancels pending leaderboard
// refreshes. A cancelled refresh is redone when the bot next initializes the
// guild.
func (b *pbBoard) stop() {
	b.wg.Wait()
	b.leaderboardRefreshDebouncer.stop()
}

func (b *pbBoard) guildLeaderboardRefreshLock(guildID string) *sync.Mutex {
	b.moderationMu.Lock()
	defer b.moderationMu.Unlock()

	if b.guildRefreshLocks == nil {
		b.guildRefreshLocks = make(map[string]*sync.Mutex)
	}
	if b.guildRefreshLocks[guildID] == nil {
		b.guildRefreshLocks[guildID] = &sync.Mutex{}
	}
	return b.guildRefreshLocks[guildID]
}

func (b *pbBoard) runDebouncedGuildLeaderboardRefresh(guildID string) {
	lock := b.guildLeaderboardRefreshLock(guildID)
	lock.Lock()
	defer lock.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), pbModerationFollowUpTimeout)
	defer cancel()

	if err := b.RefreshAllGroupBundles(ctx, guildID); err != nil && b.logger != nil {
		b.logger.Printf("debounced pb leaderboard refresh failed for guild %s: %v", guildID, err)
	}
}
