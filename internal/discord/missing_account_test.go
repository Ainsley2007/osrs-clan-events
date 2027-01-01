package discord

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
)

// usePrivately uses a button or a window in the private chat with the bot, where
// Discord sends no server and no member.
func (b *devBot) usePrivately(t *testing.T, user string, kind discordgo.InteractionType, data string) {
	t.Helper()
	var interaction discordgo.InteractionCreate
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"i","application_id":"app","token":"tok","type":%d,"user":%s,"data":%s}`, kind, asJSON(b.discord.user(user)), data), &interaction); err != nil {
		t.Fatal(err)
	}
	b.interactionCreate(b.session, &interaction)
	b.wg.Wait()
}

func (b *devBot) pressPrivately(t *testing.T, user, customID string) {
	t.Helper()
	b.usePrivately(t, user, discordgo.InteractionMessageComponent, asJSON(map[string]any{"custom_id": customID, "component_type": 2}))
}

func (b *devBot) sendPrivately(t *testing.T, user, text string) {
	t.Helper()
	b.usePrivately(t, user, discordgo.InteractionModalSubmit, windowData(b.window(t).Data.CustomID, "name", text))
}

// privateMessages returns the private messages since the last call.
func (b *devBot) privateMessages() []shownMessage {
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	messages := b.discord.private
	b.discord.private = nil
	return messages
}

func nextHour() {
	time.Sleep(time.Hour + time.Minute)
	synctest.Wait()
}

const missingText = "Did you change the name? Until you fix it, its kills and XP do not count."

// goMissing takes an account off the hiscores and returns the private message.
func (b *devBot) goMissing(t *testing.T, rsn string) shownMessage {
	t.Helper()
	b.hiscoresSay(map[string]error{rsn: errNotFound})
	nextHour()
	messages := b.privateMessages()
	if len(messages) != 1 || messages[0].String() != rsn+" is not on the hiscores\n"+missingText+"\n[Change the name]" {
		t.Fatalf("private messages = %v, want one about %s", messages, rsn)
	}
	return messages[0]
}

func TestChangeTheNameInThePrivateMessage(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		b.gain(t, "Acc 11", 40)
		message := b.goMissing(t, "Acc 11")
		button := message.rows[0].Components[0]
		if button.Style != discordgo.SuccessButton || message.embeds[0].Color != 0xFF9900 {
			t.Errorf("message = %+v, want a green button and an orange card", message)
		}
		b.command(ada, "accounts")
		b.wantShown(t, "Your accounts\n⚠️ `Acc 11` · not on the hiscores"+threeButtons)
		b.restart(t)

		b.pressPrivately(t, ada, button.CustomID)
		b.wantWindow(t, "Rename Acc 11", "The new name in the game")
		for name, line := range map[string]string{
			"Acc 11":  "❌ `Acc 11` is one of your accounts already",
			"no name": "❌ `no name` is not on the hiscores. Is the name right?",
			"acc-12":  "❌ `acc-12` belongs to <@12>",
		} {
			b.hiscoresSay(map[string]error{"Acc 11": errNotFound, "no name": errNotFound})
			b.sendPrivately(t, ada, name)
			b.wantShown(t, "Acc 11 is not on the hiscores\n"+missingText+"\n"+line+"\n[Change the name]")
			b.pressPrivately(t, ada, b.lastShown(t).buttonIn(t, "Change the name"))
		}
		b.discord.takeAdminLog()
		b.sendPrivately(t, ada, "Ada_Iron")
		b.wantAccountCards(t, "Ada (https://cdn.discordapp.com/embed/avatars/0.png)\n✏️ `Acc 11` is now `Ada_Iron`\n80848e")
		if done := b.wantShown(t, "Acc 11 is now Ada\\_Iron\nIts kills and XP count again."); done.embeds[0].Color != colorSolved {
			t.Errorf("color = %x, want green", done.embeds[0].Color)
		}
		if got := b.week(t, "Ada Iron"); got != "10 to 50" {
			t.Errorf("this week = %s, want what the account did before", got)
		}

		// The message from before the new name.
		b.pressPrivately(t, ada, button.CustomID)
		b.wantShown(t, "Acc 11 is not on the hiscores\nThis is solved already")
		b.usePrivately(t, ada, discordgo.InteractionModalSubmit, windowData(button.CustomID, "name", "Other"))
		b.wantShown(t, "Acc 11 is not on the hiscores\nThis is solved already")

		// The new name goes missing too: a new message, and the hiscores do not answer.
		message = b.goMissing(t, "Ada_Iron")
		b.pressPrivately(t, ada, message.buttonIn(t, "Change the name"))
		b.hiscoresSay(map[string]error{"Ada_Iron": errNoAnswer})
		b.sendPrivately(t, ada, "Ada Main")
		b.wantShown(t, "Ada_Iron is not on the hiscores\n"+missingText+"\n❌ The hiscores do not answer now, so `Ada Main` is not saved. Try again later\n[Change the name]")
		b.pressPrivately(t, ada, message.buttonIn(t, "Change the name"))
		b.hiscoresSay(map[string]error{"Ada_Iron": errNotFound, "Ada Main": errNoAnswer})
		b.setIntercept(func(r *http.Request) (*http.Response, error) { // no answer about the member
			if strings.HasSuffix(r.URL.Path, "/members/"+ada) {
				return nil, errors.New("connection reset")
			}
			return nil, nil
		})
		b.discord.takeAdminLog()
		b.sendPrivately(t, ada, "Ada Main")
		b.setIntercept(nil)
		b.wantAccountCards(t, "Ada (https://cdn.discordapp.com/embed/avatars/0.png)\n✏️ `Ada_Iron` is now `Ada Main`\n80848e")
		b.wantShown(t, "Ada\\_Iron is now Ada Main\nThe hiscores do not answer now, so the bot checks it later.")

		b.hiscoresSay(nil)
		message = b.goMissing(t, "Ada Main")
		b.exec(t, `DELETE FROM accounts WHERE discord_user_id = ?`, ada)
		b.pressPrivately(t, ada, message.buttonIn(t, "Change the name"))
		b.wantShown(t, "Ada Main is not on the hiscores\nThis is solved already")
	})
}

// Without a sign that somebody is in the server, the admins get no card.
func TestNewNameOfSomebodyWhoLeft(t *testing.T) {
	for name, trouble := range map[string]func(t *testing.T, b *devBot){
		"Discord does not answer": func(_ *testing.T, b *devBot) {
			b.discord.leave(ada)
			nextCheckOfEverybody()
			b.answerAboutMembers(http.StatusServiceUnavailable, "")
		},
		"the bot was removed": func(t *testing.T, b *devBot) {
			b.answerAboutMembers(http.StatusNotFound, `{"message":"Unknown Guild","code":10004}`)
			if err := b.store.DeleteGuild(t.Context(), "g1"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				b.startWeek(t)
				message := b.goMissing(t, "Acc 11")
				trouble(t, b)
				if _, err := b.store.Participant(t.Context(), ada, "g1"); !errors.Is(err, database.ErrNotFound) {
					t.Fatalf("Participant() = %v, want no row", err)
				}
				before, err := b.store.ListGuildIDs(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				b.discord.takeAdminLog()
				b.hiscoresSay(nil)
				b.pressPrivately(t, ada, message.buttonIn(t, "Change the name"))
				b.sendPrivately(t, ada, "Ada Gold")
				b.wantShown(t, "Acc 11 is now Ada Gold\nIts kills and XP count again.")
				b.wantAdminLog(t)
				after, err := b.store.ListGuildIDs(t.Context())
				if diff := cmp.Diff(before, after); err != nil || diff != "" {
					t.Errorf("guilds (-before +after), %v:\n%s", err, diff)
				}
			})
		})
	}
}

// answerAboutMembers makes Discord answer every question about one member the same.
func (b *devBot) answerAboutMembers(status int, body string) {
	b.setIntercept(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Path, "/members/") {
			return nil, nil
		}
		return fakeReply(r, status, body, nil), nil
	})
}

func TestAdminsHearAboutMissingAccounts(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		b.discord.takeAdminLog()
		b.hiscoresSay(map[string]error{"Acc 11": errNotFound, "Acc 12": errNotFound})
		nextHour()
		b.wantLogLines(t, "⚠️ Not on the hiscores: `Acc 11` of <@11>, `Acc 12` of <@12>\nIf a name changed, fix it with `/accounts`")
		nextHour()
		b.wantAdminLog(t)
		b.hiscoresSay(map[string]error{"Acc 12": errNotFound})
		nextHour()
		b.wantAdminLog(t) // nothing about Ada, who is found again
		b.hiscoresSay(map[string]error{"Acc 11": errNotFound, "Acc 12": errNotFound})
		nextHour()
		b.wantLogLines(t, "⚠️ Not on the hiscores: `Acc 11` of <@11>\nIf a name changed, fix it with `/accounts`")
		if diff := cmp.Diff(3, len(b.privateMessages())); diff != "" {
			t.Errorf("private messages (-want +got):\n%s", diff)
		}
	})
}
