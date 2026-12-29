package discord

import (
	"cmp"
	"context"
	"net/http"
	"strconv"
	"time"

	"osrs-events/internal/clock"

	"github.com/bwmarrin/discordgo"
)

// rankBucket keeps the requests of the ranks apart from those of the rest of
// the bot, which would otherwise wait for them.
func rankBucket(endpoint string) string { return endpoint + "#ranks" }

func (a api) guildForRanks(ctx context.Context, guildID string) (*discordgo.Guild, error) {
	var guild discordgo.Guild
	endpoint := discordgo.EndpointGuild(guildID)
	return &guild, a.call(ctx, http.MethodGet, endpoint, rankBucket(endpoint), nil, &guild)
}

func (a api) createRole(ctx context.Context, guildID string, params discordgo.RoleParams) (*discordgo.Role, error) {
	var role discordgo.Role
	endpoint := discordgo.EndpointGuildRoles(guildID)
	return &role, a.call(ctx, http.MethodPost, endpoint, rankBucket(endpoint), params, &role)
}

// editRole changes only what is set in params.
func (a api) editRole(ctx context.Context, guildID, roleID string, params discordgo.RoleParams) error {
	return a.call(ctx, http.MethodPatch, discordgo.EndpointGuildRole(guildID, roleID), rankBucket(discordgo.EndpointGuildRole(guildID, "")), params, nil)
}

type rolePosition struct {
	ID       string `json:"id"`
	Position int    `json:"position"`
}

func (a api) orderRoles(ctx context.Context, guildID string, positions []rolePosition) error {
	endpoint := discordgo.EndpointGuildRoles(guildID)
	return a.call(ctx, http.MethodPatch, endpoint, rankBucket(endpoint)+"/order", positions, nil)
}

func (a api) memberForRanks(ctx context.Context, guildID, userID string) (*discordgo.Member, error) {
	var member discordgo.Member
	return &member, a.call(ctx, http.MethodGet, discordgo.EndpointGuildMember(guildID, userID), rankBucket(discordgo.EndpointGuildMember(guildID, "")), nil, &member)
}

func (a api) addRole(ctx context.Context, guildID, userID, roleID string) error {
	return a.changeMemberRole(ctx, http.MethodPut, guildID, userID, roleID)
}

func (a api) removeRole(ctx context.Context, guildID, userID, roleID string) error {
	return a.changeMemberRole(ctx, http.MethodDelete, guildID, userID, roleID)
}

func (a api) changeMemberRole(ctx context.Context, method, guildID, userID, roleID string) error {
	return a.call(ctx, method, discordgo.EndpointGuildMemberRole(guildID, userID, roleID), rankBucket(discordgo.EndpointGuildMemberRole(guildID, "", "")), nil, nil)
}

// snowflake returns the ID that Discord gives to something made after d from
// now, in the real time.
func snowflake(d time.Duration) string {
	const discordEpoch = 1420070400000 // ms
	return strconv.FormatInt((clock.ToReal(clock.Now()).Add(d).UnixMilli()-discordEpoch)<<22, 10)
}

// compareIDs compares IDs of Discord by the time they were made.
func compareIDs(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
}
