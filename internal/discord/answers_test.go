package discord

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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

func TestAnswersAboutAccounts(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.wantAnswer(t, "✅ `Zezima` takes part now", nora, "add", textOption("rsn", "Zezima"))
		b.wantAnswer(t, "✅ `Zezima` takes part now", nora, "add", textOption("rsn", " Zezima "))
		b.wantAnswer(t, "✅ `Durial` of <@11> takes part now", "owner", "add", textOption("rsn", "Durial"), userOption(ada))
		b.wantAnswer(t, "❌ Not added: the name is empty", nora, "add", textOption("rsn", " "))
		b.wantAnswer(t, "❌ Only admins can do that", nora, "add", textOption("rsn", "Durial"), userOption(ada))

		b.wantAnswer(t, "✅ Renamed `Zezima` to `Woox`", nora, "rename", textOption("current-rsn", "Zezima"), textOption("new-rsn", "Woox"))
		b.wantAnswer(t, "✅ Renamed `Woox` to `Zezima` for <@19>", "owner", "rename", textOption("current-rsn", "Woox"), textOption("new-rsn", "Zezima"), userOption(nora))
		b.wantAnswer(t, "❌ Not renamed: the name is empty", nora, "rename", textOption("current-rsn", "Zezima"), textOption("new-rsn", " "))
		b.wantAnswer(t, "❌ Not renamed: you have no account `Woox` here", nora, "rename", textOption("current-rsn", "Woox"), textOption("new-rsn", "Bob"))
		b.wantAnswer(t, "❌ Not renamed: <@19> has no account `Woox` here", "owner", "rename", textOption("current-rsn", "Woox"), textOption("new-rsn", "Bob"), userOption(nora))

		b.wantAnswer(t, "❌ Not removed: you have no account `Woox` here", nora, "remove", textOption("rsn", "Woox"))
		b.wantAnswer(t, "❌ Not removed: <@19> has no account `Woox` here", "owner", "remove", textOption("rsn", "Woox"), userOption(nora))
		b.wantAnswer(t, "❌ Not removed: the name is empty", nora, "remove", textOption("rsn", ""))
		b.wantAnswer(t, "✅ `Zezima` is removed", nora, "remove", textOption("rsn", "Zezima"))
		b.wantAnswer(t, "✅ `Durial` of <@11> is removed", "owner", "remove", textOption("rsn", "Durial"), userOption(ada))

		b.wantAnswer(t, "✅ You left, with all your accounts", ada, "exit")
		b.wantAnswer(t, "✅ <@12> is out, with all accounts", "owner", "exit", userOption(bram))
		b.wantAnswer(t, "❌ Only admins can do that", nora, "exit", userOption(cleo))
	})
}

func TestNamesWithExtraSpaces(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.discord.takeAdminLog()
		add := func(user, name string, options ...*discordgo.ApplicationCommandInteractionDataOption) string {
			return b.command(user, "add", append(options, textOption("rsn", name))...)
		}
		rename := func(user, from, to string, options ...*discordgo.ApplicationCommandInteractionDataOption) string {
			return b.command(user, "rename", append(options, textOption("current-rsn", from), textOption("new-rsn", to))...)
		}
		remove := func(user, name string, options ...*discordgo.ApplicationCommandInteractionDataOption) string {
			return b.command(user, "remove", append(options, textOption("rsn", name))...)
		}
		for _, tt := range []struct{ got, want string }{
			{add(nora, " Zezima  "), "✅ `Zezima` takes part now"},
			{add(nora, "  zEZIMA "), "✅ `Zezima` takes part now"},
			{b.join(t, nora, " ZEZIMA "), "✅ `Zezima` takes part now"},
			{add("owner", " Durial ", userOption(nora)), "✅ `Durial` of <@19> takes part now"},
			{add("owner", " dURIAL ", userOption(nora)), "✅ `Durial` of <@19> takes part now"},
			{rename(nora, "  zezima ", " Woox  "), "✅ Renamed `Zezima` to `Woox`"},
			{rename("owner", " wOOX ", " Bob ", userOption(nora)), "✅ Renamed `Woox` to `Bob` for <@19>"},
			{rename(nora, " Woox ", "Bob"), "❌ Not renamed: you have no account `Woox` here"},
			{remove(nora, " Woox "), "❌ Not removed: you have no account `Woox` here"},
			{remove(nora, "  bob "), "✅ `Bob` is removed"},
			{remove("owner", " durial ", userOption(nora)), "✅ `Durial` of <@19> is removed"},
		} {
			if tt.got != tt.want {
				t.Errorf("answer = %q, want %q", tt.got, tt.want)
			}
		}
		b.wantLogLines(t, "➕ <@19> added account `Zezima`", "➕ <@19> added account `Zezima`", "➕ <@19> added account `Zezima`",
			"➕ <@owner> added account `Durial` for <@19>", "➕ <@owner> added account `Durial` for <@19>",
			"✏️ <@19> renamed account `Zezima` → `Woox`", "✏️ <@owner> renamed account `Woox` → `Bob` for <@19>",
			"➖ <@19> removed account `Bob`", "➖ <@owner> removed account `Durial` from <@19>")
	})
}

func TestTracked(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		want := func(title, text, user string, options ...*discordgo.ApplicationCommandInteractionDataOption) {
			t.Helper()
			b.command(user, "tracked", options...)
			answer := b.discord.cards[len(b.discord.cards)-1]
			if diff := cmp.Diff([]*discordgo.MessageEmbed{{Title: title, Description: text, Color: colorInfo}}, answer.Embeds); diff != "" || answer.Flags != discordgo.MessageFlagsEphemeral {
				t.Errorf("answer (-want +got):\n%s", diff)
			}
		}
		if err := b.store.SaveAccount(t.Context(), &database.Account{RSN: "Durial", DiscordUserID: ada}); err != nil {
			t.Fatal(err)
		}
		b.discord.names[nora] = "Nora_*"
		want("Your accounts", "✅ `Acc 11`\n⚠️ `Durial` · not on the hiscores", ada)
		want("Accounts of Ada", "✅ `Acc 11`\n⚠️ `Durial` · not on the hiscores", "owner", userOption(ada))
		want("Your accounts", "None yet. Join with `/add`", nora)
		want("Accounts of Nora\\_\\*", "None yet", "owner", userOption(nora))
		b.wantAnswer(t, "❌ Only admins can do that", nora, "tracked", userOption(ada))
	})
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
		send("⏳ Your PB waits for an admin\n**TFA Duo** · 01:50.00 · Ada, Bram", "tfa_duo", "1:50.00", tags(bram))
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
		send("⏳ Your split waits for an admin\n**Twisted bow** · 45M (45,000,000 gp) · +1,000 points", "45m", "Twisted bow")
		send("⏳ Your split waits for an admin\n45M (45,000,000 gp) · +1,000 points", "45m", "")
		if card := b.discord.answers[len(b.discord.answers)-1]; card.Color != 0xF97316 || card.Image != nil {
			t.Errorf("answer = %+v, want an orange card without a picture", card)
		}
		send("❌ Not sent in: write the total value like `45m`, `1.2b` or `45,000,000`", "45", "")
		send("❌ Not sent in: a split starts at 1M, and this is 500K", "500k", "")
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
		b.wantAnswer(t, "❌ Boss of the Week: no week runs, so there is no next one to choose for", "owner", "force-next", textOption("boss", "Zulrah"))
		b.command("owner", "start")
		b.wantAnswer(t, "✅ Next Boss of the Week: **Zulrah**, starts <t:1798934400:R>\n❌ Skill of the Week: Bob is not in the list of skills",
			"owner", "force-next", textOption("boss", "zulrah"), textOption("skill", "Bob"))
		b.wantAnswer(t, "❌ Boss of the Week: Bob is not in the list of bosses", "owner", "force-next", textOption("boss", "Bob"))
	})
}

func TestAnswersToStart(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.discord.replies = nil
		got := b.command("owner", "start")
		if want := "⏳ Looking up every account. This can take a few minutes"; b.discord.replies[0] != want {
			t.Errorf("first answer = %q, want %q", b.discord.replies[0], want)
		}
		boss, skill := b.event(t, database.EventTypeBOTW).MetricJSONID, b.event(t, database.EventTypeSOTW).MetricJSONID
		want := "✅ **The week started**\n🎯 " + boss + "\n📚 " + skill + "\nEnds <t:1798934400:R>. Picked at random"
		if got != want {
			t.Errorf("answer = %q, want %q", got, want)
		}
		if log := b.lastAdminLog(); log != " "+want+"\n\nStarted by <@owner>" {
			t.Errorf("admin log = %q", log)
		}
		b.wantAnswer(t, "⏰ This week runs already. It ends <t:1798934400:R>", "owner", "start")
		b.wantAnswer(t, "❌ Only admins can do that", ada, "start")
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
		b.command("owner", "start")
		b.stop()
		b.store.Close()
		var output bytes.Buffer
		log.SetOutput(&output)
		defer log.SetOutput(os.Stderr)
		account, user := textOption("rsn", "Zezima"), userOption(ada)
		for name, options := range map[string][]*discordgo.ApplicationCommandInteractionDataOption{
			"add": {account}, "remove": {account}, "rename": {textOption("current-rsn", "Zezima"), textOption("new-rsn", "Woox")},
			"exit": nil, "tracked": nil, "rank": nil, "start": nil,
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

func TestErrorText(t *testing.T) {
	if got := errorText("Not added", errors.New("disk full")); got != somethingWrong {
		t.Errorf("technical error = %q", got)
	}
	if got, want := errorText("", errNotInServer), "❌ This works in a server only"; got != want {
		t.Errorf("error for the reader = %q, want %q", got, want)
	}
}

func TestPrivateMessageAboutAnAccount(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		message := func() *discordgo.MessageEmbed {
			t.Helper()
			var sent []byte
			b.setIntercept(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/channels/dm/messages") {
					sent = readBody(t, r)
				}
				return nil, nil
			})
			if err := b.notifier.SendAccountNotFoundDM(t.Context(), "user", "g1", "Zezima"); err != nil {
				t.Fatal(err)
			}
			b.setIntercept(nil)
			return cardIn(t, sent)
		}
		const text = "Did you change the name? Type `/rename` in %s. Until then its kills and XP do not count."
		want := &discordgo.MessageEmbed{Title: "Zezima is not on the hiscores", Description: strings.Replace(text, "%s", "your server", 1), Color: 0xFF9900}
		if diff := cmp.Diff(want, message()); diff != "" {
			t.Errorf("message (-want +got):\n%s", diff)
		}
		guild, err := b.session.State.Guild("g1")
		if err != nil {
			t.Fatal(err)
		}
		guild.Name = "Iron_Clan"
		want.Description = strings.Replace(text, "%s", "**Iron\\_Clan**", 1)
		if diff := cmp.Diff(want, message()); diff != "" {
			t.Errorf("message (-want +got):\n%s", diff)
		}
	})
}

func TestListOfCommands(t *testing.T) {
	b := &Bot{}
	b.setupCommands()
	want := map[string]string{
		"add":                   "Join with your OSRS account",
		"remove":                "Take out one of your accounts",
		"rename":                "Change the name of an account",
		"exit":                  "Stop taking part, with all your accounts",
		"tracked":               "Show your accounts",
		"rank":                  "Show your rank and points (only you see it)",
		"submit-pb":             "Send in a PB",
		"submit-split":          "Send in a drop that you split with clan members",
		"addpoints":             "Give a member points (admins)",
		"force-next":            "Choose next week's boss or skill (admins)",
		"start":                 "Start the Boss and Skill of the Week (admins)",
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

func cardIn(t *testing.T, body []byte) *discordgo.MessageEmbed {
	t.Helper()
	var sent discordgo.MessageSend
	if err := json.Unmarshal(body, &sent); err != nil || len(sent.Embeds) != 1 {
		t.Fatalf("message = %s, %v, want one card", body, err)
	}
	return sent.Embeds[0]
}

// readBody reads what a request sends, and leaves it there.
func readBody(t *testing.T, r *http.Request) []byte {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body
}
