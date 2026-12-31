package discord

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
)

var wantButtons = []string{"Join (weekly-join, style 3)", "My rank (weekly-rank, style 2)"}

// use sends what Discord sends when someone uses a button or a window, and
// returns the last answer.
func (b *devBot) use(t *testing.T, user string, kind discordgo.InteractionType, data string) string {
	t.Helper()
	member, err := json.Marshal(&discordgo.Member{User: b.discord.user(user)})
	if err != nil {
		t.Fatal(err)
	}
	var interaction discordgo.InteractionCreate
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"i","application_id":"app","token":"tok","guild_id":"g1","type":%d,"member":%s,"data":%s}`, kind, member, data), &interaction); err != nil {
		t.Fatal(err)
	}
	b.interactionCreate(b.session, &interaction)
	b.wg.Wait()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	if len(b.discord.replies) == 0 {
		return ""
	}
	return b.discord.replies[len(b.discord.replies)-1]
}

func (b *devBot) press(t *testing.T, user, customID string) string {
	t.Helper()
	return b.use(t, user, discordgo.InteractionMessageComponent, fmt.Sprintf(`{"custom_id":%q,"component_type":2}`, customID))
}

// join sends the window behind Join.
func (b *devBot) join(t *testing.T, user, account string) string {
	t.Helper()
	return b.use(t, user, discordgo.InteractionModalSubmit, fmt.Sprintf(`{"custom_id":"weekly-join-window","components":[{"type":1,"components":[{"type":4,"custom_id":"account","value":%q}]}]}`, account))
}

func TestJoinOpensAWindow(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.press(t, "new", "weekly-join")
		if len(b.discord.windows) != 1 || len(b.discord.replies) != 0 {
			t.Fatalf("answers = %q and windows %q, want only a window", b.discord.replies, b.discord.windows)
		}
		var got struct {
			Data struct {
				CustomID   string `json:"custom_id"`
				Title      string
				Components []struct{ Components []map[string]any }
			}
		}
		if err := json.Unmarshal([]byte(b.discord.windows[0]), &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"type": 4.0, "custom_id": "account", "label": "Your account name in the game", "style": 1.0, "required": true, "max_length": 12.0}
		if got.Data.CustomID != "weekly-join-window" || got.Data.Title != "Join" {
			t.Errorf("window = %+v", got.Data)
		}
		if diff := cmp.Diff(want, got.Data.Components[0].Components[0]); diff != "" {
			t.Errorf("field (-want +got):\n%s", diff)
		}
	})
}

// Whoever joins with the button gets the same as with /add.
func TestJoinDoesTheSameAsAdd(t *testing.T) {
	type result struct {
		answer, accounts string
		private          bool
		log              []string
		snapshots        int
	}
	ways := map[string]func(t *testing.T, b *devBot, user, account string) string{
		"button": func(t *testing.T, b *devBot, user, account string) string { return b.join(t, user, account) },
		"/add": func(_ *testing.T, b *devBot, user, account string) string {
			return b.command(user, "add", textOption("rsn", account))
		},
	}
	for _, tt := range []struct {
		name, account string
		prepare       func(t *testing.T, b *devBot)
	}{
		{"new member", "Durial", func(*testing.T, *devBot) {}},
		{"known member", "Durial", func(t *testing.T, b *devBot) {
			if err := b.store.SaveAccount(t.Context(), &database.Account{RSN: "Durial", DiscordUserID: "new"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"second account", "Durial", func(_ *testing.T, b *devBot) { b.command("new", "add", textOption("rsn", "First")) }},
		{"empty name", " ", func(*testing.T, *devBot) {}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			results := map[string]result{}
			for way, use := range ways {
				runDevBot(t, func(t *testing.T, b *devBot) {
					b.skipRanksLine(t)
					b.mustInitialize(t)
					b.command("owner", "start")
					tt.prepare(t, b)
					b.discord.takeAdminLog()
					got := result{answer: use(t, b, "new", tt.account)}
					got.private = b.discord.cards[len(b.discord.cards)-1].Flags == discordgo.MessageFlagsEphemeral
					got.log = b.discord.takeAdminLog()
					accounts, err := b.store.AccountsByDiscordID(t.Context(), "new")
					if err != nil {
						t.Fatal(err)
					}
					for _, account := range accounts {
						got.accounts += fmt.Sprintf("%s %t, ", account.RSN, account.IsActive)
					}
					snapshots, err := b.store.SnapshotsWithAccounts(t.Context(), b.event(t, database.EventTypeBOTW).ID)
					if err != nil {
						t.Fatal(err)
					}
					got.snapshots = len(snapshots)
					results[way] = got
				})
			}
			if diff := cmp.Diff(results["/add"], results["button"], cmp.AllowUnexported(result{})); diff != "" {
				t.Errorf("(-/add +button):\n%s", diff)
			}
			if got := results["button"]; !got.private || strings.Contains(got.accounts, "Durial true") != (tt.account == "Durial") {
				t.Errorf("result = %+v", got)
			}
		})
	}
}

func TestTwoAccountsJoinAtTheSameTime(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		b.hiscores.delay = 2 * time.Second
		for _, name := range []string{"One", "Two"} {
			var interaction discordgo.InteractionCreate
			if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"i","application_id":"app","token":"tok","guild_id":"g1","type":5,"member":{"user":{"id":"new"}},
				"data":{"custom_id":"weekly-join-window","components":[{"type":1,"components":[{"type":4,"custom_id":"account","value":%q}]}]}}`, name), &interaction); err != nil {
				t.Fatal(err)
			}
			b.interactionCreate(b.session, &interaction)
		}
		b.wg.Wait()
		accounts, err := b.store.AccountsByDiscordID(t.Context(), "new")
		if err != nil || len(accounts) != 2 {
			t.Errorf("accounts = %v, %v, want both", accounts, err)
		}
		if snapshots, err := b.store.SnapshotsWithAccounts(t.Context(), b.event(t, database.EventTypeBOTW).ID); err != nil || len(snapshots) != 3 {
			t.Errorf("%d start values, %v, want those of both and of the member who was there", len(snapshots), err)
		}
	})
}

func TestMyRankButton(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.pay(t, "user", 31_000)
		_, _, command := b.rank(t, "user")
		b.press(t, "user", "weekly-rank")
		answer := b.discord.cards[len(b.discord.cards)-1]
		if answer.Flags != discordgo.MessageFlagsEphemeral || len(answer.Embeds) != 1 {
			t.Fatalf("answer = %+v, want one private card", answer)
		}
		if diff := cmp.Diff(command, answer.Embeds[0]); diff != "" {
			t.Errorf("card (-/rank +button):\n%s", diff)
		}
		b.press(t, "guest", "weekly-rank")
		if card := b.discord.cards[len(b.discord.cards)-1].Embeds; len(card) != 1 || card[0].Title != "Your rank: Sapphire" || !strings.HasPrefix(card[0].Description, "**0 points**\n") {
			t.Errorf("answer to someone without an account = %+v", card)
		}
	})
}

func TestOnlyTheRunningPostHasButtons(t *testing.T) {
	for name, run := range map[string]func(*testing.T, func(*testing.T, *devBot)){"a week that pays": runWithBoards, "a week without points": runDevBot} {
		t.Run(name, func(t *testing.T) {
			run(t, func(t *testing.T, b *devBot) {
				b.mustInitialize(t)
				b.command("owner", "start")
				want := func(when string) {
					t.Helper()
					if diff := cmp.Diff(wantButtons, b.discord.weeklyPost(t).buttons); diff != "" {
						t.Errorf("buttons %s (-want +got):\n%s", when, diff)
					}
				}
				want("on a new post")
				time.Sleep(2 * time.Hour)
				synctest.Wait()
				want("after two hours")

				// The post of the version before.
				b.discord.mu.Lock()
				for _, message := range b.discord.channelNamed(eventsName).messages {
					message.button, message.buttons = "", nil
				}
				b.discord.mu.Unlock()
				b.restart(t)
				b.mustInitialize(t)
				want("after the update")

				b.jump("owner", "sunday")
				letSchedulerRun()
				want("on the post of the new week")
				if finished := b.discord.messages(t, eventsName)[0]; len(finished.buttons) != 0 || !strings.HasPrefix(finished.embeds[0].Title, "✅") {
					t.Errorf("finished post = %+v, want no buttons", finished)
				}
			})
		})
	}
}
