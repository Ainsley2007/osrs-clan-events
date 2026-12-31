package discord

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

// openDB opens a second connection to the database of the bot. It waits while the
// bot writes.
func (b *devBot) openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(filepath.Dir(b.clock), "dev.db"))+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func (b *devBot) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	db := b.openDB(t)
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// gain lets an account do so many kills and as much XP since the week started.
func (b *devBot) gain(t *testing.T, rsn string, gain int) {
	t.Helper()
	b.exec(t, `UPDATE snapshots SET start_value = current_value - ? WHERE account_id = (SELECT id FROM accounts WHERE rsn = ?)`, gain, rsn)
}

func TestWithoutAnAccountSomebodyTakesPart(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		if got := b.addPoints(nora, 10_000); got != "✅ <@19> got 10,000 points" {
			t.Errorf("answer to /addpoints = %q", got)
		}
		b.approvePB(t, nora, "vorkath", "01:00.00", "✅ Vorkath · 01:00.00\nNora · 🥇 +3,000 points", "<@19>: +3,000 points")
		time.Sleep(10 * time.Second)
		synctest.Wait()
		b.wantRankPosts(t, "⬆️ New rank: Emerald\n<@19> was Sapphire\nNo account here, ask for the name in the game")
		b.approvePB(t, ada, "zulrah", "01:00.00", "✅ Zulrah · 01:00.00\nAda, Nora · 🥇 +3,000 points each", "<@11>, <@19>: +3,000 points each", nora)
		b.approve(t, b.sendSplit(t, nora, "45m", ""), "✅ Drop split · 45M\nNora · +1,000 points", "<@19>: +1,000 points")
		b.wantTotals(t, map[string]int{nora: 17_000, ada: 3000})

		const text = "**17,000 points**\n▰▱▱▱▱▱▱▱▱▱\n20,500 to go to **Ruby**\n\n🎯 Boss and skill: no account yet, add one with `/accounts`\n🏆 Quarter 4: 1st place, 17,000 points"
		if title, got, _ := b.rank(t, nora); title != "Your rank: Emerald" || got != text {
			t.Errorf("/rank = %q\n%s", title, got)
		}
		b.press(t, nora, "weekly-rank")
		if card := b.discord.cards[len(b.discord.cards)-1].Embeds[0]; card.Title != "Your rank: Emerald" || card.Description != text {
			t.Errorf("My rank = %+v", card)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		wantContains(t, "board", b.card(t, "🏆").Description, "🥇 <@19> · 17,000")
	})
}

// Ada leaves in the middle of a week with an account that is not on the hiscores.
func TestLeavingAndComingBack(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		b.pay(t, ada, 13_000)
		b.pay(t, bram, 1_000)
		b.gain(t, "Acc 11", 40)
		b.gain(t, "Acc 12", 30)
		letSchedulerRun()
		b.leaderboardService.RefreshLeaderboards(t.Context(), "g1")
		boards := func() string {
			var all []string
			for _, embed := range b.discord.weeklyPost(t).embeds {
				all = append(all, embed.Description)
			}
			return strings.Join(all, "\n")
		}
		wantContains(t, "boards", boards(), "🥇 <@11> · 40 kills", "🥇 <@11> · 40 XP", "🥇 <@11> · 13,000")
		posts := len(b.discord.rankPosts(t))
		b.discord.takeAdminLog()

		b.discord.leave(ada)
		b.hiscores.mu.Lock()
		b.hiscores.errs = map[string]error{"Acc 11": &osrs.PlayerNotFoundError{RSN: "Acc 11"}}
		b.hiscores.mu.Unlock()
		nextCheckOfEverybody()
		if got := boards(); strings.Contains(got, "<@11>") || !strings.Contains(got, "🥇 <@12> · 30 kills") {
			t.Errorf("boards after Ada left:\n%s", got)
		}
		b.hiscores.mu.Lock()
		b.hiscores.calls = nil
		b.hiscores.mu.Unlock()
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		if !slices.Contains(b.hiscores.calls, "Acc 12") || slices.Contains(b.hiscores.calls, "Acc 11") {
			t.Errorf("lookups = %q, want those of Bram and none of Ada", b.hiscores.calls)
		}
		if log := strings.Join(b.discord.takeAdminLog(), "\n"); strings.Contains(log, "Acc 11") || strings.Contains(log, "<@11>") || b.discord.dms != 0 {
			t.Errorf("%d private messages, and the admin log:\n%s", b.discord.dms, log)
		}

		b.hiscores.mu.Lock()
		b.hiscores.errs = nil
		b.hiscores.mu.Unlock()
		b.discord.comeBack(ada)
		nextCheckOfEverybody()
		wantContains(t, "boards", boards(), "🥇 <@11> · 40 kills", "🥇 <@11> · 40 XP", "🥇 <@11> · 13,000")
		b.wantRoles(t, "11: Emerald")
		b.wantTotals(t, map[string]int{ada: 13_000})
		if got := len(b.discord.rankPosts(t)); got != posts {
			t.Errorf("%d rank-up posts, want the %d from before", got, posts)
		}
		b.wantAdminLog(t)
	})
}

func TestWhoeverLeftGetsNothingAtTheEnd(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		for i := range 4 { // enough weeks for the bonus of the quarter
			for user, points := range map[string]int{ada: 9_000, bram: 8_000} {
				if err := b.store.SavePointPayout(t.Context(), &database.PointPayout{GuildID: "g1", DiscordUserID: user, Source: database.PointSourceBOTWMinimum,
					Amount: points, Quarter: "2026-Q4", OnceKey: fmt.Sprint("week ", i)}); err != nil {
					t.Fatal(err)
				}
			}
		}
		b.gain(t, "Acc 11", 40)
		b.gain(t, "Acc 12", 30)
		b.discord.leave(ada)
		nextCheckOfEverybody()
		b.jump("owner", "sunday")
		letSchedulerRun()
		letSchedulerRun()
		b.wantTotals(t, map[string]int{ada: 36_000, bram: 32_000 + 5_000 + 3_000 + 2_000 + 1_500 + 30_000})
	})
}

func TestOnlyAFullListTakesPeopleOut(t *testing.T) {
	const people = 1_500
	id := func(i int) string { return fmt.Sprint(100_000_000_000_000_000 + i) }
	secondPage := func(r *http.Request) bool {
		return strings.HasSuffix(r.URL.Path, "/members") && r.URL.Query().Get("after") != "0"
	}
	for name, prepare := range map[string]func(b *devBot){
		"error on the second page": func(b *devBot) {
			b.setIntercept(func(r *http.Request) (*http.Response, error) {
				if secondPage(r) {
					return nil, errors.New("connection reset")
				}
				return nil, nil
			})
		},
		"without the bot itself": func(b *devBot) { b.discord.leave("bot") },
		"without the intent": func(b *devBot) {
			b.discord.mu.Lock()
			defer b.discord.mu.Unlock()
			b.discord.noList = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				for i := range people {
					b.discord.join("", id(i))
				}
				prepare(b)
				if err := b.store.EnsureParticipant(t.Context(), "left", "g1"); err != nil {
					t.Fatal(err)
				}
				b.discord.leave("left")
				nextCheckOfEverybody()
				b.wantIn(t, "user", "left")
			})
		})
	}

	t.Run("somebody comes in meanwhile", func(t *testing.T) {
		runDevBot(t, func(t *testing.T, b *devBot) {
			for i := range people {
				b.discord.join("", id(i))
			}
			b.players("owner", "add")
			if err := b.store.EnsureParticipant(t.Context(), "left", "g1"); err != nil {
				t.Fatal(err)
			}
			b.discord.leave("left")
			b.setIntercept(func(r *http.Request) (*http.Response, error) {
				if secondPage(r) {
					b.setIntercept(nil)
					b.discord.join("", "7") // on the page that was read already
					b.rank(t, "7")
				}
				return nil, nil
			})
			letSchedulerRun()
			participants, err := b.store.ParticipantsByGuild(t.Context(), "g1")
			if err != nil {
				t.Fatal(err)
			}
			in := map[string]bool{}
			for _, participant := range participants {
				in[participant.DiscordUserID] = true
			}
			if len(in) != people+15 || !in["7"] || in["left"] || in["bot"] || !in["test:g1:Ada"] {
				t.Errorf("%d take part, want %d people, the owner, the user, 7 and 12 test players", len(in), people)
			}
		})
	})
}

func TestTheFirstStartMakesNoNoise(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		for i := range 50 {
			b.discord.join("", fmt.Sprintf("m%d", i))
		}
		b.member(t, "rich", 80_000)
		b.start(t)
		nextCheckOfEverybody()
		b.wantRankPosts(t)
		b.wantAdminLog(t, ranksLine+"53 members got their rank.")
		b.wantTotals(t, map[string]int{"rich": 80_000, "m1": 0})
	})
}
