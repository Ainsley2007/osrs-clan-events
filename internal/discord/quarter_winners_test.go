package discord

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
)

// playQuarter pays a member points in four weeks of quarter 4 of 2026, enough to
// win it.
func (b *devBot) playQuarter(t *testing.T, user string, points int) {
	t.Helper()
	b.member(t, user, 0)
	for i := range 4 {
		amount := 1
		if i == 0 {
			amount = points - 3
		}
		payout := &database.PointPayout{GuildID: "g1", DiscordUserID: user, Source: database.PointSourceBOTWMinimum, Amount: amount, Quarter: "2026-Q4", OnceKey: fmt.Sprintf("week %d", i)}
		if err := b.store.SavePointPayout(t.Context(), payout); err != nil {
			t.Fatalf("SavePointPayout: %v", err)
		}
	}
}

const winnersOfQ4 = "## 🏆 Winners of Quarter 4"

func (b *devBot) winnersPosts(t *testing.T) (posts []fakeMessage) {
	t.Helper()
	for _, message := range b.discord.messages(t, eventsName) {
		if message.container != "" {
			posts = append(posts, message)
		}
	}
	return posts
}

func TestWinnersOfAQuarter(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.playQuarter(t, "ada", 85_000)
		b.playQuarter(t, "bram", 72_500)
		b.playQuarter(t, "cleo", 72_500)
		b.playQuarter(t, "dirk", 10_000)
		b.command("owner", "start")
		b.jump("owner", "sunday")
		letSchedulerRun()

		posts := b.winnersPosts(t)
		if len(posts) != 1 {
			t.Fatalf("%d posts about the winners, want 1", len(posts))
		}
		const want = winnersOfQ4 + `
### 🥇 <@ada>
85,000 points · +30,000 extra
### 🥈 <@bram>
72,500 points · +20,000 extra
### 🥈 <@cleo>
72,500 points · +20,000 extra
-# Quarter 1 starts at zero. Everyone keeps their rank.`
		if diff := cmp.Diff(want, posts[0].container); diff != "" {
			t.Errorf("the winners (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"ada", "bram", "cleo"}, posts[0].notified); diff != "" {
			t.Errorf("who gets a notification (-want +got):\n%s", diff)
		}
		if posts[0].color != 0xFFD700 {
			t.Errorf("color = %#x, want gold", posts[0].color)
		}
		lines := b.eventsLines(t)
		if len(lines) != 3 || lines[1] != winnersOfQ4 || !strings.HasPrefix(lines[2], "# Quarter 1, week 1 of") {
			t.Errorf("the weekly channel = %q, want the winners between the old and the new week", lines)
		}

		before := b.eventsLines(t)
		b.restart(t)
		b.jump("owner", "sunday")
		letSchedulerRun()
		if after := b.eventsLines(t); len(after) != len(before)+1 || len(b.winnersPosts(t)) != 1 {
			t.Errorf("a week later the channel = %q, want one more week and the same winners", after)
		}
	})
}

func TestTestPlayersWinWithoutATag(t *testing.T) {
	message, notified := winnersMessage(competition.Quarter{Year: 2026, Number: 4}, []competition.QuarterWinner{
		{DiscordUserID: "test:g1:Ada", Points: 9000, Bonus: 30000, Place: 1}, {DiscordUserID: "user", Points: 8000, Bonus: 20000, Place: 2},
	})
	text := message.Components[0].(discordgo.Container).Components[0].(discordgo.TextDisplay).Content
	if strings.Contains(text, "<@dev") || !strings.Contains(text, "🥇 Ada\n") || !strings.Contains(text, "🥈 <@user>\n") {
		t.Errorf("text = %q, want a plain name for the test player", text)
	}
	if diff := cmp.Diff([]string{"user"}, notified); diff != "" {
		t.Errorf("who gets a notification (-want +got):\n%s", diff)
	}
}

func TestNoWinnersNoPost(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.pay(t, "user", 5_000) // only one week
		b.command("owner", "start")
		b.jump("owner", "sunday")
		letSchedulerRun()
		if lines := b.eventsLines(t); len(lines) != 2 || len(b.winnersPosts(t)) != 0 {
			t.Errorf("the weekly channel = %q, want only the two weeks", lines)
		}
	})
}

// A quarter that an older version closed keeps the default, so it gets no post.
func TestNoPostForAQuarterThatClosedBefore(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.playQuarter(t, "ada", 85_000)
		b.payQuarter(t, "ada", 30_000, "2026-Q3")
		b.exec(t, `INSERT OR REPLACE INTO settled_quarters (guild_id, quarter, settled_at) VALUES ('g1', '2026-Q3', '2026-10-04 00:01:00')`)
		b.restart(t)
		b.command("owner", "start")
		letSchedulerRun()
		if posts := b.winnersPosts(t); len(posts) != 0 {
			t.Errorf("posts about winners = %v, want none", posts)
		}
	})
}

func TestLostAnswerGivesNoSecondWinnersPost(t *testing.T) {
	for _, arrives := range []bool{true, false} {
		for _, restart := range []bool{true, false} {
			t.Run(fmt.Sprintf("arrives %v, restart %v", arrives, restart), func(t *testing.T) {
				runPaying(t, func(t *testing.T, b *devBot) {
					b.playQuarter(t, "ada", 85_000)
					b.command("owner", "start")
					b.loseAnswer(http.MethodPost, "/channels/"+b.guild(t).EventsChannelID+"/messages", arrives)
					b.jump("owner", "sunday")
					synctest.Wait()
					if restart {
						b.restart(t)
					}
					for range 3 {
						letSchedulerRun()
					}
					lines := b.eventsLines(t)
					if len(lines) != 3 || lines[1] != winnersOfQ4 || !strings.HasPrefix(lines[2], "# Quarter 1") {
						t.Errorf("the weekly channel = %q, want the winners once, above the new week", lines)
					}
				})
			})
		}
	}
}

func TestRefusedWinnersPostDoesNotHoldUpTheWeek(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.playQuarter(t, "ada", 85_000)
		b.command("owner", "start")
		messages := "/channels/" + b.guild(t).EventsChannelID + "/messages"
		b.discord.setFail(func(method, path, name string) (int, string) {
			if method == http.MethodPost && name == "" && path == messages {
				return http.StatusForbidden, missingPermissions
			}
			return 0, ""
		})
		b.jump("owner", "sunday")
		letSchedulerRun()
		if lines := b.eventsLines(t); len(lines) != 2 || !strings.HasPrefix(lines[1], "# Quarter 1") {
			t.Errorf("the weekly channel = %q, want the new week without the winners", lines)
		}
		b.discord.setFail(nil)
		letSchedulerRun()
		letSchedulerRun()
		if posts := b.winnersPosts(t); len(posts) != 1 {
			t.Errorf("%d posts about the winners after the refusal, want 1", len(posts))
		}
	})
}
