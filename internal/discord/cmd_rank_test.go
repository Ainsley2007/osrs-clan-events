package discord

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/ranks"

	"github.com/bwmarrin/discordgo"
)

// rank runs /rank and returns the answer: the card, or the text without one.
func (b *devBot) rank(t *testing.T, user string) (title, text string, card *discordgo.MessageEmbed) {
	t.Helper()
	reply := b.command(user, "rank")
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	answer := b.discord.cards[len(b.discord.cards)-1]
	if answer.Flags != discordgo.MessageFlagsEphemeral {
		t.Errorf("the answer to %s is not private", user)
	}
	if len(answer.Embeds) == 0 {
		return "", reply, nil
	}
	return answer.Embeds[0].Title, answer.Embeds[0].Description, answer.Embeds[0]
}

// runPaying is runDevBot in a week that pays, in quarter 4 of 2026.
func runPaying(t *testing.T, test func(t *testing.T, b *devBot)) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.pointsStart = time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
		b.start(t)
		test(t, b)
	})
}

func (b *devBot) payQuarter(t *testing.T, user string, points int, quarter string) {
	t.Helper()
	if err := b.store.SavePointPayout(t.Context(), &database.PointPayout{GuildID: "g1", DiscordUserID: user, Source: database.PointSourceBOTWMinimum, Amount: points, Quarter: quarter}); err != nil {
		t.Fatalf("SavePointPayout: %v", err)
	}
}

func TestRankCommand(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		for i := range 3 {
			b.member(t, fmt.Sprintf("m%d", i), 40_000)
		}
		b.payQuarter(t, "user", 60_500, "2026-Q3")
		b.pay(t, "user", 31_000)
		title, text, card := b.rank(t, "user")
		const want = "**91,500 points**\n▰▰▰▱▱▱▱▱▱▱\n33,500 to go to **Dragonstone**\n\n" +
			"🏆 Quarter 4: 4th place, 31,000 points"
		if title != "Your rank: Diamond" || text != want || card.Color != 0x9EE7FF || card.Thumbnail == nil {
			t.Errorf("answer = %q\n%s\nwant\n%s", title, text, want)
		}

		title, text, _ = b.rank(t, "guest")
		if title != "Your rank: Sapphire" || text != "**0 points**\n▱▱▱▱▱▱▱▱▱▱\n12,500 to go to **Emerald**\n\n🏆 Quarter 4: no points yet" {
			t.Errorf("answer to someone without points = %q\n%s", title, text)
		}
		if options := b.handlers["rank"].Definition.Options; len(options) != 0 {
			t.Errorf("/rank has %d options, want none for someone else", len(options))
		}
	})
}

// The card also shows how you do this week.
func TestRankCommandShowsYourWeek(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.stop()
		const top = "**0 points**\n▱▱▱▱▱▱▱▱▱▱\n12,500 to go to **Emerald**\n\n"
		const noPoints = "🏆 Quarter 4: no points yet"
		check := func(what, user string, lines ...string) {
			t.Helper()
			title, text, card := b.rank(t, user)
			if title != "Your rank: Sapphire" || card.Footer == nil || card.Footer.Text != "More points: /submit-pb and /submit-split" {
				t.Errorf("%s: title %q, footer %+v", what, title, card.Footer)
			}
			wantText(t, what, text, top+strings.Join(lines, "\n"))
		}
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			if event, err := b.store.ActiveEvent(t.Context(), "g1", eventType); err == nil {
				if err := b.store.DeactivateEvent(t.Context(), event.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
		check("nothing runs", "user", noPoints)

		start := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
		boss := addEvent(t, b.store, database.EventTypeBOTW, "Dagannoth Kings", start)
		const noAccount = "🎯 Boss and skill: no account yet, add one with `/accounts`"
		check("only the boss runs", "user", "🎯 Dagannoth Kings: 0 of 10 kills", noPoints)
		skill := addEvent(t, b.store, database.EventTypeSOTW, "Fishing", start)
		check("nothing yet", "user", "🎯 Dagannoth Kings: 0 of 10 kills", "📚 Fishing: 0 of 50K XP", noPoints)
		check("no account", "guest", noAccount, noPoints)

		addMember(t, b.store, "low", boss.ID, map[string]int64{"Low 1": 4, "Low 2": 5})
		addMember(t, b.store, "low", skill.ID, map[string]int64{"Low 3": 9_000, "Low 4": 40_999})
		check("two accounts below the goal", "low", "🎯 Dagannoth Kings: 9 of 10 kills", "📚 Fishing: 49K of 50K XP", noPoints)

		addMember(t, b.store, "best", boss.ID, map[string]int64{"Best": 70})
		addMember(t, b.store, "high", boss.ID, map[string]int64{"High 1": 60, "High 2": 2})
		addMember(t, b.store, "high", skill.ID, map[string]int64{"High 3": 857_900})
		check("goal reached", "high", "🎯 Dagannoth Kings: goal reached, 62 kills, 2nd place", "📚 Fishing: goal reached, 857K XP, 1st place", noPoints)

		if err := b.store.DeactivateEvent(t.Context(), boss.ID); err != nil {
			t.Fatal(err)
		}
		check("only the skill runs", "high", "📚 Fishing: goal reached, 857K XP, 1st place", noPoints)

		b.pointsStart = time.Time{}
		b.build(t)
		check("warm-up week", "low", "📚 Fishing: 49K of 50K XP", "Points for the boss and the skill start later")
	})
}

func TestRankCommandAtEveryBorder(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		check := func(points int, rank, wantText string) {
			t.Helper()
			user := fmt.Sprintf("m%d", points)
			b.member(t, user, points)
			title, text, _ := b.rank(t, user)
			if title != "Your rank: "+rank || !strings.Contains(text, wantText) {
				t.Errorf("%d points: %q\n%s\nwant %s with\n%s", points, title, text, rank, wantText)
			}
		}
		const empty, full = "▱▱▱▱▱▱▱▱▱▱\n", "▰▰▰▰▰▰▰▰▰▱\n"
		for i, rank := range ranks.All {
			if i > 0 {
				check(rank.Points-1, ranks.All[i-1].Name, full+"1 to go to **"+rank.Name+"**\n")
			}
			if i < len(ranks.All)-1 {
				next := ranks.All[i+1]
				check(rank.Points, rank.Name, empty+formatNumber(int64(next.Points-rank.Points))+" to go to **"+next.Name+"**\n")
			}
		}
		const highest = " points**\nYou have the highest rank\n\n🏆"
		check(1_312_500, "Myth", "**1,312,500"+highest)
		check(5_000_000, "Myth", "**5,000,000"+highest)
		check(-500, "Sapphire", "**-500 points**\n"+empty+"13,000 to go to **Emerald**\n\n🏆 Quarter 4: no points yet")
		check(1, "Sapphire", "**1 point**\n")
		check(12_500-1_250, "Sapphire", full)
		check(12_500-1_251, "Sapphire", "▰▰▰▰▰▰▰▰▱▱\n")
	})
}

// A rank that got more expensive stays, also with fewer points than it asks.
func TestRankCommandAfterAHigherPrice(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.pay(t, "user", 40_000)
		letSchedulerRun()
		changeList(t, func(list []ranks.Rank) { list[2].Points = 50_000 })
		letSchedulerRun()
		title, text, _ := b.rank(t, "user")
		if title != "Your rank: Ruby" || !strings.Contains(text, "▱▱▱▱▱▱▱▱▱▱\n35,000 to go to **Diamond**") {
			t.Errorf("answer = %q\n%s", title, text)
		}
	})
}

func TestRankCommandShowsTheQuarter(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		quarter := func(user string) string {
			t.Helper()
			_, text, _ := b.rank(t, user)
			return text[strings.LastIndex(text, "\n")+1:]
		}
		b.payQuarter(t, "user", 100, "2026-Q3")
		if got := quarter("user"); got != "🏆 Quarter 4: no points yet" {
			t.Errorf("without points in this quarter: %q", got)
		}
		for place := 1; place <= 22; place++ {
			b.member(t, fmt.Sprintf("m%d", place), 10_000-place)
		}
		for place, want := range map[int]string{1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th", 13: "13th", 21: "21st", 22: "22nd"} {
			if got := quarter(fmt.Sprintf("m%d", place)); got != fmt.Sprintf("🏆 Quarter 4: %s place, 9,%03d points", want, 1000-place) {
				t.Errorf("place %d: %q, want %s", place, got, want)
			}
		}
		b.pay(t, "m2", 1)
		for user, want := range map[string]string{"m1": "1st", "m2": "1st", "m3": "3rd"} {
			if got := quarter(user); !strings.Contains(got, " "+want+" place") {
				t.Errorf("%s after a shared first place: %q, want %s", user, got, want)
			}
		}
	})
}

func TestRankCommandBeforeThePointsStart(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		if _, text, _ := b.rank(t, "user"); !strings.HasPrefix(text, "**0 points**\n") || !strings.HasSuffix(text, "\n\nPoints for the boss and the skill start later") {
			t.Errorf("without a start: %s", text)
		}
		b.stop()
		b.pointsStart = time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
		b.start(t)
		if _, text, _ := b.rank(t, "user"); !strings.HasSuffix(text, fmt.Sprintf("\n\nPoints for the boss and the skill start <t:%d:R>", b.pointsStart.Unix())) {
			t.Errorf("with a start: %s", text)
		}
	})
}

func TestRankCommandWithoutARefusedPicture(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
				return fakeReply(r, http.StatusBadRequest, `{"message":"Invalid Form Body","code":50035}`, nil), nil
			}
			return nil, nil
		}
		b.discord.mu.Unlock()
		if title, text, card := b.rank(t, "user"); title != "Your rank: Sapphire" || card.Thumbnail != nil || !strings.Contains(text, "0 points") {
			t.Errorf("answer = %q\n%s", title, text)
		}
	})
}

func TestRankCommandRepairsOnlyTheRolesOfThatMember(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "other", 0)
		letSchedulerRun()
		role := b.rankRole(t, 1)
		b.discord.giveByHand("user")
		b.discord.giveByHand("other")
		b.discord.takeRoleChanges()
		letSchedulerRun()
		b.wantRoleChanges(t)
		b.rank(t, "user")
		letSchedulerRun()
		b.wantRoleChanges(t, "+"+role.Name+" user")
	})
}
