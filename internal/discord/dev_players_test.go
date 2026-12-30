package discord

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/firebase"
)

// realMinimums has minimums like the ones of the clan.
type realMinimums struct{}

func (realMinimums) FetchOSRSConfig(context.Context) (*firebase.OSRSConfig, error) {
	return &firebase.OSRSConfig{
		Bosses: []firebase.BossConfig{{Name: "Vorkath", BossesToTrack: []string{"Vorkath"}, ThresholdKC: 100}},
		Skills: []firebase.SkillConfig{{Name: "Mining", XPThreshold: 300000}},
	}, nil
}

// runWithBoards runs test on a dev bot that pays every week and has all boards.
func runWithBoards(t *testing.T, test func(t *testing.T, b *devBot)) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.pointsStart = time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
		b.metrics = realMinimums{}
		b.start(t)
		test(t, b)
	})
}

func (b *devBot) players(user, action string) string {
	return b.command(user, "dev-players", &discordgo.ApplicationCommandInteractionDataOption{
		Name: "action", Type: discordgo.ApplicationCommandOptionString, Value: action})
}

// card returns the card of the weekly post whose title starts with prefix.
func (b *devBot) card(t *testing.T, prefix string) *discordgo.MessageEmbed {
	t.Helper()
	post := b.discord.weeklyPost(t)
	for _, card := range post.embeds {
		if strings.HasPrefix(card.Title, prefix) {
			return card
		}
	}
	t.Fatalf("the weekly post has no card %q: %+v", prefix, post)
	return nil
}

// board returns the lines of a card about a member with points.
func (b *devBot) board(t *testing.T, title string) []string {
	t.Helper()
	var lines []string
	for line := range strings.Lines(b.card(t, title).Description) {
		if line = strings.TrimSpace(line); strings.Contains(line, " · ") && strings.HasSuffix(line, " points") {
			lines = append(lines, line)
		}
	}
	return lines
}

const (
	bossTitle  = "🎯 Boss of the Week: "
	skillTitle = "📚 Skill of the Week: "
)

func TestTestPlayersPlayAWholeRound(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		wantContains(t, "/dev-players reply", b.players("owner", "add"), "12 test players")
		b.players("owner", "add")
		if accounts, err := b.store.AccountsByGuild(t.Context(), "g1"); err != nil || len(accounts) != 14 {
			t.Fatalf("%d accounts after adding twice, %v, want 13 test accounts and 1 real one", len(accounts), err)
		}

		// From Wednesday to Friday: 2 of 7 days.
		b.jump("owner", "friday")
		letSchedulerRun()
		want := []string{
			"🥇 **Ada** · 286 kills · +8,000 points", "🥈 **Bram** · 229 kills · +7,000 points", "🥈 **Cleo** · 229 kills · +7,000 points",
			"4️⃣ **Dirk** · 171 kills · +5,000 points", "5️⃣ **Eva** · 114 kills · +5,000 points",
		}
		if diff := cmp.Diff(want, b.board(t, bossTitle)); diff != "" {
			t.Errorf("Boss board on Friday (-want +got):\n%s", diff)
		}

		// The week started in the old quarter, so the new one starts empty.
		b.jump("owner", "sunday")
		letSchedulerRun()
		wantPointsLog(t, b, "A new week started", "🎯 7 members got points", "📚 8 members got points")
		wantPoints(t, b, "2026-Q4", map[string]int{"Ada": 8000 + 3000, "Bram": 7000 + 3500, "Cleo": 7000 + 2500, "Dirk": 5000 + 2500,
			"Eva": 7000, "Finn": 7000, "Gwen": 7000, "Kim": 2000})
		if got := b.board(t, "🏆 Most points in Quarter 1"); len(got) != 0 {
			t.Errorf("new quarter board = %q, want nobody", got)
		}

		// A full week, in which every pace shows.
		b.jump("owner", "friday")
		letSchedulerRun()
		b.jump("owner", "sunday")
		letSchedulerRun()
		wantPointsLog(t, b, "A new week started", "🎯 9 members got points", "📚 10 members got points")
		wantPoints(t, b, "2027-Q1", map[string]int{
			"Ada":  5000 + 3000 + 2000 + 1000,
			"Bram": 5000 + 2000 + 2000 + 1500, // shares the second place with Cleo
			"Cleo": 5000 + 2000 + 2000 + 500,  // shares the third place with Dirk
			"Dirk": 5000 + 2000 + 500,
			"Eva":  7000, "Finn": 7000, "Gwen": 7000, "Hugo": 7000,
			"Jaap": 7000, // only with both accounts
			"Kim":  2000, // only skills
		}) // Iris is just under the minimum, Luuk does nothing
		want = []string{
			"🥇 **Ada** · 11,000 points", "🥈 **Bram** · 10,500 points", "🥉 **Cleo** · 9,500 points", "4️⃣ **Dirk** · 7,500 points",
			"5️⃣ **Eva** · 7,000 points", "5️⃣ **Finn** · 7,000 points", "5️⃣ **Gwen** · 7,000 points", "5️⃣ **Hugo** · 7,000 points", "5️⃣ **Jaap** · 7,000 points",
			"🔟 **Kim** · 2,000 points",
		}
		if diff := cmp.Diff(want, b.board(t, "🏆 Most points in Quarter 1")); diff != "" {
			t.Errorf("quarter board (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(map[string]bool{"Zezima": true}, b.hiscores.asked); diff != "" {
			t.Errorf("asked the real hiscores about (-want +got):\n%s", diff)
		}
		if b.discord.dms != 0 {
			t.Errorf("%d direct messages, want none", b.discord.dms)
		}

		// Removed in the middle of a week.
		b.jump("owner", "friday")
		letSchedulerRun()
		if got := b.board(t, skillTitle); len(got) != 10 {
			t.Errorf("Skill board before removing = %q, want 10 members", got)
		}
		wantContains(t, "reply", b.players("owner", "remove"), "Removed 12 test players")
		wantNoTestPlayers(t, b)
		wantContains(t, "second reply", b.players("owner", "remove"), "Removed 0 test players")
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantWeek(t, 4, "2027-01-17 00:00:00", database.PickedByMystery)
	})
}

// wantPointsLog checks what the last message with title in the log channel says
// about the points of Boss and Skill.
func wantPointsLog(t *testing.T, b *devBot, title string, want ...string) {
	t.Helper()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	var got []string
	for _, message := range b.discord.adminLog {
		if !strings.Contains(message, title) {
			continue
		}
		got = nil
		for line := range strings.Lines(message) {
			if strings.Contains(line, "points") {
				// Without the name of the boss or skill, which is random.
				emoji, _, _ := strings.Cut(line, " ")
				_, points, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " · ")
				got = append(got, emoji+" "+points)
			}
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("points in the last %q (-want +got):\n%s", title, diff)
	}
}

func TestAdminLogTellsWhoGotPoints(t *testing.T) {
	week := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name        string
		pointsStart time.Time
		players     bool
		paidBefore  bool // the bot crashed between the payout and the end of the week
		boss, skill string
	}{
		{"paid", week, true, false, "7 members got points", "8 members got points"},
		{"start not set", time.Time{}, true, false, "no points, because points have not started yet", ""},
		{"before the start", week.AddDate(0, 0, 7), true, false, "no points, because the first week that pays starts on Sunday 3 January 2027", ""},
		{"already paid", week, true, true, "no points, because the points of this week were already paid", ""},
		{"nobody reached the minimum", week, false, false, "no points, because nobody reached the minimum", ""},
	}
	for _, tt := range tests {
		if tt.skill == "" {
			tt.skill = tt.boss
		}
		t.Run(tt.name, func(t *testing.T) {
			runWithBoards(t, func(t *testing.T, b *devBot) {
				b.stop()
				b.pointsStart = tt.pointsStart
				b.start(t)
				if tt.players {
					b.players("owner", "add")
				}
				b.command("owner", "start")
				b.jump("owner", "friday")
				letSchedulerRun()
				if tt.paidBefore {
					for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
						if _, err := b.pointsService.PayWeek(t.Context(), b.event(t, eventType)); err != nil {
							t.Fatalf("PayWeek: %v", err)
						}
					}
				}
				b.jump("owner", "sunday")
				letSchedulerRun()
				wantPointsLog(t, b, "A new week started", "🎯 "+tt.boss, "📚 "+tt.skill)
			})
		})
	}
}

func wantPoints(t *testing.T, b *devBot, quarter string, want map[string]int) {
	t.Helper()
	scores, err := b.store.QuarterScores(t.Context(), "g1", quarter)
	if err != nil {
		t.Fatalf("QuarterScores: %v", err)
	}
	got := map[string]int{}
	for _, score := range scores {
		got[strings.TrimPrefix(score.DiscordUserID, "test:g1:")] = score.Points
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("points in %s (-want +got):\n%s", quarter, diff)
	}
}

// wantNoTestPlayers looks for test players in every table and on every board.
func wantNoTestPlayers(t *testing.T, b *devBot) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(filepath.Dir(b.clock), "dev.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	names := func(query string) []string {
		t.Helper()
		rows, err := db.Query(query)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			out = append(out, name)
		}
		return out
	}
	for _, table := range names(`SELECT name FROM sqlite_master WHERE type = 'table'`) {
		for _, column := range names(fmt.Sprintf(`SELECT name FROM pragma_table_info(%q)`, table)) {
			if left := names(fmt.Sprintf(`SELECT %q FROM %q WHERE %q LIKE '%%test:%%'`, column, table, column)); len(left) > 0 {
				t.Errorf("%s.%s still has %q", table, column, left)
			}
		}
	}
	if left := names(`SELECT id FROM snapshots WHERE account_id NOT IN (SELECT id FROM accounts)`); len(left) > 0 {
		t.Errorf("snapshots without an account: %q", left)
	}
	if left := names(`SELECT start_time FROM metric_weeks WHERE members_reached != 0`); len(left) > 0 {
		t.Errorf("weeks that still count test players: %q", left)
	}
	for _, message := range b.discord.messages(t, eventsName) {
		if len(message.embeds) > 1 && strings.Contains(render(message), "Ada") { // a finished card keeps its names
			t.Errorf("the weekly post still shows test players:\n%s", render(message))
		}
	}
}

func TestDevPlayersIsAdminOnly(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		wantContains(t, "reply", b.players("user", "add"), "you must be an administrator")
		letSchedulerRun() // the start makes the channels
		wantNoTestPlayers(t, b)
	})
}

func TestTestPlayersJoinBeforeAWeekRuns(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		wantContains(t, "reply", b.players("owner", "add"), "12 test players")
		wantContains(t, "/start reply", b.command("owner", "start"), "Competitions Started")
		b.jump("owner", "sunday")
		letSchedulerRun()
		if scores, err := b.store.QuarterScores(t.Context(), "g1", "2026-Q4"); err != nil || len(scores) == 0 {
			t.Errorf("QuarterScores() = %v, %v, want points for the test players", scores, err)
		}
	})
}

func TestAQuarterEndsWithItsBonus(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.players("owner", "add")
		b.command("owner", "start")
		for range 14 { // 3 January up to and including 4 April
			b.jump("owner", "sunday")
			letSchedulerRun()
		}
		if got := b.event(t, database.EventTypeBOTW).StartTime.Format(time.DateOnly); got != "2027-04-04" {
			t.Fatalf("the running week starts on %s, want 2027-04-04", got)
		}
		wantPoints(t, b, "2027-Q1", map[string]int{
			"Ada": 13*11000 + 30000, "Bram": 13*10500 + 20000, "Cleo": 13*9500 + 10000, "Dirk": 13 * 7500,
			"Eva": 91000, "Finn": 91000, "Gwen": 91000, "Hugo": 91000, "Jaap": 91000, "Kim": 13 * 2000,
		})
		wantContains(t, "first post of the quarter", b.discord.weeklyPost(t).content, "# Quarter 2, week 1 of 13\n",
			"🏆 Quarter 1: 🥇 **Ada** · 🥈 **Bram** · 🥉 **Cleo**")
		if got := b.board(t, "🏆 Most points in Quarter 2"); len(got) != 0 {
			t.Errorf("new quarter board = %q, want nobody", got)
		}
	})
}
