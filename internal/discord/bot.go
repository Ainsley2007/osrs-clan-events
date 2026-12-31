// Package discord connects the bot to Discord. It registers slash commands,
// handles interactions and reactions, and calls into package services.
package discord

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
	"osrs-events/internal/pb"
	"osrs-events/internal/proofstorage"
	"osrs-events/internal/scheduler"
	"osrs-events/internal/splits"

	"github.com/bwmarrin/discordgo"
)

// Bot is the Discord side of the app: it owns the gateway session, registers
// slash commands and routes interactions and reactions to the services.
type Bot struct {
	session            *discordgo.Session
	guildService       *competition.GuildService
	accountService     *competition.AccountService
	initializer        *guildInitializer
	eventService       *competition.EventService
	voteService        *competition.VoteService
	snapshotService    *competition.SnapshotService
	leaderboardService *eventBoard
	pointsService      *competition.PointsService
	pbService          *pb.Service
	splitService       *splits.Service
	pbBoard            *pbBoard
	reviewLocks        *guildLocks // by message in the proof queue instead of by guild
	turns              *guildLocks // by what insist sends
	handlers           map[string]Command
	api                api
	problems           *problemLog
	proofReminder      *proofReminder
	members            *memberKeeper
	ranks              *rankKeeper
	notifier           scheduler.Notifier
	devClock           *clock.Jumper       // nil unless in dev mode
	devPlayers         *devplayers.Service // nil unless in dev mode

	running     context.Context // cancelled by Stop; ends the long fetch of /start
	stopRunning context.CancelFunc

	mu             sync.Mutex
	initInProgress map[string]bool
	wg             sync.WaitGroup // handler work started with b.wg.Go

	// One-time removal of the old donation channels; see legacy_donation_cleanup.go.
	legacyStore           legacyDonationStore
	legacyDonationCleanup sync.Once
}

// New creates a Bot and its services. Call Start to connect. devClock adds
// /dev-jump and /dev-players; it must be nil outside dev mode. The week that
// starts at pointsStart is the first one that pays points; zero pays nothing.
func New(token string, store *database.SQLiteStore, osrsClient *osrs.Client, firebaseClient *firebase.RemoteConfigClient, proofStore proofstorage.Store, devClock *clock.Jumper, pointsStart time.Time) (*Bot, error) {
	dg, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, err
	}

	devMode := devClock != nil
	snapshotService := competition.NewSnapshotService(store, hiscoresFor(devMode, osrsClient, firebaseClient))
	pointsService := competition.NewPointsService(store, pointsStart)
	eventService := competition.NewEventService(store, snapshotService, firebaseClient)
	api := api{session: dg}
	problems := newProblemLog(store, api)
	leaderboardService := newEventBoard(store, pointsService, api, problems)
	members := newMemberKeeper(store, api, leaderboardService.refreshSoon)
	voteService := competition.NewVoteService(store, firebaseClient, &voteBoard{api: api}, problems)

	guildService := competition.NewGuildService(store)
	accountService := competition.NewAccountService(store, snapshotService, leaderboardService)
	pbBoard := newPBBoard(store, api, problems)
	pbService := pb.NewService(store, proofStore, pbBoard, pointsService)
	initializer := newGuildInitializer(api, store, leaderboardService, pbBoard, voteService, problems)

	running, stopRunning := context.WithCancel(context.Background())
	bot := &Bot{
		running:            running,
		stopRunning:        stopRunning,
		session:            dg,
		guildService:       guildService,
		accountService:     accountService,
		initializer:        initializer,
		api:                api,
		problems:           problems,
		members:            members,
		proofReminder:      &proofReminder{store: store, problems: problems},
		ranks:              newRankKeeper(store, api, problems, members),
		eventService:       eventService,
		voteService:        voteService,
		snapshotService:    snapshotService,
		leaderboardService: leaderboardService,
		pointsService:      pointsService,
		pbService:          pbService,
		splitService:       splits.NewService(store, proofStore, pbBoard, pointsService),
		pbBoard:            pbBoard,
		reviewLocks:        newGuildLocks(),
		turns:              newGuildLocks(),
		notifier:           NewSessionNotifier(api),
		devClock:           devClock,
		initInProgress:     make(map[string]bool),
		legacyStore:        store,
	}

	if devMode {
		bot.devPlayers = devplayers.NewService(accountService, store)
	}

	bot.setupCommands()

	bot.session.AddHandler(bot.ready)
	bot.session.AddHandler(bot.interactionCreate)
	bot.session.AddHandler(bot.messageReactionAdd)
	bot.session.AddHandler(bot.guildCreate)
	bot.session.AddHandler(bot.guildDelete)

	return bot, nil
}

// hiscoresFor returns the real hiscores, with a stand-in for the test players
// in front of them in dev mode.
func hiscoresFor(devMode bool, real competition.Hiscores, pools competition.OSRSConfigProvider) competition.Hiscores {
	if !devMode {
		return real
	}
	return devplayers.NewHiscores(real, pools)
}

// Scheduler wires background jobs to the bot's services and Discord notifier.
func (b *Bot) Scheduler(store scheduler.Store) *scheduler.Scheduler {
	return scheduler.New(store, b.eventService, b.snapshotService, b.pointsService, b.voteService, b.initializer, b.proofReminder, b.ranks, b.problems, b.notifier)
}

// RegisterCommands replaces the bot's slash commands in a guild. An empty
// guildID registers them globally.
func (b *Bot) RegisterCommands(guildID string) error {
	var commands []*discordgo.ApplicationCommand
	for _, cmd := range b.handlers {
		commands = append(commands, cmd.Definition)
	}

	_, err := b.session.ApplicationCommandBulkOverwrite(b.session.State.User.ID, guildID, commands)
	return err
}

// Start opens the Discord gateway connection.
func (b *Bot) Start() error {
	return b.session.Open()
}

// Stop closes the Discord gateway connection, so no new events arrive, then
// waits for in-flight handler work and PB follow-ups to finish. Each
// handler is bounded by its own context timeout; /start gives up if it is
// still looking up accounts.
func (b *Bot) Stop() error {
	b.stopRunning()
	err := b.session.Close()
	b.wg.Wait()
	b.pbBoard.stop()
	b.leaderboardService.stop()
	return err
}

func (b *Bot) ready(s *discordgo.Session, event *discordgo.Ready) {
	log.Printf("Logged in as: %v#%v", s.State.User.Username, s.State.User.Discriminator)
	b.wg.Go(func() { b.runLegacyDonationCleanup(event) })
	b.wg.Go(func() { b.cleanupRemovedGuilds(event) })
	b.wg.Go(b.initializeAllGuilds)
}

func (b *Bot) interactionCreate(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Type != discordgo.InteractionApplicationCommandAutocomplete {
		b.noteActor(i)
	}
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		cmdName := i.ApplicationCommandData().Name
		if cmd, ok := b.handlers[cmdName]; ok {
			// Log command used: guild (ID + name when in cache), user (ID + username)
			guildID := i.GuildID
			guildName := ""
			if g, err := s.State.Guild(guildID); err == nil && g != nil {
				guildName = g.Name
			}
			userID := ""
			username := ""
			if i.Member != nil && i.Member.User != nil {
				userID = i.Member.User.ID
				username = i.Member.User.Username
			} else if i.User != nil {
				userID = i.User.ID
				username = i.User.Username
			}
			if guildName != "" {
				log.Printf("command=%s guild=%s (%s) user=%s (%s)", cmdName, guildID, guildName, userID, username)
			} else {
				log.Printf("command=%s guild=%s user=%s (%s)", cmdName, guildID, userID, username)
			}
			cmd.Handler(s, i)
		}
	case discordgo.InteractionApplicationCommandAutocomplete:
		b.handleAutocomplete(s, i)
	case discordgo.InteractionMessageComponent:
		button := i.MessageComponentData().CustomID
		if postKey, ok := strings.CutPrefix(button, rankDoneButton); ok {
			b.handleRankDone(s, i, postKey)
			return
		}
		switch button {
		case joinButton:
			b.handleJoinButton(s, i)
		case myRankButton:
			b.showRank(s, i)
		}
	case discordgo.InteractionModalSubmit:
		if i.ModalSubmitData().CustomID == joinWindow {
			b.handleJoinWindow(s, i)
		}
	}
}

func (b *Bot) handleAutocomplete(s *discordgo.Session, i *discordgo.InteractionCreate) {
	data := i.ApplicationCommandData()

	switch data.Name {
	case "remove", "rename":
		b.handleRSNAutocomplete(s, i)
	case "submit-pb":
		b.handlePBCategoryAutocomplete(s, i)
	case "force-next":
		b.handleForceNextAutocomplete(s, i)
	}
}

func (b *Bot) handleRSNAutocomplete(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := cmdContext()
	defer cancel()

	userID, ok := interactionActorID(i)
	if !ok {
		if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionApplicationCommandAutocompleteResult,
			Data: &discordgo.InteractionResponseData{
				Choices: []*discordgo.ApplicationCommandOptionChoice{},
			},
		}); err != nil {
			log.Printf("Failed to respond to interaction: %v", err)
		}
		return
	}

	accounts, err := b.accountService.TrackedAccounts(ctx, userID)
	if err != nil {
		if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionApplicationCommandAutocompleteResult,
			Data: &discordgo.InteractionResponseData{
				Choices: []*discordgo.ApplicationCommandOptionChoice{},
			},
		}); err != nil {
			log.Printf("Failed to respond to interaction: %v", err)
		}
		return
	}

	choices := make([]*discordgo.ApplicationCommandOptionChoice, 0, len(accounts))
	for _, acc := range accounts {
		if len(choices) >= 25 {
			break
		}
		choices = append(choices, &discordgo.ApplicationCommandOptionChoice{
			Name:  acc.RSN,
			Value: acc.RSN,
		})
	}

	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionApplicationCommandAutocompleteResult,
		Data: &discordgo.InteractionResponseData{
			Choices: choices,
		},
	}); err != nil {
		log.Printf("Failed to respond to interaction: %v", err)
	}
}

func (b *Bot) guildCreate(s *discordgo.Session, event *discordgo.GuildCreate) {
	log.Printf("Guild event received: %s (%s)", event.Guild.Name, event.Guild.ID)
	b.ranks.CheckAll(event.Guild.ID)
	b.wg.Go(func() { b.initializeGuildAsync(event.Guild.ID) })
}

// firstSetupRetry is the wait before the setup of a guild is tried again. It
// doubles up to maxSetupRetry.
const (
	firstSetupRetry = time.Minute
	maxSetupRetry   = time.Hour
)

// initializeGuildAsync sets up a guild and keeps trying until that works, the
// bot stops or it is no longer in the guild.
func (b *Bot) initializeGuildAsync(guildID string) {
	b.mu.Lock()
	if b.initInProgress[guildID] {
		log.Printf("[Guild %s] Initialization already in progress, skipping", guildID)
		b.mu.Unlock()
		return
	}
	b.initInProgress[guildID] = true
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.initInProgress, guildID)
		b.mu.Unlock()
	}()

	for wait := firstSetupRetry; ; wait = min(2*wait, maxSetupRetry) {
		if _, err := b.session.State.Guild(guildID); err != nil {
			return
		}
		ctx, cancel := guildInitContext()
		err := b.initializer.InitializeGuild(ctx, guildID)
		cancel()
		if err == nil {
			return
		}
		log.Printf("Failed to initialize guild %s, trying again in %s: %v", guildID, wait, err)
		if sleep(b.running, wait) != nil {
			return
		}
	}
}

func (b *Bot) initializeAllGuilds() {
	log.Println("Initializing all guilds...")
	for _, guild := range b.session.State.Guilds {
		b.wg.Go(func() { b.initializeGuildAsync(guild.ID) })
	}
}
