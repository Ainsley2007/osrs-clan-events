package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"

	"github.com/bwmarrin/discordgo"
)

// eventBoard renders the weekly BOTW and SOTW leaderboards, and the leaderboard
// of the quarter in the BOTW overall message.
type eventBoard struct {
	store   eventBoardStore
	points  *competition.PointsService
	session *discordgo.Session
}

// newEventBoard returns an eventBoard.
func newEventBoard(store eventBoardStore, points *competition.PointsService, session *discordgo.Session) *eventBoard {
	return &eventBoard{
		store:   store,
		points:  points,
		session: session,
	}
}

// UpdateWeeklyLeaderboard redraws the leaderboard for the running event of
// the given type.
func (b *eventBoard) UpdateWeeklyLeaderboard(ctx context.Context, guildID string, eventType database.EventType) error {
	guild, err := b.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("get guild: %w", err)
	}

	event, err := b.store.ActiveEvent(ctx, guildID, eventType)
	if err != nil {
		return fmt.Errorf("no active event found: %w", err)
	}

	var channelID, messageID string
	if eventType == database.EventTypeBOTW {
		channelID = guild.BOTWChannelID
		messageID = guild.BOTWMsgID
	} else {
		channelID = guild.SOTWChannelID
		messageID = guild.SOTWMsgID
	}

	if channelID == "" || messageID == "" {
		return fmt.Errorf("channel or message ID not set for %s", eventType)
	}

	embed, err := b.buildWeeklyLeaderboardEmbed(ctx, event)
	if err != nil {
		return fmt.Errorf("build leaderboard embed: %w", err)
	}

	_, err = b.session.ChannelMessageEditEmbed(channelID, messageID, embed)
	if err != nil {
		return fmt.Errorf("update leaderboard message: %w", err)
	}

	return nil
}

// RefreshLeaderboards redraws all four leaderboards, logging any failures.
func (b *eventBoard) RefreshLeaderboards(ctx context.Context, guildID string) {
	if err := b.UpdateWeeklyLeaderboard(ctx, guildID, database.EventTypeBOTW); err != nil {
		log.Printf("Failed to update BOTW weekly leaderboard: %v", err)
	}
	if err := b.UpdateWeeklyLeaderboard(ctx, guildID, database.EventTypeSOTW); err != nil {
		log.Printf("Failed to update SOTW weekly leaderboard: %v", err)
	}
	if err := b.UpdateQuarterLeaderboard(ctx, guildID); err != nil {
		log.Printf("Failed to update the quarter leaderboard: %v", err)
	}
	if err := b.updateSOTWOverall(ctx, guildID); err != nil {
		log.Printf("Failed to update the SOTW overall message: %v", err)
	}
}

// UpdateQuarterLeaderboard redraws the leaderboard of the quarter, in the BOTW
// overall message.
func (b *eventBoard) UpdateQuarterLeaderboard(ctx context.Context, guildID string) error {
	guild, err := b.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("get guild: %w", err)
	}
	if guild.BOTWOverallChannelID == "" || guild.BOTWOverallMsgID == "" {
		return errors.New("channel or message ID not set for botw overall")
	}
	embed, err := b.buildQuarterEmbed(ctx, guildID)
	if err != nil {
		return fmt.Errorf("build quarter leaderboard embed: %w", err)
	}
	if _, err := b.session.ChannelMessageEditEmbed(guild.BOTWOverallChannelID, guild.BOTWOverallMsgID, embed); err != nil {
		return fmt.Errorf("update quarter leaderboard message: %w", err)
	}
	return nil
}

// updateSOTWOverall makes the SOTW overall message point to the leaderboard of
// the quarter.
func (b *eventBoard) updateSOTWOverall(ctx context.Context, guildID string) error {
	guild, err := b.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("get guild: %w", err)
	}
	if guild.SOTWOverallChannelID == "" || guild.SOTWOverallMsgID == "" {
		return errors.New("channel or message ID not set for sotw overall")
	}
	if _, err := b.session.ChannelMessageEditEmbed(guild.SOTWOverallChannelID, guild.SOTWOverallMsgID, buildSOTWOverallEmbed(guild)); err != nil {
		return fmt.Errorf("update SOTW overall message: %w", err)
	}
	return nil
}

func (b *eventBoard) buildWeeklyLeaderboardEmbed(ctx context.Context, event *database.Event) (*discordgo.MessageEmbed, error) {
	standings, status, err := b.points.WeekStandings(ctx, event)
	if err != nil {
		return nil, fmt.Errorf("get standings: %w", err)
	}

	var title, metricLabel, gainLabel, thresholdLabel string
	var color int
	var thresholdValue int

	var bossDisplayName string
	if event.Type == database.EventTypeBOTW {
		title = "🎯 Boss of the Week - Weekly Leaderboard"
		metricLabel = "Boss"
		gainLabel = "KC"
		thresholdLabel = "Threshold KC"
		color = 0x00FF00
		thresholdValue = event.ThresholdKC

		bossDisplayName = buildBossDisplayName(event)
	} else {
		title = "📚 Skill of the Week - Weekly Leaderboard"
		metricLabel = "Skill"
		gainLabel = "XP"
		thresholdLabel = "XP Threshold"
		color = 0x0099FF
		thresholdValue = event.XPThreshold
	}

	var description strings.Builder
	if event.Type == database.EventTypeBOTW {
		description.WriteString(fmt.Sprintf("**%s:** %s\n", metricLabel, bossDisplayName))
	} else {
		description.WriteString(fmt.Sprintf("**%s:** %s\n", metricLabel, event.MetricJSONID))
	}
	if picked := formatPickedBy(event.PickedBy, event.MetricJSONID); picked != "" {
		description.WriteString(fmt.Sprintf("**Picked by:** %s\n", picked))
	}
	description.WriteString(fmt.Sprintf("**%s:** %s\n", thresholdLabel, formatNumber(int64(thresholdValue))))
	switch status {
	case competition.WeekBeforeStart:
		description.WriteString(b.pointsStartLine() + "\n")
	case competition.WeekAlreadyPaid:
		description.WriteString("The points of this week are already paid.\n")
	}
	description.WriteString(fmt.Sprintf("**Time left:** %s\n\n", formatTimeUntil(event.EndTime)))

	if len(standings) == 0 {
		description.WriteString("No participants above threshold yet.")
	} else {
		description.WriteString("**Current Rankings:**\n\n")
		for i, member := range standings {
			accountsWithGain := 0
			for _, acc := range member.Accounts {
				if acc.Gain > 0 {
					accountsWithGain++
				}
			}

			description.WriteString(fmt.Sprintf("%s %s", rankPrefix(member.Place), memberLabel(member.DiscordUserID)))
			if status == competition.WeekPays {
				description.WriteString(fmt.Sprintf(" - points: `%s`", formatNumber(int64(member.Points()))))
			}
			if accountsWithGain > 1 {
				description.WriteString(fmt.Sprintf(" (*%s %s*)", formatNumber(member.Gain), gainLabel))
			}
			description.WriteString("\n")

			for _, acc := range member.Accounts {
				if acc.Gain > 0 {
					description.WriteString(fmt.Sprintf("\u2003• *%s: %s %s*\n", acc.RSN, formatNumber(acc.Gain), gainLabel))
				}
			}

			if i < len(standings)-1 {
				description.WriteString("\n")
			}
		}
	}

	now := clock.Now()
	return &discordgo.MessageEmbed{
		Title:       title,
		Description: description.String(),
		Color:       color,
		Timestamp:   now.Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Last updated",
		},
	}, nil
}

// memberLabel mentions a member. Test players do not exist on Discord, so they
// get their plain name.
func memberLabel(discordUserID string) string {
	if name, ok := devplayers.Name(discordUserID); ok {
		return name
	}
	return "<@" + discordUserID + ">"
}

func rankPrefix(place int) string {
	switch place {
	case 1:
		return "🥇"
	case 2:
		return "🥈"
	case 3:
		return "🥉"
	}
	return fmt.Sprintf("**%d.**", place)
}

// pointsStartLine tells that no points are paid yet.
func (b *eventBoard) pointsStartLine() string {
	if start := b.points.Start(); !start.IsZero() {
		return "Points start on " + start.Format("Monday 2 January 2006") + "."
	}
	return "Points start later."
}

func formatTimeUntil(endTime time.Time) string {
	end := endTime.UTC()
	now := clock.Now()
	if end.Before(now) || end.Equal(now) {
		return "Ended"
	}
	d := end.Sub(now)
	days := int(d.Hours() / 24)
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60

	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%dd", days))
	}
	if hours > 0 || days > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}
	parts = append(parts, fmt.Sprintf("%dm", mins))
	return strings.Join(parts, " ") + " left"
}

func buildBossDisplayName(event *database.Event) string {
	var bossesToTrack []string
	if err := json.Unmarshal([]byte(event.BossesToTrack), &bossesToTrack); err != nil || len(bossesToTrack) == 0 {
		return event.MetricJSONID
	}
	if len(bossesToTrack) == 1 {
		return bossesToTrack[0]
	}
	return strings.Join(bossesToTrack, " + ")
}

// formatPickedBy tells how a week's boss or skill was chosen, or returns ""
// for PickedByUnknown.
func formatPickedBy(pickedBy database.PickedBy, metricName string) string {
	switch pickedBy {
	case database.PickedByAdmin:
		return "👑 An admin"
	case database.PickedByFavourite:
		return "🗳️ Vote - Crowd favourite"
	case database.PickedByRepeat:
		return "🗳️ Vote - Run it back"
	case database.PickedByMystery:
		return fmt.Sprintf("🗳️ Vote - Mystery pick, which was **%s**!", metricName)
	case database.PickedByRandom:
		return "🎲 Random draw"
	}
	return ""
}

const quarterBoardSize = 10

func (b *eventBoard) buildQuarterEmbed(ctx context.Context, guildID string) (*discordgo.MessageEmbed, error) {
	quarter, standings, err := b.points.CurrentQuarter(ctx, guildID)
	if err != nil {
		return nil, err
	}

	var description strings.Builder
	switch {
	case !b.points.Started():
		description.WriteString(b.pointsStartLine())
	case len(standings) == 0:
		description.WriteString("Nobody has points in this quarter yet.")
	default:
		description.WriteString("**Current Rankings**\n\n")
		shown := standings[:min(len(standings), quarterBoardSize)]
		for i, member := range shown {
			description.WriteString(fmt.Sprintf("%s %s - points: `%s`\n", rankPrefix(member.Place), memberLabel(member.DiscordUserID), formatNumber(int64(member.Points))))
			if i < len(shown)-1 {
				description.WriteString("\n")
			}
		}
		if more := len(standings) - len(shown); more > 0 {
			description.WriteString(fmt.Sprintf("\n... and %s more", formatNumber(int64(more))))
		}
	}

	return &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("🎯 Quarter %d", quarter.Number),
		Description: description.String(),
		Color:       0x00FF00,
	}, nil
}

func buildSOTWOverallEmbed(guild *database.Guild) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title:       "📚 Skill of the Week - Overall Leaderboard",
		Description: fmt.Sprintf("Boss and Skill points count together now. See the leaderboard in <#%s>.", guild.BOTWOverallChannelID),
		Color:       0x0099FF,
	}
}

// eventBoardStore is the minimal persistence interface for leaderboard workflows.
type eventBoardStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
}
