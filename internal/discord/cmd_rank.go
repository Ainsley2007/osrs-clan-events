package discord

import (
	"context"
	"fmt"
	"log"
	"strings"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/ranks"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) rankCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "rank",
			Description: "Show your rank and points (only you see it)",
		},
		Handler: b.showRank,
	}
}

// showRank answers a command or a button with the rank of who used it.
func (b *Bot) showRank(s *discordgo.Session, i *discordgo.InteractionCreate) {
	actor, ok := requireGuildActor(s, i)
	if !ok {
		return
	}
	userID := actor.ID
	defer b.ranks.checkMember(i.GuildID, userID)

	ctx, cancel := cmdContext()
	defer cancel()
	week := competition.WeekOf(clock.Now())
	standing, err := b.pointsService.MemberStanding(ctx, i.GuildID, userID, week.Quarter())
	if err != nil {
		respondError(s, i.Interaction, err)
		return
	}
	quarter := pointsStartLine(b.pointsService.Start())
	if b.pointsService.Pays(week) {
		quarter = quarterLine(week.Quarter(), standing.Quarter)
	}
	lines, err := b.weekLines(ctx, i.GuildID, userID)
	if err != nil {
		respondError(s, i.Interaction, err)
		return
	}
	err = withoutRefusedPicture(rankCard(standing, b.ranks.icons, append(lines, quarter)), ranks.Get(standing.Rank), func(card *discordgo.MessageEmbed, files func() []*discordgo.File) error {
		return s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{
				Embeds: []*discordgo.MessageEmbed{card},
				Files:  files(),
				Flags:  discordgo.MessageFlagsEphemeral,
			},
		})
	})
	if err != nil {
		log.Printf("Failed to answer (%s): %v", interactionLabel(i.Interaction), withoutLink(err))
	}
}

// weekLines tells a member how they do in the boss and the skill that run.
func (b *Bot) weekLines(ctx context.Context, guildID, userID string) ([]string, error) {
	weeks, err := b.pointsService.MemberWeeks(ctx, guildID, userID)
	if err != nil || len(weeks) == 0 {
		return nil, err
	}
	accounts, err := b.accountService.Accounts(ctx, guildID, userID)
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return []string{"🎯 Boss and skill: no account yet, add one with `/accounts`"}, nil
	}
	var lines []string
	for _, week := range weeks {
		lines = append(lines, weekLine(week))
	}
	return lines, nil
}

func weekLine(week competition.MemberWeek) string {
	eventType := week.Event.Type
	title := eventEmoji(eventType) + " " + week.Event.MetricJSONID + ": "
	gain := formatGain(eventType, week.Gain)
	if week.Place > 0 {
		return title + "goal reached, " + gain + ", " + ordinal(week.Place) + " place"
	}
	number, _, _ := strings.Cut(gain, " ")
	return title + number + " of " + formatGoal(eventType, week.Goal)
}

// rankCard shows a member where they stand, with lines about the week and the
// quarter.
func rankCard(standing competition.MemberStanding, icons *rankIcons, lines []string) *discordgo.MessageEmbed {
	rank := ranks.Get(standing.Rank)
	progress := "You have the highest rank"
	if standing.Rank < len(ranks.All) {
		next := ranks.Get(standing.Rank + 1)
		progress = fmt.Sprintf("%s\n%s to go to %s**%s**",
			progressBar(standing.Points-rank.Points, next.Points-rank.Points), formatNumber(int64(next.Points-standing.Points)), icons.before(standing.Rank+1), next.Name)
	}
	return &discordgo.MessageEmbed{
		Title:       "Your rank: " + rank.Name,
		Description: fmt.Sprintf("**%s**\n%s\n\n%s", pointsText(standing.Points), progress, strings.Join(lines, "\n")),
		Color:       rank.Color,
		Footer:      &discordgo.MessageEmbedFooter{Text: "More points: /submit-pb and /submit-split"},
	}
}

// progressBar fills its ten blocks from left to right. It stays empty for a
// member who has fewer points than their rank asks.
func progressBar(done, all int) string {
	const blocks = 10
	full := max(done, 0) * blocks / all
	return strings.Repeat("▰", full) + strings.Repeat("▱", blocks-full)
}

func quarterLine(quarter competition.Quarter, standing competition.QuarterStanding) string {
	title := fmt.Sprintf("🏆 Quarter %d: ", quarter.Number)
	if standing.Place == 0 {
		return title + "no points yet"
	}
	return title + ordinal(standing.Place) + " place, " + pointsText(standing.Points)
}

func pointsText(points int) string {
	if points == 1 {
		return "1 point"
	}
	return formatNumber(int64(points)) + " points"
}

// ordinal writes 1 as "1st", 12 as "12th" and 22 as "22nd".
func ordinal(n int) string {
	suffix := "th"
	if tens := n % 100; tens < 11 || tens > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return fmt.Sprintf("%d%s", n, suffix)
}
