package discord

import (
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/database"
)

func TestAddPoints(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		if err := b.store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1", LogChannelID: "logs", BOTWOverallChannelID: "overall", BOTWOverallMsgID: "1"}); err != nil {
			t.Fatalf("SaveGuild: %v", err)
		}
		b.stop()
		b.pointsStart = time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
		b.start(t)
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
		board := b.discord.embeds["/channels/overall/messages/1"]
		wantContains(t, "board", board.Title+board.Description, "Quarter 4", "🥇 <@user> - points: `1,200`")
	})
}
