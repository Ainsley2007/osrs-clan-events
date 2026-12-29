// Package devplayers makes up members for the dev bot, with kills and XP that
// follow the bot's clock. Only dev mode may use it.
package devplayers

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"osrs-events/internal/competition"
)

// prefix starts the RSNs and Discord user IDs of all test players. Neither a
// RuneScape name nor a Discord ID can contain a colon.
const prefix = "test:"

// player is a made-up member. The paces are what each of their accounts gains
// in a full week, in percent of the minimum of the boss or skill.
type player struct {
	name        string
	accounts    int
	boss, skill int64
}

var players = []player{
	{"Ada", 1, 1000, 900},
	{"Bram", 1, 800, 1000}, // shares the second place for the boss with Cleo
	{"Cleo", 1, 800, 500},  // shares the third place for the skill with Dirk
	{"Dirk", 1, 600, 500},
	{"Eva", 1, 400, 400},
	{"Finn", 1, 300, 300},
	{"Gwen", 1, 200, 250},
	{"Hugo", 1, 150, 150},
	{"Iris", 1, 95, 95}, // just under the minimum
	{"Jaap", 2, 70, 70}, // reaches the minimum only with both accounts
	{"Kim", 1, 0, 200},  // only does skills
	{"Luuk", 1, 0, 0},   // does nothing
}

func (p player) rsns() []string {
	rsns := []string{prefix + p.name}
	for i := 2; i <= p.accounts; i++ {
		rsns = append(rsns, fmt.Sprintf("%s%s %d", prefix, p.name, i))
	}
	return rsns
}

func guildPrefix(guildID string) string { return prefix + guildID + ":" }

// Name returns the name of a test player, or false if the Discord user ID
// belongs to a real member.
func Name(discordUserID string) (string, bool) {
	rest, ok := strings.CutPrefix(discordUserID, prefix)
	if !ok {
		return "", false
	}
	_, name, ok := strings.Cut(rest, ":")
	return name, ok
}

// AccountName returns the RSN as people read it, which for a test player is
// without the prefix.
func AccountName(rsn string) string { return strings.TrimPrefix(rsn, prefix) }

// Store is the storage a Service needs.
type Store interface {
	DeleteMembersWithPrefix(ctx context.Context, guildID, discordUserIDPrefix string) (int, error)
}

// Service adds and removes the test players of a guild.
type Service struct {
	accounts *competition.AccountService
	store    Store
	mu       sync.Mutex // AddAccount does not guard against a second one at the same time
}

// NewService returns a Service.
func NewService(accounts *competition.AccountService, store Store) *Service {
	return &Service{accounts: accounts, store: store}
}

// Add makes the test players join, as with /add. Players who already joined
// stay as they are. It returns how many test players there are.
func (s *Service) Add(ctx context.Context, guildID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range players {
		for _, rsn := range p.rsns() {
			if _, err := s.accounts.AddAccount(ctx, guildPrefix(guildID)+p.name, guildID, rsn); err != nil {
				return 0, fmt.Errorf("add %s: %w", rsn, err)
			}
		}
	}
	return len(players), nil
}

// Remove deletes the test players with everything stored about them, and
// returns how many there were.
func (s *Service) Remove(ctx context.Context, guildID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.DeleteMembersWithPrefix(ctx, guildID, guildPrefix(guildID))
}
