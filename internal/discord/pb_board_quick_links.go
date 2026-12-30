package discord

import (
	"context"
	"errors"
	"fmt"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"

	"github.com/bwmarrin/discordgo"
)

const (
	// QuickLinksEmbedTitle is the title of the PB quick-links message.
	QuickLinksEmbedTitle      = "Quick Links"
	quickLinksHiddenFieldName = "\u200b"
)

func discordMessageJumpURL(guildID, channelID, messageID string) string {
	return fmt.Sprintf("https://discord.com/channels/%s/%s/%s", guildID, channelID, messageID)
}

func quickLinksGroupTitleLink(groupName, guildID, channelID, messageID string) string {
	return fmt.Sprintf("[%s](%s)", groupTitle(groupName), discordMessageJumpURL(guildID, channelID, messageID))
}

func buildQuickLinksFieldValue(groupName, guildID, channelID, messageID string, categories []*database.PBCategory) string {
	value := quickLinksGroupTitleLink(groupName, guildID, channelID, messageID)
	for _, category := range categories {
		if category == nil {
			continue
		}
		value += "\n• " + category.DisplayName
	}
	return value
}

func buildQuickLinksEmbed(guildID, channelID string, groups []*pbCategoryGroup, messageIDs map[string]string) *discordgo.MessageEmbed {
	fields := make([]*discordgo.MessageEmbedField, 0, len(groups))
	for _, group := range groups {
		if group == nil {
			continue
		}
		messageID := messageIDs[group.Name]
		if messageID == "" {
			continue
		}

		var categories []*database.PBCategory
		if !group.RulesOnly {
			categories = group.Categories
		}

		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   quickLinksHiddenFieldName,
			Value:  buildQuickLinksFieldValue(group.Name, guildID, channelID, messageID, categories),
			Inline: false,
		})
	}

	return &discordgo.MessageEmbed{
		Title:  QuickLinksEmbedTitle,
		Color:  0x64748B,
		Fields: fields,
	}
}

func (b *pbBoard) syncQuickLinks(ctx context.Context, guildID, channelID string, groups []*pbCategoryGroup, messageIDs map[string]string) error {
	embed := buildQuickLinksEmbed(guildID, channelID, groups, messageIDs)
	if len(embed.Fields) == 0 {
		return fmt.Errorf("quick links embed has no fields")
	}

	now := clock.Now()
	state, err := b.store.PBGroupBundleMessage(ctx, guildID, pb.QuickLinksStateGroupName)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		return err
	}
	if err == nil && state.MessageID != "" {
		_, lookupErr := b.session.ChannelMessage(state.ChannelID, state.MessageID)
		if lookupErr != nil && !isGoneErr(lookupErr) {
			return fmt.Errorf("look up quick links message: %w", &apiError{lookupErr})
		}
		if lookupErr != nil {
			state.MessageID = ""
		}
	}
	if err != nil || state.MessageID == "" {
		msg, err := b.session.ChannelMessageSendEmbed(channelID, embed)
		if err != nil {
			return fmt.Errorf("post quick links message: %w", &apiError{err})
		}
		return b.store.UpsertPBGroupBundleMessage(context.WithoutCancel(ctx), &database.PBLeaderboardMessage{
			GuildID:   guildID,
			GroupName: pb.QuickLinksStateGroupName,
			ChannelID: channelID,
			MessageID: msg.ID,
			UpdatedAt: now,
		})
	}

	embeds := []*discordgo.MessageEmbed{embed}
	if _, err := b.session.ChannelMessageEditComplex(&discordgo.MessageEdit{
		ID:      state.MessageID,
		Channel: state.ChannelID,
		Embeds:  &embeds,
	}); err != nil {
		return fmt.Errorf("update quick links message: %w", &apiError{err})
	}

	state.UpdatedAt = now
	return b.store.UpsertPBGroupBundleMessage(ctx, state)
}

func groupMessageIDsFromStates(states []*database.PBLeaderboardMessage) map[string]string {
	ids := make(map[string]string)
	for _, state := range states {
		if state == nil || state.GroupName == pb.QuickLinksStateGroupName || state.MessageID == "" {
			continue
		}
		ids[state.GroupName] = state.MessageID
	}
	return ids
}
