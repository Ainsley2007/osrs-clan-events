package discord

import (
	"context"
	"fmt"
	"slices"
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
