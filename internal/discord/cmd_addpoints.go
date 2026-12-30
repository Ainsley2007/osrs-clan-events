package discord

import (
	"errors"
	"fmt"
	"strconv"

	"osrs-events/internal/competition"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) addPointsCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "addpoints",
			Description:              "Add points to a participant (admin only)",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionUser,
					Name:        "user",
					Description: "The user to add points to",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionInteger,
					Name:        "amount",
					Description: "Points to add (negative to subtract)",
					Required:    true,
				},
			},
		},
		Handler: b.handleAddPoints,
	}
}

func (b *Bot) handleAddPoints(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.GuildID == "" {
		respondError(s, i.Interaction, errors.New("this command can only be used in a server"))
		return
	}
	actor, ok := requireAdmin(s, i)
	if !ok {
		return
	}

	data := i.ApplicationCommandData()
	var targetUserID string
	var amount int
	for _, opt := range data.Options {
		switch opt.Name {
		case "user":
			targetUserID = opt.UserValue(s).ID
		case "amount":
			amount = int(opt.IntValue())
		}
	}
	if targetUserID == "" {
		respondError(s, i.Interaction, errors.New("user is required"))
		return
	}

	ctx, cancel := cmdContext()
	defer cancel()
	rankChanged, err := b.pointsService.AddCorrection(ctx, i.GuildID, targetUserID, actor.ID, amount)
	if err != nil {
		if errors.Is(err, competition.ErrParticipantNotFound) {
			respondError(s, i.Interaction, errors.New("that user is not a participant in this server"))
			return
		}
		respondError(s, i.Interaction, err)
		return
	}

	respondSuccess(s, i.Interaction, fmt.Sprintf("✅ Added %s points to <@%s>.", formatPoints(int64(amount)), targetUserID))
	logMsg := fmt.Sprintf("➕ <@%s> gave <@%s> %s", actor.ID, targetUserID, pointsText(amount))
	if amount < 0 {
		logMsg = fmt.Sprintf("➖ <@%s> took %s from <@%s>", actor.ID, pointsText(-amount), targetUserID)
	}
	b.wg.Go(func() {
		b.logAction(ctx, i.GuildID, logMsg)
		if rankChanged {
			b.ranks.publishSoon() // after the line about the points, which is the reason for the post
		}
	})

	b.leaderboardService.RefreshLeaderboards(ctx, i.GuildID)
}

func formatPoints(n int64) string {
	return strconv.FormatInt(n, 10)
}
