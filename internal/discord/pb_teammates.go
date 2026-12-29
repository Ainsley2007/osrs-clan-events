package discord

import (
	"fmt"
	"regexp"
	"strings"

	"osrs-events/internal/database"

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

func resolvePBTeammates(session *discordgo.Session, guildID, submitterID, raw string) ([]database.ProofMember, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	ids := parseDiscordMentionIDs(raw)
	if len(ids) == 0 {
		return nil, fmt.Errorf("no valid teammate mentions found; use @ to tag clan members")
	}
	if len(ids) > MaxPBTeammates {
		return nil, fmt.Errorf("maximum %d teammates allowed", MaxPBTeammates)
	}

	seen := map[string]struct{}{submitterID: {}}
	teammates := make([]database.ProofMember, 0, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("duplicate teammate mention")
		}
		seen[id] = struct{}{}

		member, err := session.GuildMember(guildID, id)
		if err != nil {
			return nil, fmt.Errorf("teammate <@%s> is not a member of this server", id)
		}
		teammates = append(teammates, database.ProofMember{DiscordUserID: id, DisplayName: guildMemberDisplayName(member)})
	}
	return teammates, nil
}
