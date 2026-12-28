package discord

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

// eventBoard renders the weekly and overall BOTW and SOTW leaderboards.
type eventBoard struct {
	store   eventBoardStore
	session *discordgo.Session
}

// newEventBoard returns an eventBoard.
func newEventBoard(store eventBoardStore, session *discordgo.Session) *eventBoard {
	return &eventBoard{
		store:   store,
		session: session,
	}
}

// leaderboardEntry is one participant's row on a leaderboard.
type leaderboardEntry struct {
	DiscordID    string
	Accounts     []accountContribution
	AccountCount int // used by overall leaderboard (lightweight, no account data)
	TotalGain    int64
	TotalPoints  int
	CurrentRank  int
}

// accountContribution is one account's share of a participant's gain.
type accountContribution struct {
	RSN  string
	Gain int64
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
	if err := b.UpdateOverallLeaderboard(ctx, guildID, database.EventTypeBOTW); err != nil {
		log.Printf("Failed to update BOTW overall leaderboard: %v", err)
	}
	if err := b.UpdateOverallLeaderboard(ctx, guildID, database.EventTypeSOTW); err != nil {
		log.Printf("Failed to update SOTW overall leaderboard: %v", err)
	}
}

// UpdateOverallLeaderboard redraws the all-time points leaderboard for the
// given event type.
func (b *eventBoard) UpdateOverallLeaderboard(ctx context.Context, guildID string, eventType database.EventType) error {
	guild, err := b.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("get guild: %w", err)
	}

	var channelID, messageID string
	if eventType == database.EventTypeBOTW {
		channelID = guild.BOTWOverallChannelID
		messageID = guild.BOTWOverallMsgID
	} else {
		channelID = guild.SOTWOverallChannelID
		messageID = guild.SOTWOverallMsgID
	}

	if channelID == "" || messageID == "" {
		return fmt.Errorf("channel or message ID not set for %s overall", eventType)
	}

	embed, err := b.buildOverallLeaderboardEmbed(ctx, guildID, eventType)
	if err != nil {
		return fmt.Errorf("build overall leaderboard embed: %w", err)
	}

	_, err = b.session.ChannelMessageEditEmbed(channelID, messageID, embed)
	if err != nil {
		return fmt.Errorf("update overall leaderboard message: %w", err)
	}

	return nil
}

func (b *eventBoard) buildWeeklyLeaderboardEmbed(ctx context.Context, event *database.Event) (*discordgo.MessageEmbed, error) {
	snapshotsWithAccounts, err := b.store.SnapshotsWithAccounts(ctx, event.ID)
	if err != nil {
		return nil, fmt.Errorf("get snapshots: %w", err)
	}

	userMap := make(map[string]*leaderboardEntry)
	for _, swa := range snapshotsWithAccounts {
		gain := swa.Snapshot.CurrentValue - swa.Snapshot.StartValue
		if gain < 0 {
			gain = 0
		}

		discordID := swa.Account.DiscordUserID
		if _, exists := userMap[discordID]; !exists {
			userMap[discordID] = &leaderboardEntry{
				DiscordID: discordID,
				Accounts:  []accountContribution{},
			}
		}

		entry := userMap[discordID]
		entry.Accounts = append(entry.Accounts, accountContribution{
			RSN:  swa.Account.RSN,
			Gain: gain,
		})
		entry.TotalGain += gain
	}

	entries := make([]leaderboardEntry, 0, len(userMap))
	for _, entry := range userMap {
		if event.Type == database.EventTypeBOTW {
			if entry.TotalGain < int64(event.ThresholdKC) {
				continue
			}
		} else {
			if entry.TotalGain < int64(event.XPThreshold) {
				continue
			}
		}

		if event.Type == database.EventTypeBOTW {
			entry.TotalPoints = int(float64(entry.TotalGain) * event.PointsPerKC)
		} else {
			entry.TotalPoints = int(float64(entry.TotalGain) * event.PointsPerXP)
		}

		entries = append(entries, *entry)
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].TotalPoints != entries[j].TotalPoints {
			return entries[i].TotalPoints > entries[j].TotalPoints
		}
		return entries[i].DiscordID < entries[j].DiscordID // stable order for ties
	})

	assignRanks(entries)

	var title, metricLabel, pointsLabel, thresholdLabel string
	var color int
	var thresholdValue int

	var bossDisplayName string
	if event.Type == database.EventTypeBOTW {
		title = "🎯 Boss of the Week - Weekly Leaderboard"
		metricLabel = "Boss"
		pointsLabel = "Points/KC"
		thresholdLabel = "Threshold KC"
		color = 0x00FF00
		thresholdValue = event.ThresholdKC

		bossDisplayName = buildBossDisplayName(event)
	} else {
		title = "📚 Skill of the Week - Weekly Leaderboard"
		metricLabel = "Skill"
		pointsLabel = "Points/XP"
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
	if event.Type == database.EventTypeBOTW {
		description.WriteString(fmt.Sprintf("**%s:** %g\n", pointsLabel, event.PointsPerKC))
	} else {
		description.WriteString(fmt.Sprintf("**%s:** %g\n", pointsLabel, event.PointsPerXP))
	}
	description.WriteString(fmt.Sprintf("**Time left:** %s\n\n", formatTimeUntil(event.EndTime)))

	if len(entries) == 0 {
		description.WriteString("No participants above threshold yet.")
	} else {
		description.WriteString("**Current Rankings:**\n\n")
		for i, entry := range entries {
			var rankPrefix string
			switch entry.CurrentRank {
			case 1:
				rankPrefix = "🥇"
			case 2:
				rankPrefix = "🥈"
			case 3:
				rankPrefix = "🥉"
			default:
				rankPrefix = fmt.Sprintf("**%d.**", entry.CurrentRank)
			}

			accountsWithGain := 0
			for _, acc := range entry.Accounts {
				if acc.Gain > 0 {
					accountsWithGain++
				}
			}

			// Main entry: icon/rank - name - points (optionally with total gain if multiple accounts)
			if accountsWithGain > 1 {
				var gainLabel string
				if event.Type == database.EventTypeBOTW {
					gainLabel = "KC"
				} else {
					gainLabel = "XP"
				}
				description.WriteString(fmt.Sprintf("%s <@%s> - points: `%s` (*%s %s*)\n", rankPrefix, entry.DiscordID, formatNumber(int64(entry.TotalPoints)), formatNumber(int64(entry.TotalGain)), gainLabel))
			} else {
				description.WriteString(fmt.Sprintf("%s <@%s> - points: `%s`\n", rankPrefix, entry.DiscordID, formatNumber(int64(entry.TotalPoints))))
			}

			if accountsWithGain >= 1 {
				for _, acc := range entry.Accounts {
					if acc.Gain > 0 {
						var accGainDisplay string
						if event.Type == database.EventTypeBOTW {
							accGainDisplay = fmt.Sprintf("%s KC", formatNumber(int64(acc.Gain)))
						} else {
							accGainDisplay = fmt.Sprintf("%s XP", formatNumber(int64(acc.Gain)))
						}
						description.WriteString(fmt.Sprintf("\u2003• *%s: %s*\n", acc.RSN, accGainDisplay))
					}
				}
			}

			if i < len(entries)-1 {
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

func assignRanks(entries []leaderboardEntry) {
	currentRank := 1
	for i := range entries {
		if i > 0 && entries[i].TotalPoints != entries[i-1].TotalPoints {
			currentRank = i + 1
		}
		entries[i].CurrentRank = currentRank
	}
}

// formatOverallEntryLine builds the main line for the overall leaderboard (points only).
func formatOverallEntryLine(rankPrefix string, entry leaderboardEntry) string {
	return fmt.Sprintf("%s <@%s> - points: `%s`", rankPrefix, entry.DiscordID, formatNumber(int64(entry.TotalPoints)))
}

// formatOverallEntryGainedLine returns a second line for SOTW showing total XP gained (finished events only), or empty string.
func formatOverallEntryGainedLine(entry leaderboardEntry, eventType database.EventType) string {
	if eventType != database.EventTypeSOTW || entry.TotalGain <= 0 {
		return ""
	}
	return fmt.Sprintf("   ▸ *%s total XP gained*", formatNumber(entry.TotalGain))
}

func (b *eventBoard) buildOverallLeaderboardEmbed(ctx context.Context, guildID string, eventType database.EventType) (*discordgo.MessageEmbed, error) {
	participants, err := b.store.ParticipantsByGuild(ctx, guildID)
	if err != nil {
		return nil, fmt.Errorf("get participants: %w", err)
	}

	totalGained, err := b.store.TotalGainedByParticipant(ctx, guildID, eventType)
	if err != nil {
		return nil, fmt.Errorf("get total gained by participant: %w", err)
	}

	entries := make([]leaderboardEntry, 0, len(participants))
	for _, p := range participants {
		var totalPoints int
		if eventType == database.EventTypeBOTW {
			totalPoints = p.TotalPointsBOTW
		} else {
			totalPoints = p.TotalPointsSOTW
		}
		if totalPoints == 0 {
			continue
		}

		accountCount, _ := b.store.CountActiveAccountsByDiscordID(ctx, p.DiscordUserID)
		gained := totalGained[p.DiscordUserID]

		entries = append(entries, leaderboardEntry{
			DiscordID:    p.DiscordUserID,
			TotalPoints:  totalPoints,
			TotalGain:    gained,
			AccountCount: accountCount,
			Accounts:     nil, // not used for overall leaderboard
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].TotalPoints != entries[j].TotalPoints {
			return entries[i].TotalPoints > entries[j].TotalPoints
		}
		return entries[i].DiscordID < entries[j].DiscordID // stable order for ties
	})

	assignRanks(entries)

	var title string
	var color int
	if eventType == database.EventTypeBOTW {
		title = "🎯 Boss of the Week - Overall Leaderboard"
		color = 0x00FF00
	} else {
		title = "📚 Skill of the Week - Overall Leaderboard"
		color = 0x0099FF
	}

	var description strings.Builder
	description.WriteString("**All-Time Rankings**\n\n")

	if len(entries) == 0 {
		description.WriteString("No participants yet.")
	} else {
		for i, entry := range entries {
			if i >= 20 {
				break
			}

			var rankPrefix string
			switch entry.CurrentRank {
			case 1:
				rankPrefix = "🥇"
			case 2:
				rankPrefix = "🥈"
			case 3:
				rankPrefix = "🥉"
			default:
				rankPrefix = fmt.Sprintf("**%d.**", entry.CurrentRank)
			}

			description.WriteString(formatOverallEntryLine(rankPrefix, entry) + "\n")
			if gainedLine := formatOverallEntryGainedLine(entry, eventType); gainedLine != "" {
				description.WriteString(gainedLine + "\n")
			}

			if i < len(entries)-1 && i < 19 {
				description.WriteString("\n")
			}
		}

		if len(entries) > 20 {
			description.WriteString(fmt.Sprintf("\n... and %s more", formatNumber(int64(len(entries)-20))))
		}
	}

	return &discordgo.MessageEmbed{
		Title:       title,
		Description: description.String(),
		Color:       color,
	}, nil
}

// eventBoardStore is the minimal persistence interface for leaderboard workflows.
type eventBoardStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ActiveEvent(ctx context.Context, guildID string, eventType database.EventType) (*database.Event, error)
	SnapshotsWithAccounts(ctx context.Context, eventID int64) ([]*database.SnapshotWithAccount, error)
	AccountsByGuild(ctx context.Context, guildID string) ([]*database.Account, error)
	CountActiveAccountsByDiscordID(ctx context.Context, discordUserID string) (int, error)
	Participant(ctx context.Context, discordUserID, guildID string) (*database.Participant, error)
	ParticipantsByGuild(ctx context.Context, guildID string) ([]*database.Participant, error)
	TotalGainedByParticipant(ctx context.Context, guildID string, eventType database.EventType) (map[string]int64, error)
}
