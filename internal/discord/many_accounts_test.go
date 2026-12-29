package discord

import (
	"context"
	"fmt"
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

// wantPaid checks how many members got points for the Boss and the Skill, and
// that they were paid on the last values.
func (b *devBot) wantPaid(t *testing.T, members int) {
	t.Helper()
	scores, err := b.store.QuarterScores(t.Context(), "g1", "2026-Q4")
	if err != nil || len(scores) != members {
		t.Errorf("%d members got points, %v, want %d", len(scores), err, members)
	}
	for _, score := range scores {
		if score.Points != 5000+3000+2000+1500 { // everyone shares the first place
			t.Errorf("%s got %d points, want 11,500", score.DiscordUserID, score.Points)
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
				if tt.why == "" {
					wantContains(t, "reply", reply, "started successfully")
					b.wantOneCallPerAccount(t)
					return
				}
				wantContains(t, "reply", reply, "Nothing was started, you can try again", tt.why)
				b.endTrouble()
				wantContains(t, "second reply", b.command("owner", "start"), "started successfully")
				b.wantRunning(t, manyAccounts)
				b.wantOneCallPerAccount(t)
			})
		})
	}
}

func TestStopWithManyAccounts(t *testing.T) {
	for _, tt := range troubles {
		t.Run(tt.name, func(t *testing.T) {
			runManyAccounts(t, func(t *testing.T, b *devBot) {
				b.command("owner", "start")
				b.endTrouble()
				b.hiscores.gain = 200 // everyone reaches both minimums after the last update
				b.discord.replies = nil

				tt.begin(b)
				reply := b.command("owner", "stop")
				wantContains(t, "first reply", b.discord.replies[0], "can take a few minutes")
				b.wantPaid(t, tt.found)
				if tt.why == "" {
					want := fmt.Sprintf("- BOTW: %d members got points\n- SOTW: %[1]d members got points", tt.found)
					wantContains(t, "reply", reply, "🛑 Competitions Stopped", want)
					wantContains(t, "admin log", b.lastAdminLog(), "🛑 Competitions Stopped", want, "Stopped by: <@owner>")
					b.wantOneCallPerAccount(t)
					return
				}
				for what, text := range map[string]string{"reply": reply, "admin log": b.lastAdminLog()} {
					wantContains(t, what, text, "Competitions Not Stopped", "Nothing was paid or stopped", tt.why, "keep running", "try `/stop` again")
					if strings.Contains(text, "**Stopped Competitions:**") {
						t.Errorf("%s = %q lists stopped competitions", what, text)
					}
				}
				b.wantRunning(t, manyAccounts)

				b.endTrouble()
				wantContains(t, "second reply", b.command("owner", "stop"), "🛑 Competitions Stopped")
				b.wantPaid(t, manyAccounts)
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
		b.start(t)
		wantContains(t, "reply after the restart", b.command("owner", "start"), "started successfully")
		b.wantRunning(t, manyAccounts)
	})
}

func TestShutdownDuringStop(t *testing.T) {
	runManyAccounts(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.endTrouble()
		b.hiscores.gain = 200
		b.shutDownDuring(t, "stop")
		b.wantPaid(t, 0)
		b.wantRunning(t, manyAccounts)
		wantContains(t, "admin log", b.lastAdminLog(), "Competitions Not Stopped", "the bot is restarting", "Requested by: <@owner>")
		b.start(t)
		wantContains(t, "reply after the restart", b.command("owner", "stop"), "🛑 Competitions Stopped")
		b.wantPaid(t, manyAccounts)
	})
}

func TestStopWhenTheWeekChangesMeanwhile(t *testing.T) {
	tests := []struct {
		name    string
		onFetch func(t *testing.T, b *devBot)
		why     string
	}{
		{"ended", func(t *testing.T, b *devBot) {
			if _, err := b.devClock.JumpTo(time.Sunday); err != nil {
				t.Errorf("JumpTo: %v", err)
			}
		}, "the week ended in the meantime"},
		{"already stopped", func(t *testing.T, b *devBot) {
			if err := b.store.DeactivateEvent(t.Context(), b.event(t, database.EventTypeBOTW).ID); err != nil {
				t.Errorf("DeactivateEvent: %v", err)
			}
		}, "the competitions changed in the meantime"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runWithBoards(t, func(t *testing.T, b *devBot) {
				b.command("owner", "start")
				b.hiscores.gain = 200
				b.hiscores.onFetch = func() { tt.onFetch(t, b) }
				wantContains(t, "reply", b.command("owner", "stop"), "Competitions Not Stopped", tt.why)
				b.wantPaid(t, 0)
			})
		})
	}
}
