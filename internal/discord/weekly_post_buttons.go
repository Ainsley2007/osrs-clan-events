package discord

import (
	"github.com/bwmarrin/discordgo"
)

// The custom IDs of the buttons under the weekly post. They can never change: a
// post can be older than the version that answers.
const (
	myAccountsButton = "weekly-join"
	myRankButton     = "weekly-rank"
)

// weeklyPostButtons do what /accounts and /rank do. Members may not write in the
// channel of the weekly post, and there Discord only lets them use buttons.
func weeklyPostButtons() []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "My accounts", Style: discordgo.SuccessButton, CustomID: myAccountsButton},
		discordgo.Button{Label: "My rank", Style: discordgo.SecondaryButton, CustomID: myRankButton},
	}}}
}
