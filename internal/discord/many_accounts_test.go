package discord

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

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
	{"most not found", func(b *devBot) {
		b.hiscores.errs = map[string]error{}
		for i := range manyAccounts/2 + 1 {
			b.hiscores.errs[fmt.Sprintf("Player %d", i)] = &osrs.PlayerNotFoundError{}
		}
	}, "too few accounts were found", 0},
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
				reply := b.command("owner", "start")
				wantContains(t, "first reply", b.discord.replies[0], "can take a few minutes")
				b.wantRunning(t, tt.found)
				by := "Started by: <@owner>"
				if tt.why != "" {
					by = "Requested by: <@owner>"
				}
				title, text, _ := strings.Cut(strings.TrimPrefix(reply, "**"), "**\n")
				if got, want := b.lastAdminLog(), title+" "+text+"\n\n"+by; got != want {
					t.Errorf("admin log = %q, want the same as the reply: %q", got, want)
				}
				if named := strings.HasSuffix(reply, "without a start value yet:** Player 7"); named != (tt.found == manyAccounts-1) {
					t.Errorf("reply = %q, want it to name the account that was not found, and only then", reply)
				}
				if tt.why == "" {
					wantContains(t, "reply", reply, "Competitions Started")
					b.wantOneCallPerAccount(t)
					return
				}
				wantContains(t, "reply", reply, "Competitions Not Started", "Nothing was started, because "+tt.why, "try `/start` again")
				b.endTrouble()
				wantContains(t, "second reply", b.command("owner", "start"), "Competitions Started")
				b.wantRunning(t, manyAccounts)
				b.wantOneCallPerAccount(t)
			})
		})
	}
}

// shutDownDuring stops the bot 20 seconds after a command began.
func (b *devBot) shutDownDuring(t *testing.T, command string) {
	t.Helper()
	b.handlers[command].Handler(b.session, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "i", AppID: "app", Token: "tok", GuildID: "g1", Type: discordgo.InteractionApplicationCommand,
		Member: &discordgo.Member{User: &discordgo.User{ID: "owner"}},
		Data:   discordgo.ApplicationCommandInteractionData{Name: command},
	}})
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
		wantContains(t, "reply", b.discord.replies[len(b.discord.replies)-1], "Nothing was started", "the bot is restarting")
		wantContains(t, "admin log", b.lastAdminLog(), "Nothing was started", "the bot is restarting", "Requested by: <@owner>")
		b.start(t)
		wantContains(t, "reply after the restart", b.command("owner", "start"), "Competitions Started")
		b.wantRunning(t, manyAccounts)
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
					wantContains(t, what, text, "Competitions Started", "**"+strings.ToUpper(string(missing))+":** ", "(Week 2)")
					if strings.Contains(text, "**"+strings.ToUpper(string(other))+":**") {
						t.Errorf("%s = %q names the competition that was already running", what, text)
					}
				}
				if got := b.event(t, missing); !got.EndTime.Equal(before.EndTime) || !got.StartTime.Equal(time.Now()) {
					t.Errorf("%s runs from %v to %v, want from now to %v", missing, got.StartTime, got.EndTime, before.EndTime)
				}
				if got := b.event(t, other); got.ID != before.ID {
					t.Errorf("%s was replaced", other)
				}

				logs := len(b.discord.adminLog)
				wantContains(t, "reply when both run", b.command("owner", "start"), "already running", fmt.Sprintf("until <t:%d:F>", before.EndTime.Unix()))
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

func TestStartWhenTheWeekIsOver(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.stop() // no week change
		b.jump("owner", "sunday")
		wantContains(t, "reply", b.command("owner", "start"), "ended <t:1798934400:F>", "starts the next ones by itself")

		// The Boss was closed by a week change that broke off.
		if err := b.store.DeactivateEvent(t.Context(), b.event(t, database.EventTypeBOTW).ID); err != nil {
			t.Fatalf("DeactivateEvent: %v", err)
		}
		b.command("owner", "start")
		if got := b.event(t, database.EventTypeBOTW).EndTime.Format(time.DateTime); got != "2027-01-10 00:00:00" {
			t.Errorf("the Boss ends %s, want the end of the new week", got)
		}
	})
}
