package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
)

const (
	colorProblem = 0xED4245
	colorSolved  = 0x57F287
	colorInfo    = 0x5865F2
	colorToDo    = 0xF59E0B

	problemLogTimeout = 20 * time.Second

	problemSetup       = "setup"
	problemVoteChannel = "vote-channel"
	problemWeeklyPost  = "weekly-post"
	problemPBBoards    = "pb-boards"
	problemOldChannel  = "old-channel/"
	problemAccount     = "account/"
	reminderProofQueue = "proof-queue-reminder"
)

// problemLog implements competition.ProblemLog with the log channel that the
// admins of a guild chose. It stores what they were told, so a restart does not
// repeat it.
type problemLog struct {
	store problemStore
	api   api
	locks *guildLocks

	mu     sync.Mutex
	logged map[string]string // last message per guild and problem in the bot's own log
	told   map[string]bool   // told, but storing that failed
}

type problemStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	AdminProblems(ctx context.Context, guildID string) (map[string]time.Time, error)
	SaveAdminProblem(ctx context.Context, guildID, problem string, reportedAt time.Time) error
	DeleteAdminProblem(ctx context.Context, guildID, problem string) error
}

func newProblemLog(store problemStore, api api) *problemLog {
	return &problemLog{
		store:  store,
		api:    api,
		locks:  newGuildLocks(),
		logged: make(map[string]string),
		told:   make(map[string]bool),
	}
}

// Report tells the admins about a problem, unless they already know or the bot
// stops: then work breaks off, and the next start does it again.
func (l *problemLog) Report(ctx context.Context, guildID, problem, message string) {
	if errors.Is(ctx.Err(), context.Canceled) {
		log.Printf("[Guild %s] The bot stops: %s", guildID, message)
		return
	}
	if l.changed(guildID, problem, message) {
		log.Printf("[Guild %s] %s", guildID, message)
	}
	l.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		if _, ok := reported[problem]; !ok && l.post(ctx, guildID, message, colorProblem) {
			l.save(ctx, guildID, problem)
		}
	})
}

// Solve tells the admins that a problem they were told about is over.
func (l *problemLog) Solve(ctx context.Context, guildID, problem, message string) {
	if l.changed(guildID, problem, "") {
		log.Printf("[Guild %s] %s", guildID, message)
	}
	l.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		if _, ok := reported[problem]; ok && l.post(ctx, guildID, message, colorSolved) {
			l.forget(ctx, guildID, problem)
		}
	})
}

// reportPBBoards reports the result of an update of the PB boards.
func (l *problemLog) reportPBBoards(ctx context.Context, guildID string, err error) {
	if err != nil {
		l.Report(ctx, guildID, problemPBBoards, fmt.Sprintf("⚠️ The PB boards could not be updated: %v. The bot tries again later.", err))
		return
	}
	l.Solve(ctx, guildID, problemPBBoards, "✅ The PB boards are up to date again.")
}

// ReportMissingAccounts compares the accounts that are not on the hiscores with
// those the admins know of. All new ones go in one message. One that is found
// again is forgotten, so that the next time it is a new one.
func (l *problemLog) ReportMissingAccounts(ctx context.Context, guildID string, missing []*database.MissingAccountNotification) {
	l.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		still := make(map[string]bool)
		var added, names []string
		for _, account := range slices.SortedFunc(slices.Values(missing), func(a, b *database.MissingAccountNotification) int { return strings.Compare(a.RSN, b.RSN) }) {
			problem := problemAccount + account.RSN
			if _, known := reported[problem]; !known {
				added = append(added, problem)
				names = append(names, codeName(account.RSN)+" of "+memberLabel(account.DiscordUserID))
			}
			still[problem] = true
		}
		for problem := range reported {
			if strings.HasPrefix(problem, problemAccount) && !still[problem] {
				l.forget(ctx, guildID, problem)
			}
		}
		if len(added) > 0 && l.post(ctx, guildID, "⚠️ Not on the hiscores: "+rsnPreview(names)+"\nIf a name changed, fix it with `/accounts`", colorProblem) {
			for _, problem := range added {
				l.save(ctx, guildID, problem)
			}
		}
	})
}

// withProblems runs work with the problems that the admins were told about. A
// problem is often that the time for something ran out, so it gets its own.
func (l *problemLog) withProblems(ctx context.Context, guildID string, work func(ctx context.Context, reported map[string]time.Time)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), problemLogTimeout)
	defer cancel()
	unlock, err := l.locks.lock(ctx, guildID)
	if err != nil {
		return
	}
	defer unlock()
	reported, err := l.store.AdminProblems(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load the reported problems: %v", guildID, err)
		return
	}
	l.mu.Lock()
	for key := range l.told {
		if problem, ok := strings.CutPrefix(key, guildID+"/"); ok {
			reported[problem] = clock.Now()
		}
	}
	l.mu.Unlock()
	work(ctx, reported)
}

// post sends a message to the log channel. It reports false if it did not
// arrive, also when no log channel is set, so that it is tried again.
func (l *problemLog) post(ctx context.Context, guildID, message string, color int) bool {
	guild, err := l.store.Guild(ctx, guildID)
	if err != nil {
		log.Printf("[Guild %s] Failed to load guild for log channel message: %v", guildID, err)
		return false
	}
	if guild.LogChannelID == "" {
		return false
	}
	err = l.api.sendEmbed(ctx, guild.LogChannelID, adminEmbed(message, color))
	failure := ""
	if err != nil {
		failure = err.Error()
	}
	if l.changed(guildID, "log-channel", failure) && err != nil {
		log.Printf("[Guild %s] Failed to send to log channel %s: %v", guildID, guild.LogChannelID, err)
	}
	return err == nil
}

func adminEmbed(message string, color int) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Description: truncateRunes(message, 4000),
		Color:       color,
	}
}

func (l *problemLog) save(ctx context.Context, guildID, problem string) {
	err := l.store.SaveAdminProblem(ctx, guildID, problem, clock.Now())
	if err != nil {
		log.Printf("[Guild %s] Failed to store that problem %s is reported: %v", guildID, problem, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		l.told[guildID+"/"+problem] = true
	}
}

func (l *problemLog) forget(ctx context.Context, guildID, problem string) {
	if err := l.store.DeleteAdminProblem(ctx, guildID, problem); err != nil {
		log.Printf("[Guild %s] Failed to store that problem %s is solved: %v", guildID, problem, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.told, guildID+"/"+problem)
}

// changed remembers the last message about a problem and reports whether it is
// a new one. An empty message means that there is no problem.
func (l *problemLog) changed(guildID, problem, message string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := guildID + "/" + problem
	changed := l.logged[key] != message
	if message == "" {
		delete(l.logged, key)
	} else {
		l.logged[key] = message
	}
	return changed
}
