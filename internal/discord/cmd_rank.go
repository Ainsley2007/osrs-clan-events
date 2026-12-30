package discord

import (
	"errors"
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
			Description: "Show your own rank and points; only you see the answer",
		},
		Handler: func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			b.showRank(s, i, "You are not signed up yet. Join with `/add`.")
		},
	}
}

// showRank answers a command or a button with the rank of who used it. Someone
// who does not take part gets the text notSignedUp.
func (b *Bot) showRank(s *discordgo.Session, i *discordgo.InteractionCreate, notSignedUp string) {
	userID, ok := interactionActorID(i)
	if i.GuildID == "" || !ok {
		respondError(s, i.Interaction, errors.New("this command can only be used in a server"))
		return
	}
	defer b.ranks.checkMember(i.GuildID, userID)

	ctx, cancel := cmdContext()
	defer cancel()
	week := competition.WeekOf(clock.Now())
	standing, err := b.pointsService.MemberStanding(ctx, i.GuildID, userID, week.Quarter())
	if errors.Is(err, competition.ErrParticipantNotFound) {
		respondSuccess(s, i.Interaction, notSignedUp)
		return
	}
	if err != nil {
		respondError(s, i.Interaction, err)
		return
	}
	quarter := pointsStartLine(b.pointsService.Start())
	if b.pointsService.Pays(week) {
		quarter = quarterLine(week.Quarter(), standing.Quarter)
	}
	err = withoutRefusedPicture(rankCard(standing, quarter), ranks.Get(standing.Rank), func(card *discordgo.MessageEmbed, files func() []*discordgo.File) error {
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
		log.Printf("Failed to answer (%s): %v", interactionLabel(i.Interaction), err)
	}
}

// rankCard shows a member where they stand. The last line is about the quarter.
func rankCard(standing competition.MemberStanding, quarter string) *discordgo.MessageEmbed {
	rank := ranks.Get(standing.Rank)
	progress := "You have the highest rank"
	if standing.Rank < len(ranks.All) {
		next := ranks.Get(standing.Rank + 1)
		need := next.Points - standing.Points
		points := "points"
		if need == 1 {
			points = "point"
		}
		progress = fmt.Sprintf("%s\n**Next rank: %s** at %s points\nYou need %s more %s",
			progressBar(standing.Points-rank.Points, next.Points-rank.Points), next.Name, formatNumber(int64(next.Points)), formatNumber(int64(need)), points)
	}
	return &discordgo.MessageEmbed{
		Title:       "Your rank: " + rank.Name,
		Description: fmt.Sprintf("**%s** in total\n\n%s\n\n%s", pointsText(standing.Points), progress, quarter),
		Color:       rank.Color,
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
	title := fmt.Sprintf("🏆 **Quarter %d:** ", quarter.Number)
	if standing.Place == 0 {
		return title + "no points yet"
	}
	return title + ordinal(standing.Place) + " place with " + pointsText(standing.Points)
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
