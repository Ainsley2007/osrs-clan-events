package discord

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
)

func userOption(id string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: "user", Type: discordgo.ApplicationCommandOptionUser, Value: id}
}

// wantAnswer runs a command and checks its last answer: the text, or the title
// and the text of the card.
func (b *devBot) wantAnswer(t *testing.T, want, user, name string, options ...*discordgo.ApplicationCommandInteractionDataOption) {
	t.Helper()
	if got := b.command(user, name, options...); got != want {
		t.Errorf("/%s of %s = %q, want %q", name, user, got, want)
	}
}

func TestAnswersToASentInPB(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		send := func(want, category, timeText string, teammates string) {
			t.Helper()
			options := []*discordgo.ApplicationCommandInteractionDataOption{textOption("category", category), screenshotOption(), textOption("time", timeText)}
			if teammates != "" {
				options = append(options, textOption("teammates", teammates))
			}
			b.wantAnswer(t, want, ada, "submit-pb", options...)
		}
		send("⏳ Your PB awaits admin approval\n**TFA Duo** · 01:50.00 · Ada, Bram", "tfa_duo", "1:50.00", tags(bram))
		card := b.discord.answers[len(b.discord.answers)-1]
		if card.Color != 0xF97316 || card.Image != nil || card.Footer != nil {
			t.Errorf("answer = %+v, want an orange card without a picture", card)
		}
		b.react(t, "owner", "✅", b.sendPB(t, ada, "vorkath", "01:05.00"))
		posts := len(b.discord.messages(t, proofsName))

		send("❌ Not sent in: your PB is 01:05.00 already", "vorkath", "01:05.00", "")
		for _, unclear := range []string{"65", "", " ", "1:05"} {
			send("❌ Not sent in: write the time like `01:23.40` or `1:02:03.40`", "vorkath", unclear, "")
		}
		send("❌ Not sent in: pick a category from the list", "vorkat", "01:00.00", "")
		send("❌ Not sent in: tag your teammates with @", "tfa_duo", "01:00.00", "Bram")
		send("❌ Not sent in: at most 4 teammates", "tfa_5man", "01:00.00", tags(bram, cleo, dirk, emma, nora))
		send("❌ Not sent in: you tagged somebody twice", "tfa_trio", "01:00.00", tags(bram, bram))
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/members/"+dirk) {
				return fakeReply(r, http.StatusNotFound, `{"message":"Unknown Member","code":10007}`, nil), nil
			}
			if strings.HasSuffix(r.URL.Path, "/members/"+cleo) {
				return fakeReply(r, http.StatusForbidden, missingAccess, nil), nil
			}
			return nil, nil
		})
		send("❌ Not sent in: <@14> is not in this server", "tfa_duo", "01:00.00", tags(dirk))
		send(somethingWrong, "tfa_duo", "01:00.00", tags(cleo))
		b.setIntercept(nil)

		b.useStorage(t, &brokenStorage{broken: true})
		send("❌ Not sent in: the screenshot could not be saved. Try again", "vorkath", "01:00.00", "")
		b.changeGuild(t, func(g *database.Guild) { g.PBProofsChannelID = "" })
		send("❌ Not sent in: the bot is still setting up its channels. Try again in a minute", "vorkath", "01:00.00", "")
		b.wantAnswer(t, "❌ Not sent in: the bot is still setting up its channels. Try again in a minute", ada, "submit-split", textOption("value", "45m"), screenshotOption())
		if got := len(b.discord.channel(b.discord.channelNamed(proofsName).ID).messages); got != posts {
			t.Errorf("%d posts, want the %d from before the errors", got, posts)
		}
	})
}

func TestAnswersToASentInSplit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		send := func(want, value, drop string) {
			t.Helper()
			if got := b.split(ada, value, drop); got != want {
				t.Errorf("answer to %q, %q = %q, want %q", value, drop, got, want)
			}
		}
		send("⏳ Your split awaits admin approval\n**Twisted bow** · 45M (45,000,000 gp) · +1,000 points", "45m", "Twisted bow")
		send("⏳ Your split awaits admin approval\n45M (45,000,000 gp) · +1,000 points", "45m", "")
		if card := b.discord.answers[len(b.discord.answers)-1]; card.Color != 0xF97316 || card.Image != nil {
			t.Errorf("answer = %+v, want an orange card without a picture", card)
		}
		send("❌ Not sent in: write the total value like `45m`, `1.2b` or `45,000,000`", "45", "")
		send("❌ Not sent in: a split starts at 10M, and this is 5M", "5m", "")
		send("❌ Not sent in: a split starts at 10M, and this is 9.99M", "9,999,999", "")
	})
}

func TestAnswersToAPictureThatIsTooBig(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.useStorage(t, &brokenStorage{tooBig: true})
		const want = "❌ Not sent in: the picture is too big, at most 10 MB"
		b.wantAnswer(t, want, ada, "submit-pb", textOption("category", "vorkath"), screenshotOption(), textOption("time", "01:00.00"))
		b.wantAnswer(t, want, ada, "submit-split", textOption("value", "45m"), screenshotOption())
		b.wantNothingSentIn(t)
	})
}

func TestAnswersToForceNext(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.wantAnswer(t, "❌ Choose a boss, a skill or both", "owner", "force-next")
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			if err := b.store.DeactivateEvent(t.Context(), b.event(t, eventType).ID); err != nil {
				t.Fatal(err)
			}
		}
		b.wantAnswer(t, "❌ Boss of the Week: no week runs, so there is no next one to choose for", "owner", "force-next", textOption("boss", "Zulrah"))
		b.startWeek(t)
		b.wantAnswer(t, "✅ Next Boss of the Week: **Zulrah**, starts <t:1798934400:R>\n❌ Skill of the Week: Bob is not in the list of skills",
			"owner", "force-next", textOption("boss", "zulrah"), textOption("skill", "Bob"))
		b.wantAnswer(t, "❌ Boss of the Week: Bob is not in the list of bosses", "owner", "force-next", textOption("boss", "Bob"))
	})
}

func TestCommandsOutsideAServer(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		for name, command := range b.handlers {
			command.Handler(b.session, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
				ID: "i", AppID: "app", Token: "tok", Type: discordgo.InteractionApplicationCommand, User: &discordgo.User{ID: "user"},
				Data: discordgo.ApplicationCommandInteractionData{Name: name},
			}})
			if got := b.discord.replies[len(b.discord.replies)-1]; got != "❌ This works in a server only" {
				t.Errorf("/%s in a private message = %q", name, got)
			}
		}
	})
}

// TestTechnicalErrorsStayInTheLog breaks the database under every command.
func TestTechnicalErrorsStayInTheLog(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		b.stop()
		b.store.Close()
		var output bytes.Buffer
		log.SetOutput(&output)
		defer log.SetOutput(os.Stderr)
		user := userOption(ada)
		for name, options := range map[string][]*discordgo.ApplicationCommandInteractionDataOption{
			"accounts": nil, "rank": nil,
			"submit-pb":             {textOption("category", "vorkath"), screenshotOption(), textOption("time", "01:00.00")},
			"submit-split":          {textOption("value", "45m"), screenshotOption()},
			"addpoints":             {user, {Name: "amount", Type: discordgo.ApplicationCommandOptionInteger, Value: 5.0}},
			"force-next":            {textOption("boss", "Zulrah")},
			"setup-logging-channel": {{Name: "channel", Type: discordgo.ApplicationCommandOptionChannel, Value: "logs"}},
		} {
			output.Reset()
			b.wantAnswer(t, "❌ Something went wrong in the bot. Try again in a minute", "owner", name, options...)
			if !strings.Contains(output.String(), "database is closed") {
				t.Errorf("log of /%s = %q, want the error itself", name, output.String())
			}
		}
	})
}

// The web address of an answer has a token that works for 15 minutes.
func TestABrokenConnectionKeepsTheTokenOutOfTheLog(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		var output bytes.Buffer
		log.SetOutput(&output)
		defer log.SetOutput(os.Stderr)
		for _, broken := range []string{"/callback", "/webhooks/"} { // the first answer, and changing it, which /rank and /accounts do not do
			b.setIntercept(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, broken) && strings.Contains(r.URL.Path, "/tok") {
					return nil, errors.New("connection reset")
				}
				return nil, nil
			})
			for name, options := range map[string][]*discordgo.ApplicationCommandInteractionDataOption{
				"accounts": nil, "rank": nil,
				"submit-pb":             {textOption("category", "vorkath"), screenshotOption(), textOption("time", "wrong")},
				"submit-split":          {textOption("value", "wrong"), screenshotOption()},
				"addpoints":             {userOption(ada), {Name: "amount", Type: discordgo.ApplicationCommandOptionInteger, Value: 5.0}},
				"force-next":            {textOption("boss", "Zulrah")},
				"setup-logging-channel": {{Name: "channel", Type: discordgo.ApplicationCommandOptionChannel, Value: "logs"}},
			} {
				output.Reset()
				b.command("owner", name, options...)
				if got := output.String(); strings.Contains(got, "tok/") || !strings.Contains(got, "connection reset") && (broken == "/callback" || name != "rank" && name != "accounts") {
					t.Errorf("log of /%s without %s = %q, want the cause without the web address", name, broken, got)
				}
			}
		}
	})
}

func TestErrorText(t *testing.T) {
	if got := errorText("Not added", errors.New("disk full")); got != somethingWrong {
		t.Errorf("technical error = %q", got)
	}
	if got, want := errorText("", errNotInServer), "❌ This works in a server only"; got != want {
		t.Errorf("error for the reader = %q, want %q", got, want)
	}
}

func TestListOfCommands(t *testing.T) {
	b := &Bot{}
	b.setupCommands()
	want := map[string]string{
		"accounts":              "Add, rename or remove your accounts (only you see it)",
		"rank":                  "Show your rank and points (only you see it)",
		"submit-pb":             "Send in a PB",
		"submit-split":          "Send in a drop that you split with clan members",
		"addpoints":             "Give a member points (admins)",
		"force-next":            "Choose next week's boss or skill (admins)",
		"setup-logging-channel": "Choose the channel for admin messages (admins)",
	}
	got := map[string]string{}
	for name, command := range b.handlers {
		got[name] = command.Definition.Description
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("descriptions (-want +got):\n%s", diff)
	}
}
