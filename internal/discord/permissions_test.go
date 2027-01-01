package discord

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Discord sends the rights of a member along with a command and a button.
func TestAnAdminIsKnownWithoutAskingDiscord(t *testing.T) {
	commands := map[string][]*discordgo.ApplicationCommandInteractionDataOption{
		"addpoints": {
			{Name: "user", Type: discordgo.ApplicationCommandOptionUser, Value: ada},
			{Name: "amount", Type: discordgo.ApplicationCommandOptionInteger, Value: 40.0},
		},
		"force-next":            {textOption("boss", "Zulrah")},
		"setup-logging-channel": {{Name: "channel", Type: discordgo.ApplicationCommandOptionChannel, Value: "logs"}},
		"dev-jump":              {textOption("to", "friday")},
		"dev-players":           {textOption("action", "add")},
	}
	runProofs(t, func(t *testing.T, b *devBot) {
		b.startWeek(t)
		var before []string // requests before the first answer
		answered := false
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/interactions/") {
				answered = true
			}
			if answered {
				return nil, nil
			}
			before = append(before, r.Method+" "+r.URL.Path)
			return nil, errors.New("connection reset")
		})
		for name, options := range commands {
			for user, isAdmin := range map[string]bool{"owner": true, ada: false} {
				before, answered = nil, false
				refused := strings.Contains(b.command(user, name, options...), "Only admins can do that")
				if refused == isAdmin {
					t.Errorf("/%s by %s: refused = %v", name, user, refused)
				}
				if len(before) != 0 {
					t.Errorf("/%s by %s: requests before the answer = %q, want none", name, user, before)
				}
			}
		}
	})
}
