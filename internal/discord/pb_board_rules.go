package discord

import (
	"osrs-events/internal/pb"

	"github.com/bwmarrin/discordgo"
)

func submissionRulesGroup() *pbCategoryGroup {
	return &pbCategoryGroup{
		Name:      pb.SubmissionRulesGroupName,
		Order:     pb.SubmissionRulesGroupOrder,
		RulesOnly: true,
	}
}

const submissionRulesText = "Send in a PB with `/submit-pb`: the category, a screenshot, your time and, for a team, your teammates.\n\n" +
	"**1.** You were in the clan when you got it.\n" +
	"**2.** A team has clan members only. If someone leaves later, the PB stays as long as most of the team is still in the clan.\n" +
	"**3.** The screenshot is full-screen. It shows your account name and the time, and for a team also who took part.\n" +
	"**4.** Turn on Precise Timing in the game. Without it, fill in the slowest time it can be: 58.8 and not 58.2.\n" +
	"**5.** For a raid the total time counts, as the game announces it.\n\n" +
	"**Points:** 1st, 2nd or 3rd place gives 3,000 / 2,000 / 1,000 to everyone on the team who joined with `/add`. Once per category per quarter."

func (b *pbBoard) buildSubmissionRulesEmbed() *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Description: submissionRulesText,
		Color:       0x3B82F6,
	}
}
