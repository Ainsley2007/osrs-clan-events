package discord

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"osrs-events/internal/database"
	"osrs-events/internal/usererr"

	"github.com/bwmarrin/discordgo"
)

// MaxPBTeammates is the most teammates a PB submission can list.
const MaxPBTeammates = 4

var discordMentionPattern = regexp.MustCompile(`<@!?(\d+)>`)

func parseDiscordMentionIDs(raw string) []string {
	matches := discordMentionPattern.FindAllStringSubmatch(raw, -1)
	ids := make([]string, 0, len(matches))
	for _, match := range matches {
		if len(match) >= 2 {
			ids = append(ids, match[1])
		}
	}
	return ids
}

func guildMemberDisplayName(member *discordgo.Member) string {
	if member == nil {
		return "Unknown"
	}
	if strings.TrimSpace(member.Nick) != "" {
		return member.Nick
	}
	if member.User != nil {
		if strings.TrimSpace(member.User.GlobalName) != "" {
			return member.User.GlobalName
		}
		return member.User.Username
	}
	return "Unknown"
}

// resolvePBTeammates returns the members that are tagged in raw, who take part
// from then on.
func (b *Bot) resolvePBTeammates(ctx context.Context, guildID, submitterID, raw string) ([]database.ProofMember, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	ids := parseDiscordMentionIDs(raw)
	if len(ids) == 0 {
		return nil, usererr.Error("tag your teammates with @")
	}
	if len(ids) > MaxPBTeammates {
		return nil, usererr.New("at most %d teammates", MaxPBTeammates)
	}

	seen := map[string]struct{}{submitterID: {}}
	teammates := make([]database.ProofMember, 0, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			return nil, usererr.Error("you tagged somebody twice")
		}
		seen[id] = struct{}{}

		member, err := b.session.GuildMember(guildID, id)
		if isNoMember(err) {
			return nil, usererr.New("<@%s> is not in this server", id)
		}
		if err != nil {
			return nil, fmt.Errorf("load teammate %s: %w", id, err)
		}
		if member.User == nil || !member.User.Bot {
			if err := b.members.ensure(ctx, guildID, id); err != nil {
				return nil, err
			}
		}
		teammates = append(teammates, database.ProofMember{DiscordUserID: id, DisplayName: guildMemberDisplayName(member)})
	}
	return teammates, nil
}
