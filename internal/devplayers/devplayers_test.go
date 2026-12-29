package devplayers

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"osrs-events/internal/firebase"
	"osrs-events/internal/osrs"
)

func TestNamesAreNotRuneScapeNamesOrDiscordIDs(t *testing.T) {
	validRSN := regexp.MustCompile(`^[A-Za-z0-9 _-]{1,12}$`)
	seen := map[string]bool{}
	for _, p := range players {
		if len(p.rsns()) != p.accounts {
			t.Errorf("%s has accounts %q, want %d", p.name, p.rsns(), p.accounts)
		}
		for _, rsn := range p.rsns() {
			if validRSN.MatchString(rsn) || seen[rsn] {
				t.Errorf("%q is a valid RuneScape name or used twice", rsn)
			}
			seen[rsn] = true
		}
		if name, ok := Name(guildPrefix("123") + p.name); !ok || name != p.name {
			t.Errorf("Name() = %q, %v, want %q", name, ok, p.name)
		}
	}
	if len(players) != 12 {
		t.Errorf("%d players, want 12", len(players))
	}
	for _, real := range []string{"", "123456789012345678"} {
		if _, ok := Name(real); ok {
			t.Errorf("Name(%q) is a test player", real)
		}
	}
}

// TestPacesKeepTheirMeaning checks the players around the minimum for small
// minimums, where rounding matters, in every week of a year.
func TestPacesKeepTheirMeaning(t *testing.T) {
	for minimum := 2; minimum <= 200; minimum++ {
		pool := &firebase.OSRSConfig{Bosses: []firebase.BossConfig{{Name: "B", BossesToTrack: []string{"B", "C"}, ThresholdKC: minimum}}}
		week := func(p player, start time.Time) int {
			kills := func(at time.Time) int { return p.stats("x", pool, at).Activities[0].Score }
			return kills(start.AddDate(0, 0, 7)) - kills(start)
		}
		for i := range 52 {
			start := epoch.AddDate(0, 0, 7*i)
			for _, p := range players {
				gain := week(p, start)
				reaches, wants := gain*p.accounts >= minimum, p.boss >= 100 || p.accounts > 1
				if reaches != wants {
					t.Fatalf("minimum %d: %s gains %d per account, reaches it = %v, want %v", minimum, p.name, gain, reaches, wants)
				}
				if p.accounts > 1 && gain >= minimum {
					t.Fatalf("minimum %d: %s reaches it with one account", minimum, p.name)
				}
			}
		}
	}
}

func TestStatsKnowEverySkill(t *testing.T) {
	pool := &firebase.OSRSConfig{Skills: []firebase.SkillConfig{{Name: "mining", XPThreshold: 700}}}
	stats := players[0].stats("x", pool, epoch.AddDate(0, 0, 8))
	if len(stats.Skills) != len(skillNames) {
		t.Errorf("%d skills, want %d", len(stats.Skills), len(skillNames))
	}
	for _, skill := range stats.Skills {
		want := int64(0)
		if skill.Name == "mining" {
			want = 6300 + 900
		}
		if skill.XP != want {
			t.Errorf("%s = %d XP, want %d", skill.Name, skill.XP, want)
		}
	}
}

func TestRealAccountsUseTheRealHiscores(t *testing.T) {
	notFound := &osrs.PlayerNotFoundError{RSN: "Zezima"}
	h := NewHiscores(realHiscores{notFound}, noPools{})
	if _, err := h.PlayerStats(t.Context(), "Zezima"); !errors.Is(err, notFound) {
		t.Errorf("real account: error = %v, want the answer of the real hiscores", err)
	}
	if _, err := h.PlayerStats(t.Context(), "test:Ada"); !errors.Is(err, errNoPools) {
		t.Errorf("test player: error = %v, want %v", err, errNoPools)
	}
}

type realHiscores struct{ err error }

func (h realHiscores) PlayerStats(context.Context, string) (*osrs.PlayerStats, error) {
	return nil, h.err
}

var errNoPools = errors.New("no pools")

type noPools struct{}

func (noPools) FetchOSRSConfig(context.Context) (*firebase.OSRSConfig, error) { return nil, errNoPools }
