package discord

import (
	"errors"
	"log"

	"github.com/bwmarrin/discordgo"
)

// hasAdminPermission asks Discord, for a reaction: that comes without rights.
func hasAdminPermission(s *discordgo.Session, guildID, userID string) bool {
	guild, err := s.Guild(guildID)
	if err != nil {
		log.Printf("Admin check for user %s in guild %s: load guild: %v; treating as not admin", userID, guildID, err)
		return false
	}

	if guild.OwnerID == userID {
		return true
	}

	member, err := s.GuildMember(guildID, userID)
	if err != nil {
		log.Printf("Admin check for user %s in guild %s: load member: %v; treating as not admin", userID, guildID, err)
		return false
	}

	for _, roleID := range member.Roles {
		role, err := s.State.Role(guildID, roleID)
		if err != nil {
			continue
		}
		if role.Permissions&discordgo.PermissionAdministrator != 0 {
			return true
		}
	}

	return false
}

// requireGuildActor returns who used a command in a server.
func requireGuildActor(s *discordgo.Session, i *discordgo.InteractionCreate) (*discordgo.User, bool) {
	if i.GuildID == "" {
		respondError(s, i.Interaction, errNotInServer)
		return nil, false
	}
	actor, ok := interactionActor(i)
	if !ok {
		respondError(s, i.Interaction, errors.New("could not resolve command user"))
		return nil, false
	}
	return actor, true
}

// requireAdmin returns the admin who used a command or a button. It does not ask
// Discord, because the first answer must come within 3 seconds.
func requireAdmin(s *discordgo.Session, i *discordgo.InteractionCreate) (*discordgo.User, bool) {
	actor, ok := requireGuildActor(s, i)
	if !ok {
		return nil, false
	}
	if !isAdmin(i) {
		respondError(s, i.Interaction, errAdminsOnly)
		return nil, false
	}
	return actor, true
}
