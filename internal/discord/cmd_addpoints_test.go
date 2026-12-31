package discord

import (
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func TestAddPoints(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.pointsStart = time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
		b.start(t)
		b.command("owner", "start")
		b.discord.gone["stranger"] = true
		add := func(admin, user string, amount float64) string {
			return b.command(admin, "addpoints",
				&discordgo.ApplicationCommandInteractionDataOption{Name: "user", Type: discordgo.ApplicationCommandOptionUser, Value: user},
				&discordgo.ApplicationCommandInteractionDataOption{Name: "amount", Type: discordgo.ApplicationCommandOptionInteger, Value: amount})
		}

		for _, option := range b.handlers["addpoints"].Definition.Options {
			if option.Name != "user" && option.Name != "amount" {
				t.Errorf("/addpoints still has the option %q", option.Name)
			}
		}
		wantContains(t, "reply", add("owner", "user", 1500), "✅ <@user> got 1,500 points")
		wantContains(t, "reply", add("owner", "user", -300), "✅ <@user> lost 300 points")
		wantContains(t, "reply for a stranger", add("owner", "stranger", 5), "❌ <@stranger> is not in this server")
		wantContains(t, "reply for a bot", add("owner", "bot", 5), "❌ <@bot> is a bot")
		wantContains(t, "reply for a member", add("user", "user", 5), "❌ Only admins can do that")
		if total, err := b.store.TotalPoints(t.Context(), "g1", "user"); err != nil || total != 1200 {
			t.Errorf("total = %d, %v, want 1200", total, err)
		}
		wantContains(t, "board", b.card(t, "🏆 Most points in Quarter 4").Description, "🥇 **<@user>** · 1,200 points")
		add("owner", "user", -5000) // more than the member has
		if got := b.card(t, "🏆").Description; strings.Contains(got, "<@user>") || !strings.Contains(got, "Nobody has points yet") {
			t.Errorf("board = %q, want nobody with a score below zero", got)
		}
	})
}

func TestLinesOfCommandsInTheAdminLog(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.pay(t, ada, 40_000) // so that no command changes the rank, which gives a post of its own
		b.startOfMinute(t)
		b.addPoints(ada, 10_000)
		b.wantLogLines(t, "➕ <@owner> gave <@11> 10,000 points")
		b.addPoints(ada, 1)
		b.wantLogLines(t, "➕ <@owner> gave <@11> 1 point")
		b.addPoints(ada, -5_000)
		b.wantLogLines(t, "➖ <@owner> took 5,000 points from <@11>")
		b.command("owner", "force-next", textOption("boss", "zulrah"), textOption("skill", "Mining"))
		b.wantLogLines(t, "👑 <@owner> picked the next Boss of the Week: **Zulrah**", "👑 <@owner> picked the next Skill of the Week: **Mining**")
		b.command(bram, "exit")
		b.wantLogLines(t, "🚪 <@12> left, with all accounts")
		b.command("owner", "exit", &discordgo.ApplicationCommandInteractionDataOption{Name: "user", Type: discordgo.ApplicationCommandOptionUser, Value: cleo})
		b.wantLogLines(t, "🚪 <@owner> took out <@13>, with all accounts")
	})
}
