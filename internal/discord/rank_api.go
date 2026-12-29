package discord

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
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

// sendOnce posts a message with files that pings nobody. If Discord already has a
// message with the same nonce from the last minutes, it does not make another.
func (a api) sendOnce(ctx context.Context, channelID, nonce string, message *discordgo.MessageSend) error {
	message.AllowedMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}
	body := struct {
		*discordgo.MessageSend
		Nonce        string `json:"nonce"`
		EnforceNonce bool   `json:"enforce_nonce"`
	}{message, nonce, true}
	endpoint := discordgo.EndpointChannelMessages(channelID)
	return a.callWithFiles(ctx, http.MethodPost, endpoint, rankBucket(endpoint), body, message.Files, nil)
}

// rankMessagesAfter returns up to 100 messages that directly follow messageID.
func (a api) rankMessagesAfter(ctx context.Context, channelID, messageID string) ([]*discordgo.Message, error) {
	return a.messages(ctx, channelID, rankBucket(discordgo.EndpointChannelMessages(channelID)), url.Values{"after": {messageID}})
}

// updateClicked answers the click on a button by changing the text above its
// message and removing its buttons.
func (a api) updateClicked(ctx context.Context, i *discordgo.Interaction, content string) error {
	// discordgo.InteractionResponseData would also remove the card.
	type data struct {
		Content         string                            `json:"content"`
		Components      []discordgo.MessageComponent      `json:"components"`
		AllowedMentions *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
	}
	endpoint := discordgo.EndpointInteractionResponse(i.ID, i.Token)
	return a.call(ctx, http.MethodPost, endpoint, endpoint, map[string]any{
		"type": discordgo.InteractionResponseUpdateMessage,
		"data": data{content, []discordgo.MessageComponent{}, &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}},
	}, nil)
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
