package discord

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"osrs-events/internal/competition"

	"github.com/bwmarrin/discordgo"
)

// accountsIDPrefix starts the custom IDs of everything about accounts. They hold all
// that a click needs, because the bot can have started again since:
// "accounts:<action>:<owner>", and after that the account or the name of the member.
const accountsIDPrefix = "accounts:"

const (
	accountsAdd        = "add"         // button, and the window that changes its card
	accountsAddNew     = "add-new"     // the window that gets a new private answer
	accountsRename     = "rename"      // button
	accountsRenamePick = "rename-pick" // choice list
	accountsRenameTo   = "rename-to"   // window
	accountsRemove     = "remove"      // button
	accountsRemovePick = "remove-pick" // choice list
	accountsRemoveYes  = "remove-yes"  // button
	accountsBack       = "back"        // button

	accountNamesField = "names"
	accountNameField  = "name"

	// maxWindowText is the most that Discord allows for a title or a label.
	maxWindowText = 45
	// maxCardText is the most that Discord allows for the text of a card.
	maxCardText = 4096

	lookingAtHiscores = "⏳ Looking at the hiscores"
)

// accountRef is an account as a custom ID has it.
type accountRef struct {
	id   int64
	name string // the first part of it, so that it fits
}

func refTo(id int64, rsn string) accountRef {
	runes := []rune(rsn)
	return accountRef{id, string(runes[:min(len(runes), 24)])}
}

func (r accountRef) String() string { return fmt.Sprintf("%d:%s", r.id, r.name) }

func parseAccountRef(text string) (accountRef, bool) {
	id, name, _ := strings.Cut(text, ":")
	n, err := strconv.ParseInt(id, 10, 64)
	return accountRef{n, name}, err == nil
}

// in returns the account if it is still there with the same name.
func (r accountRef) in(accounts []competition.AccountStatus) (competition.AccountStatus, bool) {
	for _, account := range accounts {
		if refTo(account.ID, account.RSN) == r {
			return account, true
		}
	}
	return competition.AccountStatus{}, false
}

func accountsID(action, ownerID, rest string) string {
	id := accountsIDPrefix + action + ":" + ownerID
	if rest != "" {
		id += ":" + rest
	}
	return id
}

// accountsClick is what a custom ID says.
type accountsClick struct {
	action, ownerID, rest string
}

func parseAccountsID(customID string) (accountsClick, bool) {
	text, ok := strings.CutPrefix(customID, accountsIDPrefix)
	if !ok {
		return accountsClick{}, false
	}
	action, text, _ := strings.Cut(text, ":")
	ownerID, rest, _ := strings.Cut(text, ":")
	return accountsClick{action, ownerID, rest}, ownerID != ""
}

// colorRenamed is the grey of a change that is not good or bad.
const colorRenamed = 0x80848E

// accountOwner is whose accounts are on a card.
type accountOwner struct {
	guildID string
	id      string
	name    string
	picture string
	self    bool // they look at it themselves
}

// accountNews is what a card shows once, right after a change.
type accountNews struct {
	marks map[int64]string // by account ID, after the name
	wait  map[int64]bool   // the hiscores did not answer about these
	lines []string         // what was removed or refused
}

const checkedLater = "The hiscores do not answer now, so the bot checks it later"

func newsAboutAdded(results []competition.NameResult, tooMany int) accountNews {
	news := accountNews{marks: map[int64]string{}, wait: map[int64]bool{}}
	for _, result := range results {
		if result.Problem != 0 {
			news.lines = append(news.lines, refusedName(result, true))
			continue
		}
		news.marks[result.Account.ID] = "new"
		news.wait[result.Account.ID] = result.Unchecked
	}
	if tooMany > 0 {
		were := "were"
		if tooMany == 1 {
			were = "was"
		}
		news.lines = append(news.lines, fmt.Sprintf("❌ %d accounts is the most, %d %s not added", competition.MaxAccounts, tooMany, were))
	}
	return news
}

func newsAboutRenamed(from string, result competition.NameResult, self bool) accountNews {
	if result.Problem != 0 {
		return accountNews{lines: []string{refusedName(result, self)}}
	}
	return accountNews{
		marks: map[int64]string{result.Account.ID: "was " + codeName(from)},
		wait:  map[int64]bool{result.Account.ID: result.Unchecked},
	}
}

func refusedName(result competition.NameResult, self bool) string {
	name := "❌ " + codeName(result.Name)
	switch {
	case result.Problem == competition.NameTaken:
		return name + " belongs to <@" + result.OwnerID + ">"
	case result.Problem == competition.NameOwn && self:
		return name + " is one of your accounts already"
	case result.Problem == competition.NameOwn:
		return name + " is one of these accounts already"
	case result.Problem == competition.NameNotChecked:
		return "❌ The hiscores do not answer now, so " + codeName(result.Name) + " is not saved. Try again later"
	}
	return name + " is not on the hiscores. Is the name right?"
}

func notThereAnyMore(name string) accountNews {
	return accountNews{lines: []string{"❌ " + codeName(name) + " is not there any more"}}
}

// codeName writes the name of an account as code, whatever somebody typed.
func codeName(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r == '`':
			return '\''
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, name)
	if strings.TrimSpace(name) == "" {
		name = "?"
	}
	return "`" + truncateRunes(name, 40) + "`"
}

// accountLines tells about every account, and then the news.
func accountLines(accounts []competition.AccountStatus, news accountNews) string {
	var lines []string
	for _, account := range accounts {
		emoji, end := "✅", ""
		mark := news.marks[account.ID]
		if mark != "" {
			end = " · " + mark
		}
		switch {
		case news.wait[account.ID]:
			emoji, end = "⏳", end+". "+checkedLater
		case account.Missing:
			emoji, end = "⚠️", end+" · not on the hiscores"
		}
		lines = append(lines, emoji+" "+codeName(account.RSN)+end)
	}
	if len(accounts) == 0 {
		lines = append(lines, "None yet")
	}
	return joinFitting(append(lines, news.lines...), maxCardText)
}

// joinFitting leaves out the last lines if there are too many for a card.
func joinFitting(lines []string, most int) string {
	text := lines[0]
	for _, line := range lines[1:] {
		if len(text)+len(line)+len("\n\n…") > most {
			return text + "\n…"
		}
		text += "\n" + line
	}
	return text
}

type accountsMessage struct {
	card    *discordgo.MessageEmbed
	buttons []discordgo.MessageComponent
}

func (o accountOwner) title() string {
	if o.self {
		return "Your accounts"
	}
	return "Accounts of " + escapeMarkdown(o.name)
}

// addID has the name of somebody else, because a window cannot wait for Discord.
func (o accountOwner) addID(action string) string {
	if o.self {
		return accountsID(action, o.id, "")
	}
	return accountsID(action, o.id, truncateRunes(o.name, 32))
}

func accountsCard(owner accountOwner, accounts []competition.AccountStatus, news accountNews) accountsMessage {
	var buttons []discordgo.MessageComponent
	if len(accounts) < competition.MaxAccounts {
		buttons = append(buttons, discordgo.Button{Label: "Add", Style: discordgo.SuccessButton, CustomID: owner.addID(accountsAdd)})
	}
	if len(accounts) > 0 {
		buttons = append(buttons,
			discordgo.Button{Label: "Rename", Style: discordgo.SecondaryButton, CustomID: accountsID(accountsRename, owner.id, "")},
			discordgo.Button{Label: "Remove", Style: discordgo.SecondaryButton, CustomID: accountsID(accountsRemove, owner.id, "")})
	}
	return accountsMessage{
		&discordgo.MessageEmbed{Title: owner.title(), Description: accountLines(accounts, news), Color: colorInfo},
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}},
	}
}

// accountsChoice is the card with a choice list instead of its buttons.
func accountsChoice(owner accountOwner, accounts []competition.AccountStatus, action, question string) accountsMessage {
	message := accountsCard(owner, accounts, accountNews{})
	var options []discordgo.SelectMenuOption
	for _, account := range accounts[:min(len(accounts), competition.MaxAccounts)] {
		options = append(options, discordgo.SelectMenuOption{Label: truncateRunes(account.RSN, 100), Value: refTo(account.ID, account.RSN).String()})
	}
	message.buttons = []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu, CustomID: accountsID(action, owner.id, ""), Placeholder: question, Options: options},
		}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Back", Style: discordgo.SecondaryButton, CustomID: accountsID(accountsBack, owner.id, "")},
		}},
	}
	return message
}

func removeQuestion(owner accountOwner, account competition.AccountStatus) accountsMessage {
	stays := "Your points and your rank stay."
	if !owner.self {
		stays = "The points and the rank of " + escapeMarkdown(owner.name) + " stay."
	}
	return accountsMessage{
		&discordgo.MessageEmbed{
			Description: fmt.Sprintf("**Remove %s?**\nWhat it did this week no longer counts. %s", codeName(account.RSN), stays),
			Color:       colorProblem,
		},
		[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Remove", Style: discordgo.DangerButton, CustomID: accountsID(accountsRemoveYes, owner.id, refTo(account.ID, account.RSN).String())},
			discordgo.Button{Label: "Keep it", Style: discordgo.SecondaryButton, CustomID: accountsID(accountsBack, owner.id, "")},
		}}},
	}
}

func textWindow(customID, title string, field discordgo.TextInput) *discordgo.InteractionResponse {
	field.Required = true
	return &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{
			CustomID:   customID,
			Title:      truncateRunes(title, maxWindowText),
			Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{field}}},
		},
	}
}

// addWindow asks for names. Its answer changes the card, or is a new one.
func addWindow(owner accountOwner, action string) *discordgo.InteractionResponse {
	title, label := "Add accounts", "Your names in the game, one per line"
	if !owner.self {
		title, label = "Add accounts for "+owner.name, "The names in the game, one per line"
	}
	return textWindow(owner.addID(action), title, discordgo.TextInput{CustomID: accountNamesField, Label: label, Style: discordgo.TextInputParagraph, MaxLength: 1000})
}

func renameWindow(customID, rsn string) *discordgo.InteractionResponse {
	return textWindow(customID, "Rename "+rsn, discordgo.TextInput{CustomID: accountNameField, Label: "The new name in the game", Style: discordgo.TextInputShort, MaxLength: 100})
}

// windowField returns what someone typed in a field of a window.
func windowField(data discordgo.ModalSubmitInteractionData, customID string) string {
	for _, component := range data.Components {
		row, ok := component.(*discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, field := range row.Components {
			if input, ok := field.(*discordgo.TextInput); ok && input.CustomID == customID {
				return input.Value
			}
		}
	}
	return ""
}
