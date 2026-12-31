package discord

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/competition"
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
	why   string // what the admin reads; empty if the command still works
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
	}, "the hiscores gave no usable answer for Player 7 (no answer).", 0},
	{"half not found", func(b *devBot) {
		b.hiscores.errs = map[string]error{}
		for i := range manyAccounts / 2 {
			b.hiscores.errs[fmt.Sprintf("Player %d", i+1)] = &osrs.PlayerNotFoundError{}
		}
	}, "too few accounts were found", 0},
	{"three not found and one fails", func(b *devBot) {
		b.hiscores.errs = map[string]error{"Player 7": &osrs.APIError{StatusCode: 503}}
		for _, rsn := range []string{"Player 3", "Player 21", "Zezima"} {
			b.hiscores.errs[rsn] = &osrs.PlayerNotFoundError{RSN: rsn}
		}
	}, "the hiscores gave no usable answer for Player 7 (hiscores HTTP 503)", 0},
	{"slow hiscores", func(b *devBot) { b.hiscores.delay = 9 * time.Second }, "it took too long", 0},
	{"no turn before the time limit", func(b *devBot) {
		for range 285 {
			go func() { _ = b.hiscores.limiter.Wait(context.Background()) }()
		}
		time.Sleep(500 * time.Millisecond) // so the last requests are refused with time left
		synctest.Wait()
	}, "it took too long", 0},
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

func TestStartWithManyAccounts(t *testing.T) {
	for _, tt := range troubles {
		t.Run(tt.name, func(t *testing.T) {
			runManyAccounts(t, func(t *testing.T, b *devBot) {
				tt.begin(b)
				var notFound []string
				for rsn, err := range b.hiscores.errs {
					if _, ok := err.(*osrs.PlayerNotFoundError); ok {
						notFound = append(notFound, rsn)
					}
				}
				slices.Sort(notFound)
				reply := b.command("owner", "start")
				wantContains(t, "first reply", b.discord.replies[0], "can take a few minutes")
				b.wantRunning(t, tt.found)
				by := "Started by <@owner>"
				if tt.why != "" {
					by = "Requested by <@owner>"
				}
				if got, want := b.lastAdminLog(), " "+reply+"\n\n"+by; got != want {
					t.Errorf("admin log = %q, want the same as the reply: %q", got, want)
				}
				_, names, _ := strings.Cut(reply, "**Not found on the hiscores:** ")
				if tt.why == "" {
					_, names, _ = strings.Cut(strings.ReplaceAll(reply, "`", ""), "\n\n⚠️ Not on the hiscores, so without a start value yet: ")
				}
				names, _, _ = strings.Cut(names, "\n")
				if want := strings.Join(notFound, ", "); names != want {
					t.Errorf("reply = %q, want it to name the accounts that were not found: %q", reply, want)
				}
				if tt.why == "" {
					wantContains(t, "reply", reply, "✅ **The week started**", "\nEnds <t:1798934400:R>. Picked at random")
					b.wantOneCallPerAccount(t)
					return
				}
				wantContains(t, "reply", reply, "⚠️ **The week did not start:** "+tt.why, "ry `/start` again")
				fixNames := strings.Contains(reply, "fix it with `/accounts` and try `/start` again") && strings.Contains(reply, "try again later")
				if tooFew := len(notFound) == manyAccounts/2; fixNames != tooFew {
					t.Errorf("reply = %q, tells to check the names: %v, want %v", reply, fixNames, tooFew)
				}
				b.endTrouble()
				wantContains(t, "second reply", b.command("owner", "start"), "✅ **The week started**")
				b.wantRunning(t, manyAccounts)
				b.wantOneCallPerAccount(t)
			})
		})
	}
}

// shutDownDuring stops the bot 20 seconds after a command began.
func (b *devBot) shutDownDuring(t *testing.T, command string) {
	t.Helper()
	b.beginCommand("owner", command)
	time.Sleep(20 * time.Second)
	if n := len(b.hiscores.calls); n == 0 || n >= manyAccounts {
		t.Fatalf("%d accounts were looked up, want the shutdown halfway", n)
	}
	began := time.Now()
	b.stop()
	if err := b.Bot.Stop(); err != nil {
		t.Errorf("Stop: %v", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("the shutdown took %v", took)
	}
}

func TestShutdownDuringStart(t *testing.T) {
	runManyAccounts(t, func(t *testing.T, b *devBot) {
		b.shutDownDuring(t, "start")
		b.wantRunning(t, 0)
		wantContains(t, "reply", b.discord.replies[len(b.discord.replies)-1], "⚠️ **The week did not start:** the bot is restarting. Try `/start` again")
		wantContains(t, "admin log", b.lastAdminLog(), "⚠️ **The week did not start:** the bot is restarting. Try `/start` again\n\nRequested by <@owner>")
		b.start(t)
		wantContains(t, "reply after the restart", b.command("owner", "start"), "✅ **The week started**")
		b.wantRunning(t, manyAccounts)
	})
}

// stopWhileSaving is a store that gets a shutdown at the moment /start saves.
type stopWhileSaving struct {
	*database.SQLiteStore
	stopRunning func()
}

func (s stopWhileSaving) CreateEventsWithSnapshots(ctx context.Context, events []*database.EventWithSnapshots) error {
	s.stopRunning()
	return s.SQLiteStore.CreateEventsWithSnapshots(ctx, events)
}

func TestShutdownWhileStartSaves(t *testing.T) {
	runManyAccounts(t, func(t *testing.T, b *devBot) {
		b.eventService = competition.NewEventService(stopWhileSaving{b.store, b.stopRunning}, b.snapshotService, b.metrics)
		reply := b.command("owner", "start")
		if b.running.Err() == nil {
			t.Fatal("the bot was not stopped")
		}
		wantContains(t, "reply", reply, "✅ **The week started**")
		b.wantRunning(t, manyAccounts)
	})
}

// cannotSaveWeek is a store on which /start fails when it saves.
type cannotSaveWeek struct{ *database.SQLiteStore }

func (cannotSaveWeek) CreateEventsWithSnapshots(context.Context, []*database.EventWithSnapshots) error {
	return errors.New("disk full")
}

func TestStartWithATechnicalError(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.eventService = competition.NewEventService(cannotSaveWeek{b.store}, b.snapshotService, b.metrics)
		b.wantAnswer(t, "❌ Something went wrong in the bot. Try again in a minute", "owner", "start")
		if got, want := b.lastAdminLog(), " ⚠️ **The week did not start:** something went wrong in the bot. Try `/start` again\n\nRequested by <@owner>"; got != want {
			t.Errorf("admin log = %q, want %q", got, want)
		}
	})
}

func TestTwoStartsAtOnce(t *testing.T) {
	runManyAccounts(t, func(t *testing.T, b *devBot) {
		b.beginCommand("owner", "start")
		b.beginCommand("owner", "start")
		b.wg.Wait()
		if n := len(b.hiscores.calls); n != 2*manyAccounts {
			t.Fatalf("%d accounts were looked up, want both commands to look up all %d", n, manyAccounts)
		}
		b.wantRunning(t, manyAccounts)
		results := b.discord.replies[2:] // after "Starting..." of both
		if len(results) != 2 {
			t.Fatalf("results = %q, want one for each command", results)
		}
		wantContains(t, "first result", results[0], "✅ **The week started**")
		wantContains(t, "second result", results[1], "⏰ This week runs already. It ends <t:1798934400:R>")
	})
}

// A week change that breaks off can leave only one of the two running.
func TestStartWhenOnlyOneRuns(t *testing.T) {
	for _, missing := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
		t.Run(string(missing), func(t *testing.T) {
			runWithBoards(t, func(t *testing.T, b *devBot) {
				b.command("owner", "start")
				other := database.EventTypeBOTW
				if missing == other {
					other = database.EventTypeSOTW
				}
				before := b.event(t, other)
				if err := b.store.DeactivateEvent(t.Context(), b.event(t, missing).ID); err != nil {
					t.Fatalf("DeactivateEvent: %v", err)
				}
				time.Sleep(26 * time.Hour)
				synctest.Wait()

				reply := b.command("owner", "start")
				for what, text := range map[string]string{"reply": reply, "admin log": b.lastAdminLog()} {
					wantContains(t, what, text, "✅ **The week started**", eventEmoji(missing)+" ")
					if strings.Contains(text, eventEmoji(other)) {
						t.Errorf("%s = %q names the one that was already running", what, text)
					}
				}
				if got := b.event(t, missing); !got.EndTime.Equal(before.EndTime) || !got.StartTime.Equal(time.Now()) {
					t.Errorf("%s runs from %v to %v, want from now to %v", missing, got.StartTime, got.EndTime, before.EndTime)
				}
				if got := b.event(t, other); got.ID != before.ID {
					t.Errorf("%s was replaced", other)
				}

				logs := len(b.discord.adminLog)
				wantContains(t, "reply when both run", b.command("owner", "start"), fmt.Sprintf("⏰ This week runs already. It ends <t:%d:R>", before.EndTime.Unix()))
				if len(b.discord.adminLog) != logs {
					t.Errorf("admin log = %q, want nothing new when both run", b.lastAdminLog())
				}
			})
		})
	}
}

func TestStartThatPassesTheEndOfTheWeek(t *testing.T) {
	runManyAccounts(t, func(t *testing.T, b *devBot) {
		sunday := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
		time.Sleep(time.Until(sunday.Add(-10 * time.Second)))
		b.command("owner", "start")
		b.wantRunning(t, manyAccounts)
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			got := b.event(t, eventType)
			if got.StartTime.Before(sunday) || got.StartTime.After(sunday.Add(time.Minute)) || !got.EndTime.Equal(sunday.AddDate(0, 0, 7)) {
				t.Errorf("%s runs from %v to %v, want the week after Sunday 3 January", eventType, got.StartTime, got.EndTime)
			}
		}
	})
}

// The countdowns are for the clock of Discord, which does not jump.
func TestStartWhenTheWeekIsOver(t *testing.T) {
	for closed, want := range map[database.EventType]string{
		database.EventTypeBOTW: "The Boss of the Week is already running, and ends <t:1799236800:R>. The Skill of the Week ended <t:1798632000:R>, and the bot starts the next one by itself.",
		database.EventTypeSOTW: "The Skill of the Week is already running, and ends <t:1799236800:R>. The Boss of the Week ended <t:1798632000:R>, and the bot starts the next one by itself.",
	} {
		t.Run(string(closed), func(t *testing.T) {
			runWithBoards(t, func(t *testing.T, b *devBot) {
				b.command("owner", "start")
				b.stop() // no week change
				b.jump("owner", "sunday")
				wantContains(t, "reply", b.command("owner", "start"), "ended <t:1798632000:R>", "starts the next ones by itself")

				// A week change that broke off closed only one of the two.
				if err := b.store.DeactivateEvent(t.Context(), b.event(t, closed).ID); err != nil {
					t.Fatalf("DeactivateEvent: %v", err)
				}
				b.command("owner", "start")
				if got := b.event(t, closed).EndTime.Format(time.DateTime); got != "2027-01-10 00:00:00" {
					t.Errorf("%s ends %s, want the end of the new week", closed, got)
				}
				wantContains(t, "reply when the other is over", b.command("owner", "start"), want)
			})
		})
	}
}
