package discord

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"slices"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/splits"

	"github.com/bwmarrin/discordgo"
)

const (
	// privateOpenTimeout limits how long the bot tries to open a private chat.
	privateOpenTimeout = 5 * time.Minute
	// privateSendTimeout is shorter than the time in which Discord knows a nonce.
	privateSendTimeout = time.Minute
)

// privateResult is the private message to one member about a decision.
type privateResult struct {
	userID string
	card   *discordgo.MessageEmbed
}

// tellApproved sends the messages about an approval in the background.
func (b *Bot) tellApproved(guildID string, results []privateResult) {
	for _, result := range results {
		b.wg.Go(func() { b.tellPrivately(guildID, result) })
	}
}

// tellRejected sends a card in the background to the members who are in the server.
func (b *Bot) tellRejected(guildID string, members []database.ProofMember, card *discordgo.MessageEmbed) {
	for _, member := range members {
		b.wg.Go(func() {
			if _, err := b.members.find(b.running, guildID, member.DiscordUserID); err != nil {
				log.Printf("[Guild %s] No private message about a proof to %s: %v", guildID, member.DiscordUserID, err)
				return
			}
			b.tellPrivately(guildID, privateResult{member.DiscordUserID, card})
		})
	}
}

// tellPrivately sends one message. A stop of the bot ends it at once.
func (b *Bot) tellPrivately(guildID string, result privateResult) {
	if err := b.sendPrivately(result); err != nil {
		log.Printf("[Guild %s] Could not send %s a private message about a proof: %v", guildID, result.userID, err)
	}
}

func (b *Bot) sendPrivately(result privateResult) error {
	opening, cancel := context.WithTimeout(b.running, privateOpenTimeout)
	defer cancel()
	var channelID string
	err := b.insist(opening, discordgo.EndpointUserChannels("@me"), func() (err error) {
		channelID, err = b.api.openPrivateChat(opening, result.userID)
		return err
	})
	if err != nil {
		return err
	}
	sending, cancel := context.WithTimeout(b.running, privateSendTimeout)
	defer cancel()
	endpoint := discordgo.EndpointChannelMessages(channelID)
	nonce := rand.Text()[:maxNonceLength] // an earlier try without an answer may have arrived
	return b.insist(sending, endpoint, func() error {
		return b.api.sendWithNonce(sending, channelID, endpoint, nonce, &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{result.card}})
	})
}

func approvedPrivately(kind, line, result string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{Title: pb.ApproveEmoji + " Your " + kind + " is approved", Description: line + "\n" + result, Color: colorSolved}
}

func rejectedPrivately(kind, line string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{Title: pb.RejectEmoji + " Your " + kind + " is not approved", Description: line + "\nAsk an admin why", Color: colorProblem}
}

// privateResults returns a message for every team member who is in the server.
func (p *pbProof) privateResults(result *pb.ModerationResult, absent []string) []privateResult {
	paid := result.Award.Members
	if len(paid) == 0 { // the place pays nothing
		for _, member := range pb.Members(p.submission) {
			paid = append(paid, database.MemberAward{ProofMember: member, InServer: !slices.Contains(absent, member.DiscordUserID)})
		}
	}
	here := inServer(p.submission.GuildID, paid)
	share := shareText(here, pb.HasUnknownTeammates(p.submission))
	var results []privateResult
	for _, member := range here {
		results = append(results, privateResult{member.DiscordUserID, approvedPrivately("PB", pbLine(p.submission, p.category), pbResultLine(result.Place, member, share))})
	}
	return results
}

// inServer leaves out who left the server, with a line in the program log.
func inServer(guildID string, members []database.MemberAward) []database.MemberAward {
	var here []database.MemberAward
	for _, member := range members {
		if !member.InServer {
			log.Printf("[Guild %s] No private message about a proof to %s, who is not in the server", guildID, member.DiscordUserID)
			continue
		}
		here = append(here, member)
	}
	return here
}

// shareText tells whose the points in a message are, if that is not clear: more
// than one member gets it, or the bot does not know the teammates.
func shareText(members []database.MemberAward, unknownTeammates bool) string {
	differs := slices.ContainsFunc(members, func(m database.MemberAward) bool {
		return m.Points != members[0].Points || m.PaidBefore != members[0].PaidBefore
	})
	switch {
	case differs || unknownTeammates:
		return " for you"
	case len(members) > 1:
		return " each"
	}
	return ""
}

// pbResultLine writes "🥇 1st place · +3,000 points each".
func pbResultLine(place int, member database.MemberAward, share string) string {
	if competition.PBPoints(place) == 0 {
		return joinParts(ordinal(place)+" place", "only the top 3 gets points")
	}
	points := "no points"
	if member.Points > 0 {
		points = pointsWon(member.Points) + share
	}
	if member.PaidBefore > 0 {
		points += fmt.Sprintf(", because you got %s for this PB already this quarter", formatNumber(int64(member.PaidBefore)))
	}
	return joinParts(pbPlaceMedal(place)+" "+ordinal(place)+" place", points)
}

func (p *splitProof) privateResults(paid []database.MemberAward) []privateResult {
	var results []privateResult
	for _, member := range inServer(p.split.GuildID, paid) {
		points := "no points, because " + belowSplitMinimum()
		if member.Points > 0 {
			points = pointsWon(member.Points)
		}
		results = append(results, privateResult{member.DiscordUserID, approvedPrivately("split", p.line(), points)})
	}
	return results
}

func (p *splitProof) line() string {
	return joinParts(boldDropName(p.split), splits.FormatValue(p.split.Value))
}
