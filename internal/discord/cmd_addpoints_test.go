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
		wantContains(t, "reply", add("owner", "user", 1500), "Added 1500 points to <@user>")
		wantContains(t, "reply", add("owner", "user", -300), "Added -300 points to <@user>")
		wantContains(t, "reply for a stranger", add("owner", "stranger", 5), "not a participant")
		wantContains(t, "reply for a member", add("user", "user", 5), "you must be an administrator")
		if total, err := b.store.TotalPoints(t.Context(), "g1", "user"); err != nil || total != 1200 {
			t.Errorf("total = %d, %v, want 1200", total, err)
		}
		wantContains(t, "board", b.card(t, "🏆 Most points in Quarter 4").Description, "🥇 **<@user>** · 1,200 points")
		add("owner", "user", -5000) // more than the member has
		if got := b.card(t, "🏆").Description; strings.Contains(got, "<@user>") || !strings.Contains(got, "Nobody has points in this quarter yet.") {
			t.Errorf("board = %q, want nobody with a score below zero", got)
		}
	})
}
