package discord

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/database"
	"osrs-events/internal/ranks"
)

// rankPosts returns the posts about changes of rank in the log channel.
func (d *fakeDiscord) rankPosts(t *testing.T) []fakeMessage {
	t.Helper()
	return slices.DeleteFunc(d.messages(t, "logs"), func(m fakeMessage) bool { return m.label == "" })
}

func (b *devBot) wantRankPosts(t *testing.T, want ...string) []fakeMessage {
	t.Helper()
	posts := b.discord.rankPosts(t)
	var got []string
	for _, post := range posts {
		got = append(got, post.embeds[0].Title+"\n"+post.embeds[0].Description)
	}
	wantText(t, "rank-up posts", strings.Join(got, "\n"), want...)
	return posts
}

func emeraldPost(user, account string) string {
	return fmt.Sprintf("⬆️ New rank: Emerald\n<@%s> went from Sapphire to **Emerald**.\n**In the game:** give `%s` the rank Emerald.", user, account)
}

// click clicks the button on a post, as an admin or as a member.
func (b *devBot) click(user string, admin bool, post fakeMessage) {
	member := &discordgo.Member{User: &discordgo.User{ID: user}, Permissions: discordgo.PermissionSendMessages}
	if admin {
		member.Permissions |= discordgo.PermissionAdministrator
	}
	b.interactionCreate(b.session, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "click-" + post.id, AppID: "app", Token: "tok", GuildID: "g1", Type: discordgo.InteractionMessageComponent,
		Member: member, Data: discordgo.MessageComponentInteractionData{CustomID: post.button, ComponentType: discordgo.ButtonComponent},
	}})
}

func TestRankUpPost(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		if err := b.store.SaveAccount(t.Context(), &database.Account{RSN: "Zezima 2", DiscordUserID: "user", IsActive: true}); err != nil {
			t.Fatal(err)
		}
		letSchedulerRun()
		b.wantRankPosts(t)
		b.pay(t, "user", 5_000)
		letSchedulerRun()
		b.wantRankPosts(t)

		// Boss, Skill and quarter bonus in one minute, over two ranks.
		b.pay(t, "user", 8_000)
		b.pay(t, "user", 3_500)
		b.pay(t, "user", 30_000)
		letSchedulerRun()
		ruby := "⬆️ New rank: Ruby\n<@user> went from Sapphire to **Ruby**.\n**In the game:** give `Zezima` and `Zezima 2` the rank Ruby."
		posts := b.wantRankPosts(t, ruby)
		png, _ := ranks.Get(3).PNG()
		if post := posts[0]; !bytes.Equal(post.file, png) || post.embeds[0].Color != 0xE42C08 || post.embeds[0].Thumbnail == nil {
			t.Errorf("post = %+v, want the picture and the color of Ruby", post)
		}
		if n := len(posts[0].nonce); n > 25 {
			t.Errorf("nonce of %d characters, want at most 25", n)
		}
		if card := posts[0].embeds[0]; strings.Contains(card.Description, "oints") || strings.Contains(card.Description, "46") {
			t.Errorf("%q shows points", card.Description)
		}

		b.addPoints("user", -20_000)
		letSchedulerRun()
		lower := "⬇️ Rank taken back: Emerald\n<@user> went from Ruby back to **Emerald**.\n**In the game:** give `Zezima` and `Zezima 2` the rank Emerald."
		b.wantRankPosts(t, ruby, lower)

		// Up and down again within a minute is not a change.
		b.pay(t, "user", 500_000)
		b.pay(t, "user", -500_000)
		letSchedulerRun()
		b.command("user", "exit")
		letSchedulerRun()
		b.command("user", "add", &discordgo.ApplicationCommandInteractionDataOption{Name: "rsn", Type: discordgo.ApplicationCommandOptionString, Value: "Zezima"})
		letSchedulerRun()
		b.restart(t)
		b.wantRankPosts(t, ruby, lower)

		// Without an account, and in the minute of signing up.
		b.command("user", "remove", &discordgo.ApplicationCommandInteractionDataOption{Name: "rsn", Type: discordgo.ApplicationCommandOptionString, Value: "Zezima"})
		b.addPoints("user", 50_000)
		letSchedulerRun()
		diamond := "⬆️ New rank: Diamond\n<@user> went from Emerald to **Diamond**.\n**In the game:** set the rank Diamond."
		b.wantRankPosts(t, ruby, lower, diamond)
		b.command("new", "add", &discordgo.ApplicationCommandInteractionDataOption{Name: "rsn", Type: discordgo.ApplicationCommandOptionString, Value: "Newbie"})
		b.addPoints("new", 12_500)
		letSchedulerRun()
		b.wantRankPosts(t, ruby, lower, diamond, emeraldPost("new", "Newbie"))
	})
}

func TestRankUpIsPostedExactlyOnce(t *testing.T) {
	send, look := func(r *http.Request) bool {
		return r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/channels/logs/messages")
	}, func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/channels/logs/messages")
	}
	for _, tt := range []struct {
		name    string
		arrives bool
		times   int
		restart bool
	}{
		{"answer lost", true, 1, false},
		{"answer lost and restart", true, 1, true},
		{"answer lost for an hour", true, 60, true},
		{"Discord down", false, 1, false},
		{"Discord down for an hour", false, 60, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.skipRanksLine(t)
				letSchedulerRun()
				failures := 0
				b.discord.mu.Lock()
				b.discord.intercept = func(r *http.Request) (*http.Response, error) {
					if failures >= tt.times || !send(r) && !look(r) {
						return nil, nil
					}
					failures++
					if tt.arrives && send(r) {
						data := new(bytes.Buffer)
						_, _ = data.ReadFrom(r.Body)
						b.discord.answer(r, "/channels/logs/messages", data.Bytes())
					}
					return nil, errors.New("connection reset")
				}
				b.discord.mu.Unlock()
				b.pay(t, "user", 13_000)
				letSchedulerRun()
				for range 130 { // other messages in the channel
					b.logAction(t.Context(), "g1", "something else")
				}
				if tt.restart {
					b.stop()
					b.start(t)
				}
				time.Sleep(2 * time.Hour)
				synctest.Wait()
				if failures != tt.times {
					t.Fatalf("%d requests failed, want %d", failures, tt.times)
				}
				b.wantRankPosts(t, emeraldPost("user", "Zezima"))

				b.pay(t, "user", 30_000)
				letSchedulerRun()
				if n := len(b.discord.rankPosts(t)); n != 2 {
					t.Errorf("%d posts after the next rank-up, want 2", n)
				}
			})
		})
	}
}

// The bot does not know that its post arrived, and an admin is faster.
func TestClickOnAPostThatTheBotDoesNotKnow(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		letSchedulerRun()
		b.pay(t, "user", 13_000)
		b.loseAnswer(http.MethodPost, "/channels/logs/messages", true)
		time.Sleep(time.Minute)
		synctest.Wait()
		posts := b.discord.rankPosts(t)
		if len(posts) != 1 {
			t.Fatalf("%d posts, want 1", len(posts))
		}
		b.click("owner", true, posts[0])
		time.Sleep(20 * time.Minute)
		synctest.Wait()
		b.wantRankPosts(t, emeraldPost("user", "Zezima"))
	})
}

// startOfMinute waits until the round of this minute is over.
func (b *devBot) startOfMinute(t *testing.T) {
	t.Helper()
	letSchedulerRun()
	b.skipRanksLine(t)
	b.discord.takeAdminLog()
	b.discord.takeRoleChanges()
}

// waitSeconds is too short for the round of the next minute.
func waitSeconds() {
	time.Sleep(5 * time.Second)
	synctest.Wait()
}

const (
	userUp   = "⬆️ New rank: Emerald\n<@user> went from Sapphire to **Emerald**.\n**In the game:** give `Zezima` the rank Emerald."
	userDown = "⬇️ Rank taken back: Sapphire\n<@user> went from Emerald back to **Sapphire**.\n**In the game:** give `Zezima` the rank Sapphire."
)

func TestAddPointsShowsTheRankRightAway(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.startOfMinute(t)
		var order []string
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Path, "/interactions/"):
				time.Sleep(time.Second) // Discord is slow with the answer
				order = append(order, "answer")
			case strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/"):
				order = append(order, "post")
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/channels/logs/messages"):
				time.Sleep(time.Second)
				order = append(order, "line")
			case r.Method == http.MethodPut:
				order = append(order, "role")
			}
			return nil, nil
		}
		b.discord.mu.Unlock()

		b.addPoints("user", 13_000)
		waitSeconds()
		b.wantRankPosts(t, userUp)
		b.wantRoles(t, "user: Emerald")
		b.addPoints("user", -13_000)
		waitSeconds()
		b.wantRankPosts(t, userUp, userDown)
		b.wantRoles(t, "user: Sapphire")
		if want := []string{"answer", "line", "post", "role", "answer", "line", "post", "role"}; !slices.Equal(order, want) {
			t.Errorf("order = %q, want %q", order, want)
		}

		letSchedulerRun()
		b.restart(t)
		b.wantRankPosts(t, userUp, userDown)
	})
}

// Neither slow boards nor a refused line about the points holds up the post.
func TestAddPointsPostsTheRankDespiteOtherTrouble(t *testing.T) {
	isLine := func(r *http.Request) bool {
		return r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/channels/logs/messages")
	}
	isBoard := func(r *http.Request) bool {
		return r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/messages/")
	}
	for _, tt := range []struct {
		name    string
		trouble func(r *http.Request) bool
		takes   time.Duration
	}{
		{"boards slow", isBoard, 8 * time.Second},
		{"boards refused", isBoard, 0},
		{"line refused", isLine, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runWithBoards(t, func(t *testing.T, b *devBot) {
				b.mustInitialize(t)
				b.command("owner", "start")
				b.startOfMinute(t)
				var posted time.Time
				troubles := 0
				b.discord.mu.Lock()
				b.discord.intercept = func(r *http.Request) (*http.Response, error) {
					if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
						posted = time.Now()
						return nil, nil
					}
					if !tt.trouble(r) {
						return nil, nil
					}
					troubles++
					time.Sleep(tt.takes)
					return fakeReply(r, http.StatusForbidden, missingPermissions, nil), nil
				}
				b.discord.mu.Unlock()
				began := time.Now()
				b.addPoints("user", 13_000)
				waitSeconds()
				if troubles == 0 {
					t.Fatal("no request had trouble, so this test shows nothing")
				}
				b.wantRankPosts(t, userUp)
				if took := posted.Sub(began); took > 3*time.Second {
					t.Errorf("the post came after %v", took)
				}
			})
		})
	}
}

func TestAddPointsWithoutAnotherRankAsksDiscordNothing(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.startOfMinute(t)
		requests := 0
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/guilds/g1") || strings.Contains(r.URL.Path, "/roles") || strings.Contains(r.URL.Path, "/members/") {
				requests++
			}
			return nil, nil
		}
		b.discord.mu.Unlock()
		b.addPoints("user", 100)
		b.addPoints("user", -100)
		letSchedulerRun()
		b.wantRankPosts(t)
		if requests != 2 { // each command looks up whether the user is an admin
			t.Errorf("%d requests, want none for the ranks", requests-2)
		}
	})
}

func TestAddPointsTwiceInARow(t *testing.T) {
	const emeraldToRuby = "⬆️ New rank: Ruby\n<@user> went from Emerald to **Ruby**.\n**In the game:** give `Zezima` the rank Ruby."
	const sapphireToRuby = "⬆️ New rank: Ruby\n<@user> went from Sapphire to **Ruby**.\n**In the game:** give `Zezima` the rank Ruby."
	for _, tt := range []struct {
		name          string
		first, second int
		want          [][]string // one of these
		role          string
	}{
		{"up and up", 13_000, 30_000, [][]string{{userUp, emeraldToRuby}, {sapphireToRuby}}, "Ruby"},
		{"up and down", 13_000, -13_000, [][]string{{userUp, userDown}, nil}, "Sapphire"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.startOfMinute(t)
				b.addPoints("user", tt.first)
				b.addPoints("user", tt.second)
				waitSeconds()
				check := func(when string) {
					t.Helper()
					var got []string
					for _, post := range b.discord.rankPosts(t) {
						got = append(got, post.embeds[0].Title+"\n"+post.embeds[0].Description)
					}
					if !slices.ContainsFunc(tt.want, func(want []string) bool { return slices.Equal(got, want) }) {
						t.Errorf("%s: posts = %q, want one of %q", when, got, tt.want)
					}
					b.wantRoles(t, "user: "+tt.role)
				}
				check("within seconds")
				letSchedulerRun()
				check("a minute later")
			})
		})
	}
}

// slowRankPosts lets every rank-up post take some seconds. It returns how many
// began, and the most that were on their way at the same time.
func (b *devBot) slowRankPosts(takes time.Duration) (began, most *int) {
	began, most = new(int), new(int)
	busy := 0
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	b.discord.intercept = func(r *http.Request) (*http.Response, error) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			return nil, nil
		}
		*began++
		busy++
		defer func() { busy-- }()
		*most = max(*most, busy)
		select {
		case <-time.After(takes):
			return nil, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return began, most
}

func TestAddPointsWhileARoundRuns(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "other", 0)
		b.startOfMinute(t)
		began, most := b.slowRankPosts(6 * time.Second)
		b.addPoints("other", 13_000)
		time.Sleep(time.Second)
		synctest.Wait()
		if *began != 1 {
			t.Fatalf("%d posts began, want the round of the first command to run", *began)
		}
		b.addPoints("user", 13_000)
		time.Sleep(15 * time.Second) // the rest of both rounds
		synctest.Wait()
		b.wantRankPosts(t, emeraldPost("other", "Acc other"), userUp)
		b.wantRoles(t, "other: Emerald", "user: Emerald")
		letSchedulerRun()
		b.wantRankPosts(t, emeraldPost("other", "Acc other"), userUp)
		if *most != 1 {
			t.Errorf("%d posts at the same time, want one round at a time", *most)
		}
	})
}

// The change comes while the bot sends the post about the one before.
func TestAddPointsWhileThatMemberIsPosted(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.startOfMinute(t)
		b.slowRankPosts(4 * time.Second)
		b.addPoints("user", 13_000)
		time.Sleep(time.Second)
		b.addPoints("user", -13_000)
		time.Sleep(15 * time.Second)
		synctest.Wait()
		b.wantRankPosts(t, userUp, userDown)
		b.wantRoles(t, "user: Sapphire")
	})
}

func TestStopDuringTheRoundOfAddPoints(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.startOfMinute(t)
		began, _ := b.slowRankPosts(8 * time.Second)
		b.addPoints("user", 13_000)
		time.Sleep(time.Second)
		synctest.Wait()
		if *began != 1 {
			t.Fatalf("%d posts began, want 1", *began)
		}
		stopping := time.Now()
		b.stop()
		if took := time.Since(stopping); took > time.Second {
			t.Errorf("the bot took %v to stop", took)
		}
		b.discord.mu.Lock()
		b.discord.intercept = nil
		b.discord.mu.Unlock()
		b.start(t)
		letSchedulerRun()
		b.wantRankPosts(t, userUp)
		b.wantRoles(t, "user: Emerald")
	})
}

func TestRankUpsWaitForALogChannel(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = "" })
		letSchedulerRun()
		b.pay(t, "user", 13_000)
		letSchedulerRun()
		b.pay(t, "user", 30_000)
		letSchedulerRun()
		b.restart(t)
		b.wantRankPosts(t)
		b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = "logs" })
		letSchedulerRun()
		posts := b.wantRankPosts(t, "⬆️ New rank: Ruby\n<@user> went from Sapphire to **Ruby**.\n**In the game:** give `Zezima` the rank Ruby.")
		wantContains(t, "admin log", strings.Join(b.discord.takeAdminLog(), "\n"), ranksLine)

		// The admins choose another channel: old posts keep working.
		other := b.discord.add("other", "", discordgo.ChannelTypeGuildText).ID
		b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = other })
		b.pay(t, "user", 40_000)
		letSchedulerRun()
		if n := len(b.discord.messages(t, "other")); n != 1 {
			t.Errorf("%d posts in the new channel, want 1", n)
		}
		b.click("owner", true, posts[0])
		if got := b.discord.rankPosts(t)[0]; got.button != "" {
			t.Error("the button of the old post does not work")
		}
	})
}

func TestDoneButton(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		letSchedulerRun()
		b.pay(t, "user", 13_000)
		letSchedulerRun()
		b.restart(t)
		post := b.discord.rankPosts(t)[0]
		if post.label != "Updated in game" {
			t.Errorf("button = %q", post.label)
		}

		b.click("user", false, post)
		if got := b.discord.cards[len(b.discord.cards)-1]; got.Flags != discordgo.MessageFlagsEphemeral || !strings.Contains(got.Content, "Only administrators") {
			t.Errorf("answer to a member = %+v, want a private refusal", got)
		}
		if got := b.discord.rankPosts(t)[0]; got.button == "" || got.content != "" {
			t.Errorf("post after the click of a member = %+v, want no change", got)
		}

		b.click("admin1", true, post)
		b.click("admin2", true, post) // at the same moment
		got := b.discord.rankPosts(t)[0]
		if got.button != "" || got.content != "✅ Updated in game by <@admin2>" && got.content != "✅ Updated in game by <@admin1>" {
			t.Errorf("post after the clicks = %q with button %q", got.content, got.button)
		}
		if len(got.embeds) != 1 || got.embeds[0].Title != post.embeds[0].Title {
			t.Error("the card is gone")
		}
	})
}

// A post of the version before has another text on its button.
func TestOldDoneButtonStillWorks(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.discord.mu.Lock()
		logs := b.discord.channelNamed("logs")
		logs.messages = append(logs.messages, &fakeMessage{id: b.discord.newID(), author: "bot", nonce: "OLDKEY", label: "Done in game", button: "rank-done:OLDKEY",
			embeds: []*discordgo.MessageEmbed{{Title: "⬆️ New rank: Emerald"}}})
		b.discord.mu.Unlock()
		b.click("owner", true, b.discord.rankPosts(t)[0])
		if got := b.discord.rankPosts(t)[0]; got.button != "" || got.content != "✅ Updated in game by <@owner>" || len(got.embeds) != 1 {
			t.Errorf("post after the click = %+v, want the new text, no button and the card", got)
		}
	})
}

func TestRefusedPictureIsLeftOut(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		letSchedulerRun()
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
				return fakeReply(r, http.StatusForbidden, missingPermissions, nil), nil
			}
			return nil, nil
		}
		b.discord.mu.Unlock()
		b.pay(t, "user", 13_000)
		letSchedulerRun()
		posts := b.wantRankPosts(t, emeraldPost("user", "Zezima"))
		if posts[0].embeds[0].Thumbnail != nil || posts[0].button == "" {
			t.Errorf("post = %+v, want no picture but a button", posts[0])
		}
	})
}

// A whole round of the dev bot: test players, a jump to Sunday, rank-ups.
func TestRanksPlayAWholeRoundInDevMode(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		b.players("owner", "add")
		letSchedulerRun()
		for range 3 {
			b.jump("owner", "sunday")
			letSchedulerRun()
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		var titles []string
		for _, post := range b.discord.rankPosts(t) {
			titles = append(titles, post.embeds[0].Title+" "+post.embeds[0].Description)
		}
		slices.Sort(titles)
		log := strings.Join(titles, "\n")
		wantContains(t, "posts", log, "Ada went from Sapphire to **Emerald**.\n**In the game:** give `Ada` the rank Emerald.",
			"Jaap went from Sapphire", "give `Jaap` and `Jaap 2` the rank")
		if len(titles) != 9 || strings.Contains(log, "test:") {
			t.Errorf("%d posts, want one for each test player over 12,500 points, by name:\n%s", len(titles), log)
		}
		for _, change := range b.discord.takeRoleChanges() {
			if strings.Contains(change, "test:") {
				t.Errorf("the bot asked Discord about a test player: %s", change)
			}
		}
		wantContains(t, "reply", b.players("owner", "remove"), "Removed 12 test players")
		wantNoTestPlayers(t, b)
	})
}

// 60 members rank up in a week change while Discord is slow or limits the roles.
func TestManyRankUpsDelayNothing(t *testing.T) {
	const members = 60
	for name, trouble := range map[string]func(requests int, r *http.Request) *http.Response{
		"slow": func(int, *http.Request) *http.Response {
			time.Sleep(4 * time.Second)
			return nil
		},
		"limits": func(requests int, r *http.Request) *http.Response {
			if requests%10 != 0 {
				return nil
			}
			return fakeReply(r, http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":45,"global":false}`,
				map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset-After": "45"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			runWithBoards(t, func(t *testing.T, b *devBot) {
				b.mustInitialize(t)
				b.command("user", "exit")
				for i := range members {
					b.member(t, fmt.Sprintf("m%d", i), 0)
				}
				b.command("owner", "start")
				time.Sleep(5 * time.Minute)
				b.jump("owner", "friday")
				time.Sleep(2 * time.Minute)
				for i := range members {
					b.pay(t, fmt.Sprintf("m%d", i), 20_000)
				}
				b.discord.takeAdminLog()
				requests := 0
				b.discord.mu.Lock()
				b.discord.intercept = func(r *http.Request) (*http.Response, error) {
					isRank := strings.Contains(r.URL.Path, "/roles") || strings.Contains(r.URL.Path, "/members/m") ||
						strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/")
					if !isRank {
						return nil, nil
					}
					requests++
					return trouble(requests, r), nil
				}
				b.discord.mu.Unlock()
				time.Sleep(90 * time.Second) // the bot is busy with the ranks

				b.jump("owner", "sunday")
				letSchedulerRun()
				b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByMystery)
				wantContains(t, "weekly post", b.discord.weeklyPost(t).content, "# Quarter 1, week 1 of 13")
				for _, poll := range b.discord.polls {
					if !poll.ended {
						t.Error("a poll was not closed in time")
					}
				}
				if len(b.discord.rankPosts(t)) >= members {
					t.Fatal("the ranks are done already, so this test shows nothing")
				}
				began := time.Now()
				b.addPoints("m7", 100_000)
				b.command("m8", "add", &discordgo.ApplicationCommandInteractionDataOption{Name: "rsn", Type: discordgo.ApplicationCommandOptionString, Value: "Another"})
				if took := time.Since(began); took > 2*time.Second {
					t.Errorf("two commands took %v", took)
				}

				time.Sleep(40 * time.Minute)
				synctest.Wait()
				for i := range members {
					want := "Emerald"
					if i == 7 {
						want = "Diamond"
					}
					b.wantRoles(t, fmt.Sprintf("m%d: %s", i, want))
				}
				posts := map[string]int{}
				for _, post := range b.discord.rankPosts(t) {
					posts[strings.Split(post.embeds[0].Description, " ")[0]]++
				}
				for user, n := range posts {
					if n > 1 && user != "<@m7>" {
						t.Errorf("%d posts about %s, want 1", n, user)
					}
				}
				if len(posts) != members {
					t.Errorf("posts about %d members, want %d", len(posts), members)
				}
				if log := strings.Join(b.discord.takeAdminLog(), "\n"); strings.Contains(log, "⚠️") {
					t.Errorf("admin log = %s, want no problems", log)
				}
			})
		})
	}
}

func TestQuarterBonusGivesARank(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		letSchedulerRun()
		for week := range 4 {
			key := time.Date(2026, 11, 1+7*week, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
			payout := &database.PointPayout{GuildID: "g1", DiscordUserID: "user", Source: database.PointSourceBOTWMinimum, Amount: 1_000, Quarter: "2026-Q4", OnceKey: key}
			if _, err := b.store.SavePointPayoutsOnce(t.Context(), "g1", payout.Source, key, []*database.PointPayout{payout}); err != nil {
				t.Fatalf("SavePointPayoutsOnce: %v", err)
			}
		}
		letSchedulerRun()
		b.wantRankPosts(t)
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantRankPosts(t, emeraldPost("user", "Zezima")) // 4,000 and the bonus of 30,000
		b.wantRoles(t, "user: Emerald")
	})
}
