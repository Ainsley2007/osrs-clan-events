package discord

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

// buttonIn returns the custom ID of a button with a label on what someone sees.
func (m shownMessage) buttonIn(t *testing.T, label string) string {
	t.Helper()
	for _, row := range m.rows {
		for _, part := range row.Components {
			if part.Label == label {
				return part.CustomID
			}
		}
	}
	t.Fatalf("no button %q on %s", label, m)
	return ""
}

func (m shownMessage) String() string {
	text := m.content
	for _, card := range m.embeds {
		if card.Title != "" {
			text += card.Title + "\n"
		}
		text += card.Description
	}
	for _, row := range m.rows {
		text += "\n["
		for i, part := range row.Components {
			if i > 0 {
				text += " | "
			}
			text += part.Label + part.Placeholder
			for _, option := range part.Options {
				text += " | " + option.Label
			}
		}
		text += "]"
	}
	return text
}

func (b *devBot) lastShown(t *testing.T) shownMessage {
	t.Helper()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	if len(b.discord.shown) == 0 {
		t.Fatal("nothing was shown")
	}
	return b.discord.shown[len(b.discord.shown)-1]
}

func (b *devBot) wantShown(t *testing.T, want string) shownMessage {
	t.Helper()
	got := b.lastShown(t)
	if diff := cmp.Diff(want, got.String()); diff != "" {
		t.Errorf("what is shown (-want +got):\n%s", diff)
	}
	return got
}

// clickOn uses a button on the last card.
func (b *devBot) clickOn(t *testing.T, user, label string) {
	t.Helper()
	b.press(t, user, b.lastShown(t).buttonIn(t, label))
}

// pick chooses from the list on a card.
func (b *devBot) pick(t *testing.T, user string, from shownMessage, name string) {
	t.Helper()
	list := from.rows[0].Components[0]
	i := slices.IndexFunc(list.Options, func(o discordgo.SelectMenuOption) bool { return o.Label == name })
	if i < 0 {
		t.Fatalf("no choice %q on %s", name, from)
	}
	b.use(t, user, discordgo.InteractionMessageComponent, asJSON(map[string]any{"custom_id": list.CustomID, "component_type": 3, "values": []string{list.Options[i].Value}}))
}

type fakeWindow struct {
	Data struct {
		CustomID   string `json:"custom_id"`
		Title      string
		Components []struct {
			Components []struct {
				CustomID string `json:"custom_id"`
				Label    string
				Style    int
			}
		}
	}
}

// window returns the last window. It must be the last answer of the bot.
func (b *devBot) window(t *testing.T) fakeWindow {
	t.Helper()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	if n := len(b.discord.firsts); n == 0 || b.discord.firsts[n-1] != discordgo.InteractionResponseModal {
		t.Fatalf("answers = %v, want a window at the end", b.discord.firsts)
	}
	var window fakeWindow
	if err := json.Unmarshal([]byte(b.discord.windows[len(b.discord.windows)-1]), &window); err != nil {
		t.Fatal(err)
	}
	return window
}

func (b *devBot) wantWindow(t *testing.T, title, label string) {
	t.Helper()
	window := b.window(t)
	if field := window.Data.Components[0].Components[0]; window.Data.Title != title || field.Label != label {
		t.Errorf("window %q with field %q, want %q with %q", window.Data.Title, field.Label, title, label)
	}
}

// send fills in the last window.
func (b *devBot) send(t *testing.T, user, text string) {
	t.Helper()
	b.beginSend(t, user, text)
	b.wg.Wait()
}

func (b *devBot) beginSend(t *testing.T, user, text string) {
	t.Helper()
	window := b.window(t)
	b.beginUse(t, user, discordgo.InteractionModalSubmit, windowData(window.Data.CustomID, window.Data.Components[0].Components[0].CustomID, text))
}

// add adds accounts the way that a member does.
func (b *devBot) add(t *testing.T, user, names string) {
	t.Helper()
	b.command(user, "accounts")
	b.discord.mu.Lock()
	first := b.discord.firsts[len(b.discord.firsts)-1]
	b.discord.mu.Unlock()
	if first != discordgo.InteractionResponseModal {
		b.clickOn(t, user, "Add")
	}
	b.send(t, user, names)
}

func (b *devBot) hiscoresSay(errs map[string]error) {
	b.hiscores.mu.Lock()
	defer b.hiscores.mu.Unlock()
	b.hiscores.errs, b.hiscores.calls = errs, nil
}

func (b *devBot) lookups() []string {
	b.hiscores.mu.Lock()
	defer b.hiscores.mu.Unlock()
	return slices.Clone(b.hiscores.calls)
}

func (b *devBot) accountNamed(t *testing.T, rsn string) *database.Account {
	t.Helper()
	accounts, err := b.store.AccountsWithName(t.Context(), rsn)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("accounts called %q = %v, %v, want one", rsn, accounts, err)
	}
	return accounts[0]
}

// week returns the start and the current value of an account for the boss.
func (b *devBot) week(t *testing.T, rsn string) string {
	t.Helper()
	snapshot, err := b.store.Snapshot(t.Context(), b.event(t, database.EventTypeBOTW).ID, b.accountNamed(t, rsn).ID)
	if errors.Is(err, database.ErrNotFound) {
		return "none"
	}
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d to %d", snapshot.StartValue, snapshot.CurrentValue)
}

const threeButtons = "\n[Add | Rename | Remove]"

var (
	errNotFound = &osrs.PlayerNotFoundError{}
	errNoAnswer = errors.New("no answer")
)

func TestMyAccountsOpensTheWindowOrTheCard(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		for name, open := range map[string]func(user string){
			"button":    func(user string) { b.press(t, user, "weekly-join") },
			"/accounts": func(user string) { b.command(user, "accounts") },
		} {
			open(nora)
			b.wantWindow(t, "Add accounts", "Your names in the game, one per line")
			if style := b.window(t).Data.Components[0].Components[0].Style; style != int(discordgo.TextInputParagraph) {
				t.Errorf("style of the field = %d, want several lines", style)
			}
			open(ada)
			card := b.wantShown(t, "Your accounts\n✅ `Acc 11`"+threeButtons)
			var styles []discordgo.ButtonStyle
			for _, button := range card.rows[0].Components {
				styles = append(styles, button.Style)
			}
			if diff := cmp.Diff([]discordgo.ButtonStyle{discordgo.SuccessButton, discordgo.SecondaryButton, discordgo.SecondaryButton}, styles); diff != "" || card.embeds[0].Color != colorInfo {
				t.Errorf("styles (-want +got):\n%s color %x", diff, card.embeds[0].Color)
			}
			if first := b.discord.cards[len(b.discord.cards)-1]; first.Flags != discordgo.MessageFlagsEphemeral {
				t.Errorf("others can see the card of the %s", name)
			}
		}
	})
}

func TestAddingAccounts(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.hiscoresSay(map[string]error{"Ada Irom": errNotFound, "Slow": errNoAnswer})
		b.discord.join("", nora)
		b.command(nora, "accounts")
		b.send(t, nora, "Ada Main\n\n  Ada   Alt , ada-main,ADA_ALT\nAda Irom\nAcc-11\nthis name is too long\n`<@12>` *x*\nSlow\nÉdith")
		b.wantShown(t, "Your accounts\n✅ `Ada Main` · new\n✅ `Ada Alt` · new\n⏳ `Slow` · new. The hiscores do not answer now, so the bot checks it later\n"+
			"❌ `Ada Irom` is not on the hiscores. Is the name right?\n❌ `Acc-11` belongs to <@11>\n❌ `this name is too long` is not on the hiscores. Is the name right?\n"+
			"❌ `'<@12>' *x*` is not on the hiscores. Is the name right?\n❌ `Édith` is not on the hiscores. Is the name right?"+threeButtons)
		if diff := cmp.Diff([]string{"Ada Main", "Ada Alt", "Ada Irom", "Slow"}, b.lookups()); diff != "" {
			t.Errorf("lookups (-want +got):\n%s", diff)
		}
		if got := []string{b.week(t, "Ada Main"), b.week(t, "Slow")}; !slices.Equal(got, []string{"50 to 50", "none"}) {
			t.Errorf("start values = %q", got)
		}

		// New and known ones together, on the card that was open.
		b.hiscoresSay(nil)
		b.command(nora, "accounts")
		b.wantShown(t, "Your accounts\n✅ `Ada Main`\n✅ `Ada Alt`\n✅ `Slow`"+threeButtons)
		b.clickOn(t, nora, "Add")
		b.send(t, nora, "ada main\nAda Iron")
		b.wantShown(t, "Your accounts\n✅ `Ada Main`\n✅ `Ada Alt`\n✅ `Slow`\n✅ `Ada Iron` · new"+threeButtons)
		b.discord.mu.Lock()
		waiting := b.discord.shown[len(b.discord.shown)-2]
		b.discord.mu.Unlock()
		if waiting.String() != "⏳ Looking at the hiscores" || waiting.rows == nil {
			t.Errorf("the card said %q meanwhile, want no buttons", waiting)
		}
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if got := b.week(t, "Slow"); got != "50 to 50" {
			t.Errorf("start value after the hourly check = %s", got)
		}
	})
}

func TestAddingASwitchedOffAccount(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.exec(t, `UPDATE accounts SET is_active = 0 WHERE rsn = 'Acc 11'`)
		b.command(ada, "accounts")
		b.wantShown(t, "Your accounts\n⚠️ `Acc 11` · not on the hiscores"+threeButtons)
		b.hiscoresSay(map[string]error{"Acc 11": errNotFound})
		b.add(t, ada, "acc_11")
		b.wantShown(t, "Your accounts\n⚠️ `Acc 11` · not on the hiscores\n❌ `Acc 11` is not on the hiscores. Is the name right?"+threeButtons)
		b.hiscoresSay(nil)
		b.add(t, ada, "acc_11")
		b.wantShown(t, "Your accounts\n✅ `Acc 11`"+threeButtons)
	})
}

func TestMostAccounts(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		var names []string
		for i := range 27 {
			names = append(names, fmt.Sprintf("Alt %d", i))
		}
		b.add(t, ada, strings.Join(names, "\n"))
		card := b.lastShown(t).String()
		wantContains(t, "card", card, "✅ `Alt 23` · new\n❌ 25 accounts is the most, 3 were not added\n[Rename | Remove]")
		b.clickOn(t, ada, "Remove")
		if options := b.lastShown(t).rows[0].Components[0].Options; len(options) != 25 {
			t.Errorf("%d choices, want 25", len(options))
		}
		b.exec(t, `DELETE FROM accounts WHERE rsn = 'Alt 3'`)
		b.command(ada, "accounts")
		b.clickOn(t, ada, "Add")
		b.send(t, ada, "One\nTwo")
		wantContains(t, "card", b.lastShown(t).String(), "✅ `One` · new\n❌ 25 accounts is the most, 1 was not added\n[Rename")
	})
}

func TestTheHiscoresDoNotAnswerForLong(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.hiscores.delay = time.Hour
		start := time.Now()
		var names []string
		for i := range 20 {
			names = append(names, fmt.Sprintf("Alt %d", i))
		}
		b.add(t, nora, strings.Join(names, "\n"))
		if got := strings.Count(b.lastShown(t).String(), "⏳ `Alt "); got != 20 {
			t.Errorf("%d accounts wait for the hourly check, want 20:\n%s", got, b.lastShown(t))
		}
		if took := time.Since(start); took > 3*time.Minute {
			t.Errorf("the answer took %v", took)
		}
		b.hiscores.delay = 0
	})
}

func TestANameThatSomebodyElseHas(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.gain(t, "Acc 11", 40)
		b.add(t, nora, "acc-11")
		b.wantShown(t, "Your accounts\nNone yet\n❌ `acc-11` belongs to <@11>\n[Add]")

		// Whoever left loses it, also before the next full list.
		b.discord.leave(ada)
		b.add(t, nora, "acc-11")
		b.wantShown(t, "Your accounts\n✅ `acc-11` · new"+threeButtons)
		if got := b.accountNamed(t, "Acc 11"); got.DiscordUserID != nora || b.week(t, "acc 11") != "50 to 50" {
			t.Errorf("account = %+v, %s, want a fresh one of Nora", got, b.week(t, "acc 11"))
		}
		b.discord.comeBack(ada)
		nextCheckOfEverybody()
		b.add(t, ada, "Acc 11")
		b.wantShown(t, "Your accounts\nNone yet\n❌ `Acc 11` belongs to <@19>\n[Add]")

		// No answer from Discord takes nothing away.
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/members/"+bram) {
				return nil, errors.New("connection reset")
			}
			return nil, nil
		})
		b.add(t, ada, "Acc 12")
		b.wantShown(t, "Your accounts\nNone yet\n❌ `Acc 12` belongs to <@12>\n[Add]")
	})
}

func TestTwoWindowsAtTheSameMoment(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.hiscores.delay = 2 * time.Second
		b.command(nora, "accounts")
		window := b.window(t).Data.CustomID
		for user, name := range map[string]string{nora: "Same Name", "20": "same_name"} {
			b.beginUse(t, user, discordgo.InteractionModalSubmit, windowData(strings.Replace(window, nora, user, 1), "names", name))
		}
		b.wg.Wait()
		b.accountNamed(t, "Same Name")
		b.discord.mu.Lock()
		last := b.discord.shown[len(b.discord.shown)-2:]
		both := last[0].String() + last[1].String()
		b.discord.mu.Unlock()
		if strings.Count(both, "· new") != 1 || strings.Count(both, "belongs to <@") != 1 {
			t.Errorf("answers = %s, want one new account and one refusal", both)
		}

		for _, name := range []string{"One", "Two"} {
			b.beginUse(t, ada, discordgo.InteractionModalSubmit, windowData(strings.Replace(window, nora, ada, 1), "names", name))
		}
		b.wg.Wait()
		for _, name := range []string{"One", "Two"} {
			if b.accountNamed(t, name); b.week(t, name) != "50 to 50" {
				t.Errorf("%s has %s this week", name, b.week(t, name))
			}
		}
	})
}

func TestRenamingAnAccount(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.add(t, ada, "Ada Alt")
		b.gain(t, "Ada Alt", 40)
		b.hiscoresSay(map[string]error{"Nobody": errNotFound, "Slow": errNoAnswer})
		rename := func(from, to string) {
			t.Helper()
			b.command(ada, "accounts")
			b.clickOn(t, ada, "Rename")
			choice := b.lastShown(t)
			b.pick(t, ada, choice, from)
			b.wantWindow(t, "Rename "+from, "The new name in the game")
			b.send(t, ada, to)
		}
		b.command(ada, "accounts")
		b.clickOn(t, ada, "Rename")
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `Ada Alt`\n[Which account do you want to rename? | Acc 11 | Ada Alt]\n[Back]")
		b.clickOn(t, ada, "Back")
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `Ada Alt`"+threeButtons)

		for to, line := range map[string]string{
			"Nobody":              "❌ `Nobody` is not on the hiscores. Is the name right?",
			"way too long a name": "❌ `way too long a name` is not on the hiscores. Is the name right?",
			"acc_12":              "❌ `acc_12` belongs to <@12>",
			"acc-11":              "❌ `acc-11` is one of your accounts already",
			"Ada Alt":             "❌ `Ada Alt` is one of your accounts already",
		} {
			rename("Ada Alt", to)
			b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `Ada Alt`\n"+line+threeButtons)
		}
		rename("Ada Alt", "ADA ALT")
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `ADA ALT` · was `Ada Alt`"+threeButtons)
		rename("ADA ALT", " Ada  Iron ")
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `Ada Iron` · was `ADA ALT`"+threeButtons)
		rename("Ada Iron", "Slow")
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n⏳ `Slow` · was `Ada Iron`. The hiscores do not answer now, so the bot checks it later"+threeButtons)
		if got := b.week(t, "Slow"); got != "10 to 50" {
			t.Errorf("this week = %s, want what it did under its old name", got)
		}
	})
}

func TestRemovingAnAccount(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.pay(t, ada, 13_000)
		b.add(t, ada, "Ada Alt")
		b.clickOn(t, ada, "Remove")
		b.pick(t, ada, b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `Ada Alt`\n[Which account do you want to remove? | Acc 11 | Ada Alt]\n[Back]"), "Ada Alt")
		question := b.wantShown(t, "**Remove `Ada Alt`?**\nWhat it did this week no longer counts. Your points and your rank stay.\n[Remove | Keep it]")
		if question.embeds[0].Color != colorProblem || question.rows[0].Components[0].Style != discordgo.DangerButton || question.rows[0].Components[1].Style != discordgo.SecondaryButton {
			t.Errorf("question = %+v", question)
		}
		b.clickOn(t, ada, "Keep it")
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `Ada Alt`"+threeButtons)

		b.press(t, ada, question.buttonIn(t, "Remove"))
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n➖ `Ada Alt` is removed"+threeButtons)
		b.press(t, ada, question.buttonIn(t, "Remove")) // the old question
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n❌ `Ada Alt` is not there any more"+threeButtons)

		// With one account there is nothing to choose.
		b.clickOn(t, ada, "Remove")
		b.clickOn(t, ada, "Remove")
		b.wantShown(t, "Your accounts\nNone yet\n➖ `Acc 11` is removed\n[Add]")
		b.wantTotals(t, map[string]int{ada: 13_000})
		letSchedulerRun()
		b.wantRoles(t, "11: Emerald")
	})
}

func TestAnAdminChangesTheAccountsOfSomebodyElse(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.discord.names[bram] = "Bram_*`"
		title := "Accounts of Bram\\_\\*\\`\n"
		open := func() { b.command("owner", "accounts", userOption(bram)) }
		open()
		b.wantShown(t, title+"✅ `Acc 12`"+threeButtons)
		b.clickOn(t, "owner", "Rename")
		b.wantWindow(t, "Rename Acc 12", "The new name in the game")
		b.send(t, "owner", "Bram Main")
		b.wantShown(t, title+"✅ `Bram Main` · was `Acc 12`"+threeButtons)
		b.clickOn(t, "owner", "Add")
		b.wantWindow(t, "Add accounts for Bram_*`", "The names in the game, one per line")
		b.send(t, "owner", "Bram 2")
		card := b.wantShown(t, title+"✅ `Bram Main`\n✅ `Bram 2` · new"+threeButtons)
		b.clickOn(t, "owner", "Rename")
		b.pick(t, "owner", b.lastShown(t), "Bram 2")
		b.send(t, "owner", "bram-main")
		b.wantShown(t, title+"✅ `Bram Main`\n✅ `Bram 2`\n❌ `bram-main` is one of these accounts already"+threeButtons)
		b.clickOn(t, "owner", "Remove")
		b.pick(t, "owner", b.lastShown(t), "Bram 2")
		b.wantShown(t, "**Remove `Bram 2`?**\nWhat it did this week no longer counts. The points and the rank of Bram\\_\\*\\` stay.\n[Remove | Keep it]")
		b.clickOn(t, "owner", "Remove")
		b.wantShown(t, title+"✅ `Bram Main`\n➖ `Bram 2` is removed"+threeButtons)

		b.command("owner", "accounts", userOption(nora))
		b.wantShown(t, "Accounts of Nora\nNone yet\n[Add]")
		b.command("owner", "accounts", userOption("owner"))
		b.wantWindow(t, "Add accounts", "Your names in the game, one per line")

		// Not an admin, or not any more.
		b.command(ada, "accounts", userOption(bram))
		b.wantShown(t, "❌ Only admins can do that")
		b.command("owner", "accounts", userOption(bram))
		b.clickOn(t, "owner", "Add")
		window := b.window(t).Data.CustomID
		b.discord.admins["owner"] = false
		before := asJSON(b.accountNamed(t, "Bram Main"))
		for _, label := range []string{"Add", "Rename", "Remove"} {
			b.press(t, "owner", card.buttonIn(t, label))
			b.wantShown(t, "❌ Only admins can do that")
		}
		b.use(t, "owner", discordgo.InteractionModalSubmit, windowData(window, "names", "Bram 3"))
		b.wantShown(t, "❌ Only admins can do that")
		if accounts, err := b.store.AccountsByDiscordID(t.Context(), bram); err != nil || len(accounts) != 1 || asJSON(accounts[0]) != before {
			t.Errorf("accounts = %v, %v, want no change", accounts, err)
		}
		b.discord.admins["owner"] = true

		b.discord.leave(dirk)
		b.command("owner", "accounts", userOption(dirk))
		b.wantShown(t, "❌ <@14> is not in this server")
		b.command("owner", "accounts", userOption("bot"))
		b.wantShown(t, "❌ <@bot> is a bot")
	})
}

// Everything that was open before a restart still works, and finds out what
// happened to the account since.
func TestOldCardsAfterARestart(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.add(t, ada, "Ada Alt")
		card := b.lastShown(t)
		b.clickOn(t, ada, "Rename")
		choice := b.lastShown(t)
		b.clickOn(t, ada, "Back")
		b.clickOn(t, ada, "Rename")
		b.pick(t, ada, choice, "Ada Alt")
		window := b.window(t).Data.CustomID
		b.restart(t)

		b.pick(t, ada, choice, "Ada Alt")
		b.wantWindow(t, "Rename Ada Alt", "The new name in the game")
		b.use(t, ada, discordgo.InteractionModalSubmit, windowData(window, "name", "Ada Iron"))
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `Ada Iron` · was `Ada Alt`"+threeButtons)
		b.press(t, ada, card.buttonIn(t, "Remove"))
		b.wantShown(t, "Your accounts\n✅ `Acc 11`\n✅ `Ada Iron`\n[Which account do you want to remove? | Acc 11 | Ada Iron]\n[Back]")

		const gone = "Your accounts\n✅ `Acc 11`\n✅ `Ada Iron`\n❌ `Ada Alt` is not there any more" + threeButtons
		b.pick(t, ada, choice, "Ada Alt")
		b.wantShown(t, gone)
		b.use(t, ada, discordgo.InteractionModalSubmit, windowData(window, "name", "Other"))
		b.wantShown(t, gone)
	})
}

// The window from before the update does the same as the new one with one name.
func TestOldJoinWindow(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.join(t, nora, "Ada Main")
		b.wantShown(t, "Your accounts\n✅ `Ada Main` · new"+threeButtons)
		if first := b.discord.cards[len(b.discord.cards)-1]; first.Flags != discordgo.MessageFlagsEphemeral {
			t.Error("others can see the answer")
		}
		b.join(t, "20", " ")
		b.wantShown(t, "Your accounts\nNone yet\n[Add]")
	})
}

func TestLongTextsAboutAccountsFit(t *testing.T) {
	owner := accountOwner{id: "12345678901234567890", name: strings.Repeat("*", 32)}
	ref := refTo(1<<40, strings.Repeat("n", 100)).String()
	for _, action := range []string{accountsRemovePick, accountsRenamePick, accountsRemoveYes} {
		if id := accountsID(action, owner.id, ref); len(id) > 100 {
			t.Errorf("custom ID %q has %d characters", id, len(id))
		}
	}
	window := addWindow(owner, accountsAddNew).Data
	if len(window.CustomID) > 100 || len([]rune(window.Title)) > 45 {
		t.Errorf("window = %q, %q", window.CustomID, window.Title)
	}
	var lines []string
	for range 500 {
		lines = append(lines, "❌ `x` is not on the hiscores. Is the name right?")
	}
	if text := accountLines(nil, accountNews{lines: lines}); len(text) > maxCardText || !strings.HasSuffix(text, "\n…") {
		t.Errorf("text of %d characters", len(text))
	}
}

// wantAccountCards checks the cards in the log channel since the last call: who
// is on top, what happened, the color and who did it.
func (b *devBot) wantAccountCards(t *testing.T, want ...string) {
	t.Helper()
	b.discord.mu.Lock()
	cards := b.discord.adminCards
	b.discord.mu.Unlock()
	b.discord.takeAdminLog()
	var got []string
	for _, card := range cards {
		line := fmt.Sprintf("%s\n%x", card.Description, card.Color)
		if card.Author != nil {
			line = card.Author.Name + " (" + card.Author.IconURL + ")\n" + line
		}
		if card.Footer != nil {
			line += "\n" + card.Footer.Text
		}
		got = append(got, line)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("cards for the admins (-want +got):\n%s", diff)
	}
}

func TestAdminsSeeChangedAccounts(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.discord.names[nora], b.discord.avatars[nora] = "No_ra*", "abc"
		b.discord.names["owner"] = "Cleo_"
		const top = "No_ra* (https://cdn.discordapp.com/avatars/19/abc.png)\n"
		b.discord.takeAdminLog()

		b.command(nora, "accounts")
		b.hiscoresSay(map[string]error{"Nobody": errNotFound})
		b.send(t, nora, "Nobody")
		b.wantAccountCards(t)
		b.clickOn(t, nora, "Add")
		b.send(t, nora, "Ada Main\nNobody\nAda Alt\nada main")
		b.wantAccountCards(t, top+"➕ Added `Ada Main` and `Ada Alt`\n57f287")
		b.clickOn(t, nora, "Rename")
		b.pick(t, nora, b.lastShown(t), "Ada Alt")
		b.send(t, nora, "Nobody")
		b.wantAccountCards(t)
		b.clickOn(t, nora, "Rename")
		b.pick(t, nora, b.lastShown(t), "Ada Alt")
		b.send(t, nora, "Ada Iron")
		b.wantAccountCards(t, top+"✏️ `Ada Alt` is now `Ada Iron`\n80848e")
		b.clickOn(t, nora, "Remove")
		b.pick(t, nora, b.lastShown(t), "Ada Iron")
		b.clickOn(t, nora, "Keep it")
		b.wantAccountCards(t)

		b.command("owner", "accounts", userOption(nora))
		b.clickOn(t, "owner", "Add")
		b.send(t, "owner", "A, B, C")
		b.wantAccountCards(t, top+"➕ Added `A`, `B` and `C`\n57f287\nDone by Cleo_")
		b.clickOn(t, "owner", "Rename")
		b.pick(t, "owner", b.lastShown(t), "C")
		b.send(t, "owner", "D")
		b.wantAccountCards(t, top+"✏️ `C` is now `D`\n80848e\nDone by Cleo_")
		b.clickOn(t, "owner", "Remove")
		b.pick(t, "owner", b.lastShown(t), "D")
		b.clickOn(t, "owner", "Remove")
		b.wantAccountCards(t, top+"➖ Removed `D`\ned4245\nDone by Cleo_")

		// Discord does not answer about the member.
		b.clickOn(t, "owner", "Add")
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/members/"+nora) {
				return nil, errors.New("connection reset")
			}
			return nil, nil
		})
		b.send(t, "owner", "E")
		b.wantAccountCards(t, "No_ra* ()\n➕ Added `E`\n57f287\nDone by Cleo_")
	})
}

func TestAPictureForThisServer(t *testing.T) {
	owner := ownerFrom("g1", &discordgo.Member{Nick: "Ada", Avatar: "abc", User: &discordgo.User{ID: "11"}})
	if owner.picture != "https://cdn.discordapp.com/guilds/g1/users/11/avatars/abc.png" || owner.name != "Ada" {
		t.Errorf("owner = %+v", owner)
	}
}
