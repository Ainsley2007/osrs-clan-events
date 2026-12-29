package discord

import "github.com/bwmarrin/discordgo"

// Command pairs a slash command's definition with its handler.
type Command struct {
	Definition *discordgo.ApplicationCommand
	Handler    func(s *discordgo.Session, i *discordgo.InteractionCreate)
}

func (b *Bot) setupCommands() {
	b.handlers = make(map[string]Command)

	b.registerCommand(b.setupLoggingChannelCommand())
	b.registerCommand(b.exitCommand())
	b.registerCommand(b.addAccountCommand())
	b.registerCommand(b.removeCommand())
	b.registerCommand(b.trackedCommand())
	b.registerCommand(b.renameCommand())
	b.registerCommand(b.startCommand())
	b.registerCommand(b.addPointsCommand())
	b.registerCommand(b.rankCommand())
	b.registerCommand(b.submitPBCommand())
	b.registerCommand(b.submitSplitCommand())
	b.registerCommand(b.forceNextCommand())
	if b.devClock != nil {
		b.registerCommand(b.devJumpCommand())
	}
	if b.devPlayers != nil {
		b.registerCommand(b.devPlayersCommand())
	}
}

func (b *Bot) registerCommand(cmd Command) {
	b.handlers[cmd.Definition.Name] = cmd
}
