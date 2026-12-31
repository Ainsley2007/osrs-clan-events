package discord

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

const manyAccounts = 40

// runManyAccounts runs test on a dev bot with 40 accounts of 40 members and the
// rate limit of the real hiscores.
func runManyAccounts(t *testing.T, test func(t *testing.T, b *devBot)) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		for i := 1; i < manyAccounts; i++ { // Zezima is the first
			user := fmt.Sprintf("user%d", i)
			b.discord.join("", user)
			if err := b.store.EnsureParticipant(t.Context(), user, "g1"); err != nil {
				t.Fatalf("EnsureParticipant: %v", err)
			}
			if err := b.store.SaveAccount(t.Context(), &database.Account{RSN: fmt.Sprintf("Player %d", i), DiscordUserID: user, IsActive: true}); err != nil {
				t.Fatalf("SaveAccount: %v", err)
			}
		}
		b.hiscores.limiter = osrs.NewRateLimiter()
		test(t, b)
	})
}

// trouble is something that can go wrong while the accounts are looked up.
type trouble struct {
	name  string
	begin func(b *devBot)
	why   string // what the admins read; empty if the week starts
	found int    // accounts
}

var troubles = []trouble{
	{"none", func(*devBot) {}, "", manyAccounts},
	{"one not found", func(b *devBot) {
		b.hiscores.errs = map[string]error{"Player 7": &osrs.PlayerNotFoundError{RSN: "Player 7"}}
	}, "", manyAccounts - 1},
	{"one fails", func(b *devBot) {
		b.hiscores.errs = map[string]error{"Player 7": &osrs.APIError{StatusCode: 503}}
	}, "the hiscores gave no usable answer for Player 7 (hiscores HTTP 503)", 0},
	{"one gives no answer", func(b *devBot) {
		b.hiscores.errs = map[string]error{"Player 7": fmt.Errorf("execute request: %w",
			&url.Error{Op: "Get", URL: "https://hiscores.example/?player=Player+7", Err: context.DeadlineExceeded})}
	}, "the hiscores gave no usable answer for Player 7 (no answer)", 0},
	{"half not found", func(b *devBot) {
		b.hiscores.errs = map[string]error{}
		for i := range manyAccounts / 2 {
			b.hiscores.errs[fmt.Sprintf("Player %d", i+1)] = &osrs.PlayerNotFoundError{}
		}
	}, "too few accounts were found on the hiscores", 0},
	{"three not found and one fails", func(b *devBot) {
		b.hiscores.errs = map[string]error{"Player 7": &osrs.APIError{StatusCode: 503}}
		for _, rsn := range []string{"Player 3", "Player 21", "Zezima"} {
			b.hiscores.errs[rsn] = &osrs.PlayerNotFoundError{RSN: rsn}
		}
	}, "the hiscores gave no usable answer for Player 7 (hiscores HTTP 503)", 0},
	{"slow hiscores", func(b *devBot) { b.hiscores.delay = 9 * time.Second }, "it took too long to get every account from the hiscores", 0},
	{"no turn before the time limit", func(b *devBot) {
		for range 285 {
			go func() { _ = b.hiscores.limiter.Wait(context.Background()) }()
		}
		time.Sleep(500 * time.Millisecond) // so the last requests are refused with time left
		synctest.Wait()
	}, "it took too long to get every account from the hiscores", 0},
}

func (b *devBot) endTrouble() {
	b.hiscores.errs, b.hiscores.delay = nil, 0
	time.Sleep(10 * time.Minute)
	synctest.Wait()
	b.hiscores.calls = nil
}

// wantOneCallPerAccount also resets the count.
func (b *devBot) wantOneCallPerAccount(t *testing.T) {
	t.Helper()
	calls := slices.Sorted(slices.Values(b.hiscores.calls))
	if len(calls) != manyAccounts || len(slices.Compact(calls)) != manyAccounts {
		t.Errorf("%d requests to the hiscores, want one for each of the %d accounts", len(b.hiscores.calls), manyAccounts)
	}
	b.hiscores.calls = nil
}

// wantRunning checks that both weeks run with startValues each, or that nothing
// of them exists if startValues is 0.
func (b *devBot) wantRunning(t *testing.T, startValues int) {
	t.Helper()
	for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		events, err := b.store.AllEventsByGuildAndType(t.Context(), "g1", eventType)
		if err != nil {
			t.Fatal(err)
		}
		if startValues == 0 {
			if len(events) != 0 {
				t.Errorf("%d %s events, want none", len(events), eventType)
			}
			continue
		}
		snapshots, err := b.store.SnapshotsByEvent(t.Context(), b.event(t, eventType).ID)
		if err != nil || len(snapshots) != startValues {
			t.Errorf("%s has %d start values, %v, want %d", eventType, len(snapshots), err, startValues)
		}
	}
}

func (b *devBot) lastAdminLog() string {
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	if len(b.discord.adminLog) == 0 {
		return ""
	}
	return b.discord.adminLog[len(b.discord.adminLog)-1]
}
