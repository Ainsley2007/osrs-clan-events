package discord

import (
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/scheduler"

	"github.com/bwmarrin/discordgo"
)

// SessionNotifier implements scheduler.Notifier using a Discord session.
type SessionNotifier struct {
	session *discordgo.Session
}

// NewSessionNotifier returns a SessionNotifier that sends through session.
func NewSessionNotifier(session *discordgo.Session) *SessionNotifier {
	return &SessionNotifier{session: session}
}

// SendRolloverCompleteLog posts the rollover summary to a guild's log channel.
func (n *SessionNotifier) SendRolloverCompleteLog(channelID string, completed, new []scheduler.RolloverEvent, unresolvedRSNs []string) {
	sendRolloverCompleteLog(n.session, channelID, completed, new, unresolvedRSNs)
}

// SendAccountNotFoundDM tells a user that rsn could not be found on the hiscores.
func (n *SessionNotifier) SendAccountNotFoundDM(discordUserID, guildID, rsn string) error {
	return sendAccountNotFoundDM(n.session, discordUserID, guildID, rsn)
}

func sendAccountNotFoundDM(s *discordgo.Session, discordUserID, guildID, rsn string) error {
	if s == nil {
		return nil
	}
	if discordUserID == "" || rsn == "" {
		return nil
	}

	dmChannel, err := s.UserChannelCreate(discordUserID)
	if err != nil {
		return classifyDMError(err)
	}

	embed := &discordgo.MessageEmbed{
		Title: "Action Required: OSRS Account Not Found",
		Description: fmt.Sprintf(
			"We couldn't fetch stats for **%s** in one of your competitions.\n\nThis usually means the account was renamed or removed from Hiscores.\nPlease use `/rename` in your server to update this account name.\n\nServer ID: `%s`",
			rsn,
			guildID,
		),
		Color:     0xFF9900,
		Timestamp: clock.Now().Format(time.RFC3339),
	}

	_, err = s.ChannelMessageSendEmbed(dmChannel.ID, embed)
	return classifyDMError(err)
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

func sendRolloverCompleteLog(s *discordgo.Session, channelID string, completedEvents, newEvents []scheduler.RolloverEvent, unresolvedRSNs []string) {
	if s == nil || channelID == "" {
		return
	}
	embed := rolloverCompleteEmbed(completedEvents, newEvents, unresolvedRSNs)
	if _, err := s.ChannelMessageSendEmbed(channelID, embed); err != nil {
		log.Printf("Failed to send embed to channel %s: %v", channelID, err)
	}
}

// rolloverCompleteEmbed builds the Rollover Log message.
func rolloverCompleteEmbed(completedEvents, newEvents []scheduler.RolloverEvent, unresolvedRSNs []string) *discordgo.MessageEmbed {
	var description strings.Builder

	if len(completedEvents) > 0 {
		description.WriteString("**Completed Competitions:**\n")
		for _, event := range completedEvents {
			description.WriteString(fmt.Sprintf("- %s: %s (Week %d)\n", eventDisplayName(event.EventType), event.MetricName, event.WeekNumber))
			description.WriteString(fmt.Sprintf("  - Points: %s\n", event.Payout))
		}
		description.WriteString("\n")
	}

	if len(newEvents) > 0 {
		description.WriteString("**New Competitions Started:**\n")
		for _, event := range newEvents {
			description.WriteString(fmt.Sprintf("- %s: %s (Week %d)\n", eventDisplayName(event.EventType), event.MetricName, event.WeekNumber))
			if picked := formatPickedBy(event.PickedBy, event.MetricName); picked != "" {
				description.WriteString(fmt.Sprintf("  - Picked by: %s\n", picked))
			}
			if event.PickNote != "" {
				description.WriteString(fmt.Sprintf("  - ⚠️ %s\n", event.PickNote))
			}
		}
		description.WriteString("\n")
	}

	description.WriteString("Competitions rolled over automatically.")

	if len(unresolvedRSNs) > 0 {
		description.WriteString("\n\n")
		description.WriteString(formatUnresolvedMissingAccounts(unresolvedRSNs))
	}

	return &discordgo.MessageEmbed{
		Title:       "🔄 Weekly Rollover Complete",
		Description: description.String(),
		Color:       0x00AA00,
		Timestamp:   clock.Now().Format(time.RFC3339),
	}
}

func formatUnresolvedMissingAccounts(rsns []string) string {
	unique := make(map[string]struct{}, len(rsns))
	for _, rsn := range rsns {
		unique[rsn] = struct{}{}
	}
	uniqueRSNs := make([]string, 0, len(unique))
	for rsn := range unique {
		uniqueRSNs = append(uniqueRSNs, rsn)
	}
	sort.Strings(uniqueRSNs)

	return fmt.Sprintf(
		"**Unresolved Missing Accounts:** %d\n\n%s",
		len(uniqueRSNs),
		rsnPreview(uniqueRSNs),
	)
}

// rsnPreview joins rsns, cut off so they fit in a message.
func rsnPreview(rsns []string) string {
	preview := strings.Join(rsns, ", ")
	if len(preview) > 900 {
		preview = preview[:900] + "..."
	}
	return preview
}

func eventDisplayName(eventType database.EventType) string {
	if eventType == database.EventTypeBOTW {
		return "Boss of the Week"
	}
	return "Skill of the Week"
}
