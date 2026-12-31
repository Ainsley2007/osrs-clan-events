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
)

var wantButtons = []string{"My accounts (weekly-join, style 3)", "My rank (weekly-rank, style 2)"}

// use sends what Discord sends when someone uses a button or a window, and
// returns the last answer.
func (b *devBot) use(t *testing.T, user string, kind discordgo.InteractionType, data string) string {
	t.Helper()
	b.beginUse(t, user, kind, data)
	b.wg.Wait()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	if len(b.discord.replies) == 0 {
		return ""
	}
	return b.discord.replies[len(b.discord.replies)-1]
}

// beginUse does not wait for the part that runs in the background.
func (b *devBot) beginUse(t *testing.T, user string, kind discordgo.InteractionType, data string) {
	t.Helper()
	member, err := json.Marshal(b.discord.clicker(user))
	if err != nil {
		t.Fatal(err)
	}
	var interaction discordgo.InteractionCreate
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"i","application_id":"app","token":"tok","guild_id":"g1","type":%d,"member":%s,"data":%s}`, kind, member, data), &interaction); err != nil {
		t.Fatal(err)
	}
	b.interactionCreate(b.session, &interaction)
}

func (b *devBot) press(t *testing.T, user, customID string) string {
	t.Helper()
	return b.use(t, user, discordgo.InteractionMessageComponent, fmt.Sprintf(`{"custom_id":%q,"component_type":2}`, customID))
}

// windowData is a window that somebody sends in.
func windowData(customID, field, text string) string {
	return asJSON(map[string]any{"custom_id": customID, "components": []any{map[string]any{"type": 1, "components": []any{
		map[string]any{"type": 4, "custom_id": field, "value": text}}}}})
}

// join sends the window from before the card with accounts, which can still be open.
func (b *devBot) join(t *testing.T, user, account string) string {
	t.Helper()
	return b.use(t, user, discordgo.InteractionModalSubmit, windowData("weekly-join-window", "account", account))
}

func (b *devBot) beginJoin(t *testing.T, user, account string) {
	t.Helper()
	b.beginUse(t, user, discordgo.InteractionModalSubmit, windowData("weekly-join-window", "account", account))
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
