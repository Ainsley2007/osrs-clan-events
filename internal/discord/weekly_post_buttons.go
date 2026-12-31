package discord

import (
	"github.com/bwmarrin/discordgo"
)

// The custom IDs of the buttons under the weekly post, and of the window that was
// behind the first one before there was a card with accounts. They can never
// change: a post or a window can be older than the version that answers.
const (
	myAccountsButton = "weekly-join"
	myRankButton     = "weekly-rank"
	oldJoinWindow    = "weekly-join-window"
	oldAccountField  = "account"
)

// weeklyPostButtons do what /accounts and /rank do. Members may not write in the
// channel of the weekly post, and there Discord only lets them use buttons.
func weeklyPostButtons() []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "My accounts", Style: discordgo.SuccessButton, CustomID: myAccountsButton},
		discordgo.Button{Label: "My rank", Style: discordgo.SecondaryButton, CustomID: myRankButton},
	}}}
}

func (b *Bot) handleOldJoinWindow(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if actor, ok := requireGuildActor(s, i); ok {
		b.addAccounts(s, i, newAnswer, accountsClick{ownerID: actor.ID}, windowField(i.ModalSubmitData(), oldAccountField))
	}
}
