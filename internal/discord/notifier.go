package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"
	"osrs-events/internal/scheduler"

	"github.com/bwmarrin/discordgo"
)

// SessionNotifier implements scheduler.Notifier using a Discord session.
type SessionNotifier struct {
	api api
}

// NewSessionNotifier returns a SessionNotifier that sends through api.
func NewSessionNotifier(api api) *SessionNotifier {
	return &SessionNotifier{api: api}
}

// SendRolloverCompleteLog posts the rollover summary to a guild's log channel.
func (n *SessionNotifier) SendRolloverCompleteLog(ctx context.Context, channelID string, completed, new []scheduler.RolloverEvent, unresolvedRSNs []string) {
	if err := n.api.sendEmbed(ctx, channelID, rolloverCompleteEmbed(completed, new, unresolvedRSNs)); err != nil {
		log.Printf("Failed to send the Rollover Log to channel %s: %v", channelID, err)
	}
}

// SendAccountNotFoundDM tells a member that an account is not on the hiscores,
// with a button to change its name.
func (n *SessionNotifier) SendAccountNotFoundDM(ctx context.Context, missing *database.MissingAccountNotification) error {
	card, buttons := missingAccountMessage(missing.GuildID, refTo(missing.AccountID, missing.RSN), missing.RSN)
	return classifyDMError(n.api.directMessage(ctx, missing.DiscordUserID, &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{card}, Components: buttons}))
}

// errCodeNoMutualGuilds is Discord's "Cannot send messages to this user due
// to having no mutual guilds"; discordgo has no constant for it.
const errCodeNoMutualGuilds = 50278

// classifyDMError wraps errors that mean the user can never be DMed with
// scheduler.ErrDMUnreachable.
func classifyDMError(err error) error {
	var restErr *discordgo.RESTError
	if errors.As(err, &restErr) && restErr.Message != nil {
		switch restErr.Message.Code {
		case discordgo.ErrCodeCannotSendMessagesToThisUser, errCodeNoMutualGuilds:
			return fmt.Errorf("%w: %w", scheduler.ErrDMUnreachable, err)
		}
	}
	return err
}

// rolloverCompleteEmbed tells the admins about a new week.
func rolloverCompleteEmbed(completedEvents, newEvents []scheduler.RolloverEvent, unresolvedRSNs []string) *discordgo.MessageEmbed {
	var parts []string
	if len(newEvents) > 0 {
		var lines []string
		for _, event := range newEvents {
			lines = append(lines, eventEmoji(event.EventType)+" "+joinParts("**"+event.MetricName+"**", pickedByLabel(event.PickedBy)))
			for _, note := range event.PickNotes {
				lines = append(lines, "⚠️ "+note)
			}
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}
	if len(completedEvents) > 0 {
		lines := []string{"**Last week**"}
		for _, event := range completedEvents {
			lines = append(lines, eventEmoji(event.EventType)+" "+joinParts(event.MetricName, event.Payout.String()))
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}
	if len(unresolvedRSNs) > 0 {
		parts = append(parts, "⚠️ Not on the hiscores: "+accountList(unresolvedRSNs))
	}
	return &discordgo.MessageEmbed{
		Title:       "🔄 A new week started",
		Description: strings.Join(parts, "\n\n"),
		Color:       0x00AA00,
	}
}

// accountList writes "`A`, `B`" in order, every account once, as people read them.
func accountList(rsns []string) string {
	var names []string
	for _, rsn := range slices.Compact(slices.Sorted(slices.Values(rsns))) {
		names = append(names, "`"+devplayers.AccountName(rsn)+"`")
	}
	return rsnPreview(names)
}

// rsnPreview joins as many names as fit in a message.
func rsnPreview(names []string) string {
	const maxLength = 3000 // a description holds 4096
	length := 0
	for i, name := range names {
		if length += len(name) + 2; length > maxLength {
			return strings.Join(names[:i], ", ") + "..."
		}
	}
	return strings.Join(names, ", ")
}

func eventEmoji(eventType database.EventType) string {
	if eventType == database.EventTypeBOTW {
		return "🎯"
	}
	return "📚"
}

func eventDisplayName(eventType database.EventType) string {
	if eventType == database.EventTypeBOTW {
		return "Boss of the Week"
	}
	return "Skill of the Week"
}
