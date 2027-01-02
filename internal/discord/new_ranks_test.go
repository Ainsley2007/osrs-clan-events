package discord

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/database"
)

func (b *devBot) addAccount(t *testing.T, user, rsn string) {
	t.Helper()
	if err := b.store.SaveAccount(t.Context(), &database.Account{RSN: rsn, DiscordUserID: user, IsActive: true}); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
}

func TestNewRanksShareAMessage(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		for _, user := range []string{"ada", "bram", "cleo", "dirk", "eva"} {
			b.member(t, user, 0)
		}
		b.exec(t, `DELETE FROM accounts`)
		b.addAccount(t, "ada", "Ada Main")
		b.addAccount(t, "cleo", "cleo_1")
		b.addAccount(t, "cleo", "Cle`o*2")
		b.addAccount(t, "cleo", "Cleo 3")
		b.addAccount(t, "bram", "Bram Iron")
		b.addAccount(t, "eva", "Eva")
		b.pay(t, "eva", 40_000)
		b.startOfMinute(t)
		before := len(b.discord.rankPosts(t))
		b.pay(t, "dirk", 13_000)
		b.pay(t, "cleo", 13_000)
		b.pay(t, "bram", 13_000)
		b.pay(t, "ada", 40_000)
		b.exec(t, `UPDATE member_ranks SET rank = 2 WHERE discord_user_id = 'eva'`) // as after a correction
		b.exec(t, `DELETE FROM point_payouts WHERE discord_user_id = 'eva'`)
		letSchedulerRun()
		posts := b.discord.rankPosts(t)[before:]
		if len(posts) != 2 {
			t.Fatalf("%d posts, want one for those who went up and one for the lower rank", len(posts))
		}
		const want = "Give them in the game:\n\n**Ruby**\n`Ada Main` <@ada>\n\n**Emerald**\n`Bram Iron` <@bram>\n" +
			"`cleo_1`, `Cle'o*2` and `Cleo 3` <@cleo>\n<@dirk> has no account here, ask for the name"
		card := posts[0].embeds[0]
		if card.Title != "⬆️ 4 new ranks" || card.Description != want || card.Color != 0xE42C08 || card.Thumbnail != nil {
			t.Errorf("post = %q in %#x\n%s\nwant 4 new ranks in the color of Ruby\n%s", card.Title, card.Color, card.Description, want)
		}
		if posts[0].label != "Updated in game" {
			t.Errorf("button = %q", posts[0].label)
		}
		if lower := posts[1].embeds[0]; lower.Title != "⬇️ Lower rank: Emerald" || lower.Description != "<@eva> was Ruby\nGive `Eva` this rank in the game" || lower.Thumbnail == nil {
			t.Errorf("post about the lower rank = %+v, want the card with a picture", lower)
		}

		b.click("owner", true, posts[0])
		b.restart(t)
		letSchedulerRun()
		after := b.discord.rankPosts(t)[before:]
		if len(after) != 2 || after[0].button != "" || after[1].button == "" {
			t.Fatalf("posts after the click = %+v, want the same two, and only the lower rank with a button", after)
		}
		if got := after[0]; got.content != "✅ Updated in game by <@owner>" || got.embeds[0].Description != want {
			t.Errorf("post after the click = %+v, want its text to stay", got)
		}
	})
}

func TestTooManyNewRanksForOneMessage(t *testing.T) {
	const members = 200
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/roles/") {
				return fakeReply(r, http.StatusNoContent, "", nil), nil
			}
			return nil, nil
		}
		b.discord.mu.Unlock()
		for i := range members {
			user := fmt.Sprintf("m%d", i)
			b.member(t, user, 0)
			b.addAccount(t, user, fmt.Sprintf("Second acc %d", i))
		}
		b.startOfMinute(t)
		for i := range members {
			b.pay(t, fmt.Sprintf("m%d", i), 13_000)
		}
		letSchedulerRun()
		posts := b.discord.rankPosts(t)
		if len(posts) < 2 {
			t.Fatalf("%d posts, want more than one", len(posts))
		}
		lines, buttons := make(map[string]int), make(map[string]bool)
		for _, post := range posts {
			card := post.embeds[0]
			own := regexp.MustCompile("(?m)^`Acc (m\\d+)` and `Second acc \\d+` <@(m\\d+)>$").FindAllStringSubmatch(card.Description, -1)
			if want := fmt.Sprintf("⬆️ %d new ranks", len(own)); card.Title != want || !strings.HasPrefix(card.Description, "Give them in the game:\n\n**Emerald**\n`") {
				t.Errorf("post %q starts with %.60q, want the title %q", card.Title, card.Description, want)
			}
			if n := utf8.RuneCountInString(card.Description); n > 4096 {
				t.Errorf("a text of %d characters", n)
			}
			buttons[post.button] = true
			for _, line := range own {
				lines[line[1]]++
			}
		}
		if len(lines) != members || len(buttons) != len(posts) {
			t.Errorf("%d members in %d posts with %d buttons, want %d members and a button each", len(lines), len(posts), len(buttons), members)
		}
		for user, n := range lines {
			if n != 1 {
				t.Errorf("%s is in the posts %d times", user, n)
			}
		}
	})
}

// A member of a group gets another rank while the bot does not know whether the
// message arrived.
func TestAnotherRankWhileAGroupIsOnItsWay(t *testing.T) {
	for _, arrives := range []bool{true, false} {
		t.Run(fmt.Sprintf("arrives %v", arrives), func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.member(t, "cleo", 0)
				b.startOfMinute(t)
				b.pay(t, "user", 13_000)
				b.pay(t, "cleo", 13_000)
				b.loseAnswer(http.MethodPost, "/channels/logs/messages", arrives)
				time.Sleep(time.Minute)
				synctest.Wait()
				b.pay(t, "user", 30_000)
				letSchedulerRun()
				if arrives {
					b.wantRankPosts(t, twoEmeralds, "⬆️ New rank: Ruby\n<@user> was Emerald\nGive `Zezima` this rank in the game")
				} else {
					b.wantRankPosts(t, "⬆️ 2 new ranks\nGive them in the game:\n\n**Ruby**\n`Zezima` <@user>\n\n**Emerald**\n`Acc cleo` <@cleo>")
				}
			})
		})
	}
}

// The points of /addpoints come while a slow message is being sent.
func TestAddPointsWhileAGroupIsPosted(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "cleo", 0)
		b.startOfMinute(t)
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/channels/logs/messages") {
				time.Sleep(4 * time.Second)
			}
			return nil, nil
		}
		b.discord.mu.Unlock()
		b.pay(t, "user", 13_000)
		b.pay(t, "cleo", 13_000)
		for len(b.untold(t)) == 0 || b.untold(t)[0].PostKey == "" {
			time.Sleep(time.Second)
			synctest.Wait()
		}
		b.addPoints("user", -13_000)
		letSchedulerRun()
		b.wantRankPosts(t, twoEmeralds, userDown)
		b.wantRoles(t, "cleo: Emerald", "user: Sapphire")
	})
}

// Whoever leaves before the message is sent again is not in it, so the admins hear
// about them when they come back.
func TestWhoLeftAGroupIsAnnouncedLater(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "cleo", 0)
		b.member(t, "bram", 0)
		letSchedulerRun()
		tries := b.giveNoAnswer(func(method, _, body string) bool {
			return method == http.MethodPost && strings.Contains(body, rankDoneButton)
		})
		for _, user := range []string{"user", "cleo", "bram"} {
			b.pay(t, user, 13_000)
		}
		letSchedulerRun()
		if tries() == 0 {
			t.Fatal("no message was tried, so this test shows nothing")
		}
		b.discord.leave("bram")
		nextCheckOfEverybody()
		b.answerAgain()
		letSchedulerRun()
		b.wantRankPosts(t, twoEmeralds)
		letSchedulerRun()
		b.discord.comeBack("bram")
		nextCheckOfEverybody()
		letSchedulerRun()
		b.wantRankPosts(t, twoEmeralds, "⬆️ New rank: Emerald\n<@bram> was Sapphire\nGive `Acc bram` this rank in the game")
	})
}

func (b *devBot) untold(t *testing.T) []*database.MemberRank {
	t.Helper()
	members, err := b.store.UntoldMemberRanks(t.Context(), "g1")
	if err != nil {
		t.Fatalf("UntoldMemberRanks: %v", err)
	}
	return members
}

func TestAGroupWaitsForALogChannel(t *testing.T) {
	for _, tt := range []struct {
		name    string
		arrives bool
	}{{"arrived in the old one", true}, {"did not arrive", false}} {
		t.Run(tt.name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.member(t, "cleo", 0)
				b.startOfMinute(t)
				b.pay(t, "user", 13_000)
				b.pay(t, "cleo", 13_000)
				b.loseAnswer(http.MethodPost, "/channels/logs/messages", tt.arrives)
				time.Sleep(time.Minute)
				synctest.Wait()
				b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = "" })
				letSchedulerRun()
				b.restart(t)
				other := b.discord.add("other", "", discordgo.ChannelTypeGuildText).ID
				b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = other })
				letSchedulerRun()
				letSchedulerRun()
				inOld, inNew := len(b.discord.rankPosts(t)), 0
				for _, message := range b.discord.messages(t, "other") {
					if message.label != "" {
						inNew++
					}
				}
				if want := map[bool][2]int{true: {1, 0}, false: {0, 1}}[tt.arrives]; [2]int{inOld, inNew} != want {
					t.Errorf("%d posts in the old and %d in the new channel, want %v", inOld, inNew, want)
				}
				if left := b.untold(t); len(left) != 0 {
					t.Errorf("%d members wait, want none", len(left))
				}
			})
		})
	}
}

func TestRefusedGroupIsSentLater(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "cleo", 0)
		b.startOfMinute(t)
		refused := 0
		b.discord.setFail(func(method, path, _ string) (int, string) {
			if method != http.MethodPost || path != "/channels/logs/messages" {
				return 0, ""
			}
			refused++
			return http.StatusForbidden, missingPermissions
		})
		b.pay(t, "user", 13_000)
		b.pay(t, "cleo", 13_000)
		letSchedulerRun()
		letSchedulerRun()
		b.discord.setFail(nil)
		if refused == 0 {
			t.Fatal("nothing was refused, so this test shows nothing")
		}
		letSchedulerRun()
		letSchedulerRun()
		b.wantRankPosts(t, twoEmeralds)
	})
}

// The last thing the admins see is what they have to do.
func TestReminderAboutProofsComesAfterTheNewRanks(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(fmt.Sprintf("the first message fails %v", broken), func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.mustInitialize(t)
				b.member(t, "cleo", 0)
				b.startOfMinute(t)
				b.addProof(t, time.Now())
				b.pay(t, "user", 13_000)
				b.pay(t, "cleo", 13_000)
				if broken {
					failures := 3
					b.discord.mu.Lock()
					b.discord.intercept = func(r *http.Request) (*http.Response, error) {
						if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/channels/logs/messages") && failures > 0 {
							failures--
							return nil, errors.New("connection reset")
						}
						return nil, nil
					}
					b.discord.mu.Unlock()
				}
				b.jump("owner", "friday")
				b.jump("owner", "sunday")
				for range 5 {
					letSchedulerRun()
				}
				rank, reminder := -1, -1
				messages := b.discord.messages(t, "logs")
				for i, message := range messages {
					switch {
					case message.label != "":
						rank = i
					case len(message.embeds) == 1 && strings.Contains(message.embeds[0].Description, "waits for an admin"):
						reminder = i
					}
				}
				if rank < 0 || reminder != len(messages)-1 {
					t.Errorf("the new ranks are message %d and the reminder %d of %d, want the reminder last", rank, reminder, len(messages))
				}
			})
		})
	}
}
