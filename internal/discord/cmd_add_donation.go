package discord

import (
	"errors"
	"fmt"

	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) addDonationCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:                     "add-donation",
			Description:              "Add a donation entry (admin only)",
			DefaultMemberPermissions: ptr(int64(discordgo.PermissionAdministrator)),
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionUser,
					Name:        "user",
					Description: "The user who made the donation",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionNumber,
					Name:        "amount",
					Description: "Donation amount in millions (e.g. 1.5 = 1.5m, 100 = 100m)",
					Required:    true,
					MinValue:    ptr(1.0),
				},
			},
		},
		Handler: b.handleAddDonation,
	}
}

func (b *Bot) handleAddDonation(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.GuildID == "" {
		respondError(s, i.Interaction, errors.New("this command can only be used in a server"))
		return
	}
	actor, ok := requireAdmin(s, i)
	if !ok {
		return
	}

	ctx, cancel := cmdContext()
	defer cancel()
	data := i.ApplicationCommandData()

	var targetUserID string
	var amountM float64
	for _, opt := range data.Options {
		switch opt.Name {
		case "user":
			targetUserID = opt.UserValue(s).ID
		case "amount":
			amountM = opt.FloatValue()
		}
	}

	if targetUserID == "" {
		respondError(s, i.Interaction, errors.New("user is required"))
		return
	}

	// Check if donation channel is set (hidden error if not)
	guild, err := b.guildService.Guild(ctx, i.GuildID)
	if err != nil && !errors.Is(err, database.ErrNotFound) {
		respondError(s, i.Interaction, fmt.Errorf("load guild settings: %w", err))
		return
	}
	if err != nil || guild.DonationChannelID == "" {
		respondError(s, i.Interaction, errors.New("donation channel not configured. Use /setup-donation-channel first"))
		return
	}

	amountGP := int64(amountM * 1_000_000)
	if amountGP <= 0 {
		respondError(s, i.Interaction, errors.New("donation amount must be positive"))
		return
	}

	err = b.donationService.AddDonation(ctx, i.GuildID, targetUserID, amountGP, actor.ID)
	if err != nil {
		respondError(s, i.Interaction, fmt.Errorf("add donation: %w", err))
		return
	}

	b.logger.Printf("[Guild %s] Donation added: %d gp from %s by %s", i.GuildID, amountGP, targetUserID, actor.ID)
	respondSuccess(s, i.Interaction, fmt.Sprintf("✅ Added `%s` to clan fund from <@%s>.", formatAmountM(amountGP), targetUserID))

	if err := b.donationBoard.UpdateLeaderboard(ctx, i.GuildID); err != nil {
		// Log error but don't fail the command
		b.logger.Printf("Failed to update donation leaderboard: %v", err)
	}

	logMsg := fmt.Sprintf("➕ <@%s> added `%s` to clan fund from <@%s>.", actor.ID, formatAmountM(amountGP), targetUserID)
	b.logAction(ctx, i.GuildID, logMsg)
}
