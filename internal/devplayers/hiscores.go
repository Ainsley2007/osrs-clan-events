package devplayers

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
)

// Hiscores answers for test players itself and asks the real hiscores about
// everyone else.
type Hiscores struct {
	real  competition.Hiscores
	pools competition.OSRSConfigProvider

	mu        sync.Mutex
	pool      *firebase.OSRSConfig // cached for a minute, not to fetch it for every account
	fetchedAt time.Time
}

// NewHiscores returns a stand-in in front of the real hiscores.
func NewHiscores(real competition.Hiscores, pools competition.OSRSConfigProvider) *Hiscores {
	return &Hiscores{real: real, pools: pools}
}

// PlayerStats implements competition.Hiscores.
func (h *Hiscores) PlayerStats(ctx context.Context, rsn string) (*osrs.PlayerStats, error) {
	if !strings.HasPrefix(rsn, prefix) {
		return h.real.PlayerStats(ctx, rsn)
	}
	pool, err := h.currentPool(ctx)
	if err != nil {
		return nil, err
	}
	var p player // someone who is no longer in the list does nothing
	if i := slices.IndexFunc(players, func(p player) bool { return slices.Contains(p.rsns(), rsn) }); i >= 0 {
		p = players[i]
	}
	return p.stats(rsn, pool, clock.Now()), nil
}

func (h *Hiscores) currentPool(ctx context.Context) (*firebase.OSRSConfig, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := clock.Now()
	if h.pool != nil && now.Sub(h.fetchedAt) < time.Minute {
		return h.pool, nil
	}
	pool, err := h.pools.FetchOSRSConfig(ctx)
	if err != nil {
		return nil, err
	}
	h.pool, h.fetchedAt = pool, now
	return pool, nil
}

// skillNames makes every skill known: a week can still run with a skill that
// was removed from the pool.
var skillNames = []string{
	"Attack", "Defence", "Strength", "Hitpoints", "Ranged", "Prayer", "Magic", "Cooking",
	"Woodcutting", "Fletching", "Fishing", "Firemaking", "Crafting", "Smithing", "Mining", "Herblore",
	"Agility", "Thieving", "Slayer", "Farming", "Runecraft", "Hunter", "Construction", "Sailing",
}

// stats returns the player's kills and XP at now. All kills of a boss that
// tracks several names go to the first one.
func (p player) stats(rsn string, pool *firebase.OSRSConfig, now time.Time) *osrs.PlayerStats {
	kills := make(map[string]int64)
	for _, boss := range pool.Bosses {
		if len(boss.BossesToTrack) > 0 {
			name := boss.BossesToTrack[0]
			kills[name] = max(kills[name], gained(int64(boss.ThresholdKC)*p.boss/100, now))
		}
	}
	xp := make(map[string]int64)
	for _, name := range skillNames {
		xp[strings.ToLower(name)] = 0
	}
	for _, skill := range pool.Skills {
		xp[strings.ToLower(skill.Name)] = gained(int64(skill.XPThreshold)*p.skill/100, now)
	}

	stats := &osrs.PlayerStats{Name: rsn}
	for name, score := range kills {
		stats.Activities = append(stats.Activities, osrs.Activity{Name: name, Score: int(score)})
	}
	for name, value := range xp {
		stats.Skills = append(stats.Skills, osrs.Skill{Name: name, XP: value})
	}
	return stats
}

// epoch is the Sunday on which the test players started with nothing.
var epoch = time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)

// gained returns the total gain since epoch for a pace per week. It grows once
// a day, at 00:00 UTC, so equal paces stay equal although the players are asked
// one after the other, and a full week is exactly perWeek.
func gained(perWeek int64, now time.Time) int64 {
	days := int64(now.Sub(epoch) / (24 * time.Hour))
	return days/7*perWeek + days%7*perWeek/7
}
