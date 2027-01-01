package discord

import (
	"errors"
	"fmt"
	"log"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) addPointsCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "addpoints",
			Description:              "Give a member points (admins)",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionUser,
					Name:        "user",
					Description: "Who gets the points",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionInteger,
					Name:        "amount",
					Description: "How many points; below zero takes them away",
					Required:    true,
				},
			},
		},
		Handler: b.handleAddPoints,
	}
}

func (b *Bot) handleAddPoints(s *discordgo.Session, i *discordgo.InteractionCreate) {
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

	if err := respondDeferred(s, i.Interaction); err != nil {
		log.Printf("Failed to defer addpoints interaction: %v", withoutLink(withoutLink(err)))
		return
	}
	ctx, cancel := cmdContext()
	defer cancel()
	if _, err := b.members.find(ctx, i.GuildID, targetUserID); err != nil {
		editDeferredError(s, i.Interaction, "", err)
		return
	}
	rankChanged, err := b.pointsService.AddCorrection(ctx, i.GuildID, targetUserID, actor.ID, amount)
	if err != nil {
		editDeferredError(s, i.Interaction, "", err)
		return
	}

	reply := fmt.Sprintf("✅ <@%s> got %s", targetUserID, pointsText(amount))
	logMsg := fmt.Sprintf("➕ <@%s> gave <@%s> %s", actor.ID, targetUserID, pointsText(amount))
	if amount < 0 {
		reply = fmt.Sprintf("✅ <@%s> lost %s", targetUserID, pointsText(-amount))
		logMsg = fmt.Sprintf("➖ <@%s> took %s from <@%s>", actor.ID, pointsText(-amount), targetUserID)
	}
	editDeferredContent(s, i.Interaction, reply)
	b.wg.Go(func() {
		b.logAction(ctx, i.GuildID, logMsg)
		if rankChanged {
			b.ranks.publishSoon() // after the line about the points, which is the reason for the post
		}
	})

	b.leaderboardService.RefreshLeaderboards(ctx, i.GuildID)
}
