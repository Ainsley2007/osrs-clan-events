package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"osrs-events/internal/competition"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) accountsCommand() Command {
	return Command{
		Definition: &discordgo.ApplicationCommand{
			Name:        "accounts",
			Description: "Add, rename or remove your accounts (only you see it)",
			Options: []*discordgo.ApplicationCommandOption{{
				Type:        discordgo.ApplicationCommandOptionUser,
				Name:        "user",
				Description: "Whose accounts (admins)",
			}},
		},
		Handler: func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			for _, option := range i.ApplicationCommandData().Options {
				if option.Name == "user" {
					b.showAccounts(s, i, option.UserValue(nil).ID)
					return
				}
			}
			b.showAccounts(s, i, "")
		},
	}
}

// showAccounts answers the button and the command: with the card, or for someone
// without an account at once with the window. No ownerID means the one who asks.
func (b *Bot) showAccounts(s *discordgo.Session, i *discordgo.InteractionCreate, ownerID string) {
	actor, ok := requireGuildActor(s, i)
	if !ok {
		return
	}
	if ownerID != "" && ownerID != actor.ID {
		if b.mayChangeAccounts(s, i, ownerID) {
			b.answerWithCard(s, i, newAnswer, ownerID, b.accountsCardWith(accountNews{}))
		}
		return
	}
	ctx, cancel := cmdContext()
	defer cancel()
	accounts, err := b.accountService.Accounts(ctx, i.GuildID, actor.ID)
	if err != nil {
		respondError(s, i.Interaction, err)
		return
	}
	if len(accounts) == 0 {
		openWindow(s, i, addWindow(accountOwner{id: actor.ID, self: true}, accountsAddNew))
		return
	}
	b.answerWithCard(s, i, newAnswer, actor.ID, b.accountsCardWith(accountNews{}))
}

// handleAccountsClick answers the buttons and the choice lists on a card.
func (b *Bot) handleAccountsClick(s *discordgo.Session, i *discordgo.InteractionCreate, click accountsClick) {
	if !b.mayChangeAccounts(s, i, click.ownerID) {
		return
	}
	if click.action == accountsAdd {
		owner := accountOwner{id: click.ownerID, name: click.rest, self: click.ownerID == i.Member.User.ID}
		openWindow(s, i, addWindow(owner, accountsAdd))
		return
	}
	picked := click.rest
	if values := i.MessageComponentData().Values; len(values) > 0 {
		picked = values[0]
	}
	switch click.action {
	case accountsRename, accountsRenamePick:
		b.askNewName(s, i, click, picked)
	case accountsRemove, accountsRemovePick:
		b.askToRemove(s, i, click, picked)
	case accountsRemoveYes:
		ref, _ := parseAccountRef(picked)
		b.answerWithCard(s, i, sameCard, click.ownerID, func(ctx context.Context, owner accountOwner) (accountsMessage, error) {
			return b.removeAccount(ctx, i, owner, ref)
		})
	case accountsBack:
		b.answerWithCard(s, i, sameCard, click.ownerID, b.accountsCardWith(accountNews{}))
	}
}

// askNewName opens the window of Rename, after a choice if there are more accounts.
func (b *Bot) askNewName(s *discordgo.Session, i *discordgo.InteractionCreate, click accountsClick, picked string) {
	ctx, cancel := cmdContext()
	defer cancel()
	accounts, err := b.accountService.Accounts(ctx, i.GuildID, click.ownerID)
	if err != nil {
		respondError(s, i.Interaction, err)
		return
	}
	account, news, ok := pickedAccount(accounts, picked)
	switch {
	case ok:
		ref := refTo(account.ID, account.RSN)
		openWindow(s, i, renameWindow(accountsID(accountsRenameTo, click.ownerID, ref.String()), account.RSN))
	case picked != "" || len(accounts) == 0:
		b.answerWithCard(s, i, sameCard, click.ownerID, b.accountsCardWith(news))
	default:
		b.answerWithCard(s, i, sameCard, click.ownerID, func(_ context.Context, owner accountOwner) (accountsMessage, error) {
			return accountsChoice(owner, accounts, accountsRenamePick, "Which account do you want to rename?"), nil
		})
	}
}

// askToRemove shows the question, after a choice if there are more accounts.
func (b *Bot) askToRemove(s *discordgo.Session, i *discordgo.InteractionCreate, click accountsClick, picked string) {
	b.answerWithCard(s, i, sameCard, click.ownerID, func(ctx context.Context, owner accountOwner) (accountsMessage, error) {
		accounts, err := b.accountService.Accounts(ctx, i.GuildID, owner.id)
		if err != nil {
			return accountsMessage{}, err
		}
		account, news, ok := pickedAccount(accounts, picked)
		switch {
		case ok:
			return removeQuestion(owner, account), nil
		case picked != "" || len(accounts) == 0:
			return accountsCard(owner, accounts, news), nil
		}
		return accountsChoice(owner, accounts, accountsRemovePick, "Which account do you want to remove?"), nil
	})
}

// pickedAccount returns the account that someone chose, or the only one if there
// was nothing to choose. The news tell that the chosen one is gone.
func pickedAccount(accounts []competition.AccountStatus, picked string) (account competition.AccountStatus, news accountNews, ok bool) {
	if picked == "" {
		if len(accounts) == 1 {
			return accounts[0], news, true
		}
		return account, news, false
	}
	ref, _ := parseAccountRef(picked)
	if account, ok = ref.in(accounts); !ok {
		news = notThereAnyMore(ref.name)
	}
	return account, news, ok
}

// handleAccountsWindow does what someone sent in with a window.
func (b *Bot) handleAccountsWindow(s *discordgo.Session, i *discordgo.InteractionCreate, click accountsClick) {
	if !b.mayChangeAccounts(s, i, click.ownerID) {
		return
	}
	switch click.action {
	case accountsAdd:
		b.addAccounts(s, i, lookupOnCard, click, windowField(i.ModalSubmitData(), accountNamesField))
	case accountsAddNew:
		b.addAccounts(s, i, newAnswer, click, windowField(i.ModalSubmitData(), accountNamesField))
	case accountsRenameTo:
		ref, _ := parseAccountRef(click.rest)
		to := windowField(i.ModalSubmitData(), accountNameField)
		b.answerWithCard(s, i, lookupOnCard, click.ownerID, func(ctx context.Context, owner accountOwner) (accountsMessage, error) {
			return b.renameAccount(ctx, i, owner, ref, to)
		})
	}
}

func (b *Bot) addAccounts(s *discordgo.Session, i *discordgo.InteractionCreate, how answerWay, click accountsClick, names string) {
	b.answerWithCard(s, i, how, click.ownerID, func(ctx context.Context, owner accountOwner) (accountsMessage, error) {
		results, tooMany, err := b.accountService.AddAccounts(b.running, i.GuildID, owner.id, competition.SplitNames(names))
		var added []string
		for _, result := range results {
			if result.Account != nil {
				added = append(added, result.Account.RSN)
			}
		}
		if len(added) > 0 {
			b.accountsChanged(i, owner, "➕ Added "+codeNames(added), colorSolved)
		}
		if err != nil {
			return accountsMessage{}, err
		}
		return b.accountsCardWith(newsAboutAdded(results, tooMany))(ctx, owner)
	})
}

func (b *Bot) renameAccount(ctx context.Context, i *discordgo.InteractionCreate, owner accountOwner, ref accountRef, to string) (accountsMessage, error) {
	from, result, err := b.rename(ctx, i.GuildID, owner.id, ref, to)
	if errors.Is(err, competition.ErrAccountGone) {
		return b.accountsCardWith(notThereAnyMore(ref.name))(ctx, owner)
	}
	if err != nil {
		return accountsMessage{}, err
	}
	if result.Problem == 0 {
		b.accountsChanged(i, owner, renamedLine(from, result), colorRenamed)
	}
	return b.accountsCardWith(newsAboutRenamed(from, result, owner.self))(ctx, owner)
}

func renamedLine(from string, result competition.NameResult) string {
	line := fmt.Sprintf("✏️ %s is now %s", codeName(from), codeName(result.Name))
	if result.OtherAccount {
		line += "\nThis is another account, so its week starts at 0"
	}
	return line
}

// rename gives the account that a custom ID is about another name.
func (b *Bot) rename(ctx context.Context, guildID, ownerID string, ref accountRef, to string) (from string, result competition.NameResult, err error) {
	accounts, err := b.accountService.Accounts(ctx, guildID, ownerID)
	if err != nil {
		return "", result, err
	}
	account, ok := ref.in(accounts)
	if !ok {
		return "", result, competition.ErrAccountGone
	}
	result, err = b.accountService.RenameAccount(b.running, guildID, ownerID, account.ID, account.RSN, to)
	return account.RSN, result, err
}

func (b *Bot) removeAccount(ctx context.Context, i *discordgo.InteractionCreate, owner accountOwner, ref accountRef) (accountsMessage, error) {
	accounts, err := b.accountService.Accounts(ctx, i.GuildID, owner.id)
	if err != nil {
		return accountsMessage{}, err
	}
	account, ok := ref.in(accounts)
	if ok {
		err = b.accountService.RemoveAccount(ctx, owner.id, account.ID, account.RSN)
	}
	if !ok || errors.Is(err, competition.ErrAccountGone) {
		return b.accountsCardWith(notThereAnyMore(ref.name))(ctx, owner)
	}
	if err != nil {
		return accountsMessage{}, err
	}
	b.accountsChanged(i, owner, "➖ Removed "+codeName(account.RSN), colorProblem)
	return b.accountsCardWith(accountNews{lines: []string{"➖ " + codeName(account.RSN) + " is removed"}})(ctx, owner)
}

// codeNames writes "`A`, `B` and `C`".
func codeNames(names []string) string {
	var out []string
	for _, name := range names {
		out = append(out, codeName(name))
	}
	if len(out) == 1 {
		return out[0]
	}
	return strings.Join(out[:len(out)-1], ", ") + " and " + out[len(out)-1]
}

// accountsChanged updates the weekly post and tells the admins.
func (b *Bot) accountsChanged(i *discordgo.InteractionCreate, owner accountOwner, what string, color int) {
	b.leaderboardService.refreshSoon(owner.guildID)
	card := adminEmbed(what, color)
	card.Author = &discordgo.MessageEmbedAuthor{Name: owner.name, IconURL: owner.picture}
	if !owner.self {
		card.Footer = &discordgo.MessageEmbedFooter{Text: "Done by " + guildMemberDisplayName(i.Member)}
	}
	b.wg.Go(func() { b.logCard(context.Background(), owner.guildID, card) })
}

// accountsCardWith returns what draws the card of a member again.
func (b *Bot) accountsCardWith(news accountNews) makeCard {
	return func(ctx context.Context, owner accountOwner) (accountsMessage, error) {
		accounts, err := b.accountService.Accounts(ctx, owner.guildID, owner.id)
		if err != nil {
			return accountsMessage{}, err
		}
		return accountsCard(owner, accounts, news), nil
	}
}

// isAdmin does not ask Discord, so it leaves time for a window.
func isAdmin(i *discordgo.InteractionCreate) bool {
	return i.Member != nil && i.Member.Permissions&discordgo.PermissionAdministrator != 0
}

// mayChangeAccounts refuses who is not the owner of the accounts or an admin now.
func (b *Bot) mayChangeAccounts(s *discordgo.Session, i *discordgo.InteractionCreate, ownerID string) bool {
	actor, ok := requireGuildActor(s, i)
	if !ok {
		return false
	}
	if actor.ID != ownerID && !isAdmin(i) {
		respondError(s, i.Interaction, errAdminsOnly)
		return false
	}
	return true
}

func openWindow(s *discordgo.Session, i *discordgo.InteractionCreate, window *discordgo.InteractionResponse) {
	if err := s.InteractionRespond(i.Interaction, window); err != nil {
		log.Printf("Failed to open the window (%s): %v", interactionLabel(i.Interaction), withoutLink(err))
	}
}

// answerWay is how the answer to a click, a window or a command arrives.
type answerWay int

const (
	newAnswer    answerWay = iota // a private message of its own
	sameCard                      // the card that was clicked changes
	lookupOnCard                  // the same, and it says so while the bot looks at the hiscores
)

// lookupAnswerTime is longer than all lookups for one window can take. Discord
// takes an answer up to 15 minutes later.
const lookupAnswerTime = 10 * time.Minute

type makeCard func(ctx context.Context, owner accountOwner) (accountsMessage, error)

// answerWithCard answers within the three seconds of Discord, and shows what
// draw makes when that is ready.
func (b *Bot) answerWithCard(s *discordgo.Session, i *discordgo.InteractionCreate, how answerWay, ownerID string, draw makeCard) {
	first := &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredMessageUpdate}
	switch how {
	case newAnswer:
		first = &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral},
		}
	case lookupOnCard:
		first = &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseUpdateMessage,
			Data: &discordgo.InteractionResponseData{
				Embeds:     []*discordgo.MessageEmbed{{Description: lookingAtHiscores, Color: colorInfo}},
				Components: []discordgo.MessageComponent{},
			},
		}
	}
	if err := s.InteractionRespond(i.Interaction, first); err != nil {
		log.Printf("Failed to answer (%s): %v", interactionLabel(i.Interaction), withoutLink(err))
		return
	}
	b.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), lookupAnswerTime)
		defer cancel()
		var message accountsMessage
		owner, err := b.accountOwner(ctx, i, ownerID)
		if err == nil {
			message, err = draw(ctx, owner)
		}
		content, cards, buttons := "", []*discordgo.MessageEmbed{message.card}, message.buttons
		if err != nil {
			log.Printf("Failed (%s): %v", interactionLabel(i.Interaction), err)
			content, cards, buttons = errorText("", err), []*discordgo.MessageEmbed{}, []discordgo.MessageComponent{}
		}
		if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &content, Embeds: &cards, Components: &buttons}); err != nil {
			log.Printf("Failed to show the accounts (%s): %v", interactionLabel(i.Interaction), withoutLink(err))
		}
	})
}

// accountOwner finds out whose accounts a card is about. Somebody else than the
// one who clicks must be in the server.
func (b *Bot) accountOwner(ctx context.Context, i *discordgo.InteractionCreate, ownerID string) (accountOwner, error) {
	if ownerID == i.Member.User.ID {
		owner := ownerFrom(i.GuildID, i.Member)
		owner.self = true
		return owner, nil
	}
	member, err := b.members.find(ctx, i.GuildID, ownerID)
	if err != nil {
		return accountOwner{}, err
	}
	if member == nil {
		return accountOwner{guildID: i.GuildID, id: ownerID, name: nameWithoutDiscord(i, ownerID)}, nil
	}
	return ownerFrom(i.GuildID, member), nil
}

func ownerFrom(guildID string, member *discordgo.Member) accountOwner {
	inServer := *member
	inServer.GuildID = guildID // Discord leaves it out, and a picture for this server needs it
	return accountOwner{guildID: guildID, id: member.User.ID, name: guildMemberDisplayName(member), picture: inServer.AvatarURL("")}
}

// nameWithoutDiscord is the best name that a click or a command has itself, for
// when Discord does not answer about a member.
func nameWithoutDiscord(i *discordgo.InteractionCreate, userID string) string {
	switch data := i.Data.(type) {
	case discordgo.ApplicationCommandInteractionData:
		if data.Resolved != nil && data.Resolved.Users[userID] != nil {
			member := discordgo.Member{User: data.Resolved.Users[userID]}
			if resolved := data.Resolved.Members[userID]; resolved != nil {
				member.Nick = resolved.Nick
			}
			return guildMemberDisplayName(&member)
		}
	case discordgo.ModalSubmitInteractionData:
		if click, ok := parseAccountsID(data.CustomID); ok && click.action == accountsAdd && click.rest != "" {
			return click.rest
		}
	}
	return userID
}
