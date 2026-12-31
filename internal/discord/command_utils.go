package discord

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

const cmdTimeout = 30 * time.Second
const guildInitTimeout = 3 * time.Minute

func cmdContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), cmdTimeout)
}

func guildInitContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), guildInitTimeout)
}

func interactionActor(i *discordgo.InteractionCreate) (*discordgo.User, bool) {
	if i == nil {
		return nil, false
	}
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User, true
	}
	if i.User != nil {
		return i.User, true
	}
	return nil, false
}

func interactionActorID(i *discordgo.InteractionCreate) (string, bool) {
	user, ok := interactionActor(i)
	if !ok || user.ID == "" {
		return "", false
	}
	return user.ID, true
}

func ptr[T any](v T) *T { return &v }

// formatNumber writes n with thousands separators, e.g. -1234567 as "-1,234,567".
func formatNumber(n int64) string {
	s := strconv.FormatInt(n, 10)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	if len(s) <= 3 {
		return sign + s
	}
	var result strings.Builder
	result.WriteString(sign)
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			result.WriteRune(',')
		}
		result.WriteRune(r)
	}
	return result.String()
}
