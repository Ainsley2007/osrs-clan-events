package discord

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/firebase"
)

// fakePictures has a picture for the boss and the skill of most tests.
type fakePictures struct{}

func (fakePictures) FetchOSRSConfig(context.Context) (*firebase.OSRSConfig, error) {
	return &firebase.OSRSConfig{
		Bosses: []firebase.BossConfig{{Name: "Zulrah", ImageURL: "https://pictures.example/zulrah.png"}},
		Skills: []firebase.SkillConfig{{Name: "Fishing", ImageURL: "https://pictures.example/fishing.png"}, {Name: "Slayer", ImageURL: "https://pictures.example/slayer.png"}},
	}, nil
}

// changingPools has one boss and one skill, whose links can change.
type changingPools struct {
	boss, skill firebase.Link
	noBoss      bool
	err         error
	hangs       bool
	asked       int
}

func (p *changingPools) FetchOSRSConfig(ctx context.Context) (*firebase.OSRSConfig, error) {
	p.asked++
	if p.hangs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if p.err != nil {
		return nil, p.err
	}
	config, _ := realMinimums{}.FetchOSRSConfig(ctx)
	config.Bosses[0].ImageURL, config.Skills[0].ImageURL = p.boss, p.skill
	if p.noBoss {
		config.Bosses[0].Name = "Zulrah"
	}
	return config, nil
}

const (
	bossPicture  = "https://pictures.example/boss.png"
	skillPicture = "https://pictures.example/skill.png"
)

func runPictures(t *testing.T, test func(t *testing.T, b *devBot, pools *changingPools)) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.pointsStart = time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
		pools := &changingPools{boss: bossPicture, skill: skillPicture}
		b.metrics = pools
		b.start(t)
		test(t, b, pools)
	})
}

// wantPictures checks the links on the cards of the weekly post.
func (b *devBot) wantPictures(t *testing.T, when, boss, skill string) {
	t.Helper()
	cards := b.discord.weeklyPost(t).embeds
	if len(cards) != 3 {
		t.Fatalf("%s: %d cards, want 3", when, len(cards))
	}
	for i, want := range []string{boss, skill, ""} {
		got := ""
		if cards[i].Thumbnail != nil {
			got = cards[i].Thumbnail.URL
		}
		if got != want {
			t.Errorf("%s: card %q has the picture %q, want %q", when, cards[i].Title, got, want)
		}
	}
}

// hour is enough for the hourly update.
func anHourLater() {
	time.Sleep(time.Hour + time.Minute)
	synctest.Wait()
}

func TestPicturesComeFromFirebase(t *testing.T) {
	runPictures(t, func(t *testing.T, b *devBot, pools *changingPools) {
		b.startWeek(t)
		b.wantPictures(t, "at the start", bossPicture, skillPicture)

		asked := pools.asked
		for range 20 {
			b.leaderboardService.RefreshLeaderboards(t.Context(), "g1")
		}
		if pools.asked != asked {
			t.Errorf("20 updates asked Firebase %d times, want none", pools.asked-asked)
		}

		const corrected = "https://pictures.example/better.png"
		pools.boss = corrected
		anHourLater()
		b.wantPictures(t, "with a corrected link", corrected, skillPicture)
		pools.boss = ""
		anHourLater()
		b.wantPictures(t, "without a link", "", skillPicture)
		pools.boss, pools.noBoss = corrected, false
		anHourLater()
		pools.noBoss = true
		anHourLater()
		b.wantPictures(t, "when the boss is not in the pool any more", corrected, skillPicture)
		if log := b.discord.takeAdminLog(); strings.Contains(strings.Join(log, ""), "⚠️") {
			t.Errorf("admin log = %q, want nothing about pictures", log)
		}
	})
}

// An update shortly before the correction does not hold it up.
func TestACorrectedPictureIsThereWithinTheHour(t *testing.T) {
	runPictures(t, func(t *testing.T, b *devBot, pools *changingPools) {
		b.startWeek(t)
		nextHour := time.Now().Truncate(time.Hour).Add(time.Hour)
		time.Sleep(time.Until(nextHour.Add(50 * time.Minute)))
		b.leaderboardService.RefreshLeaderboards(t.Context(), "g1")
		const corrected = "https://pictures.example/better.png"
		pools.boss = corrected
		time.Sleep(time.Until(nextHour.Add(62 * time.Minute)))
		synctest.Wait()
		b.wantPictures(t, "after the next hourly update", corrected, skillPicture)
	})
}

func TestAPictureNeverStopsTheWeeklyPost(t *testing.T) {
	for _, tt := range []struct {
		name        string
		trouble     func(p *changingPools)
		boss, skill string // pictures after the trouble
		log         string // the line about it
	}{
		{"no link", func(p *changingPools) { p.boss = "" }, "", skillPicture, ""},
		{"not a full address", func(p *changingPools) { p.boss = "pictures.example/boss.png" }, "", skillPicture, "is not a full https:// address"},
		{"http", func(p *changingPools) { p.skill = "http://pictures.example/skill.png" }, bossPicture, "", "is not a full https:// address"},
		{"only https://", func(p *changingPools) { p.boss = "https://" }, "", skillPicture, "is not a full https:// address"},
		{"boss refused", func(p *changingPools) { p.boss = "https://refused.example/boss.png" }, "", skillPicture, "Discord refuses the picture of Vorkath"},
		{"skill refused", func(p *changingPools) { p.skill = "https://refused.example/skill.png" }, bossPicture, "", "Discord refuses the picture of Mining"},
		{"both refused", func(p *changingPools) {
			p.boss, p.skill = "https://refused.example/1.png", "https://refused.example/2.png"
		}, "", "", "Discord refuses the picture of Mining"},
		{"Firebase fails", func(p *changingPools) { p.err = errors.New("unavailable") }, bossPicture, skillPicture, "No links to pictures from Firebase"},
		{"Firebase gives no answer", func(p *changingPools) { p.hangs = true }, bossPicture, skillPicture, "No links to pictures from Firebase"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runPictures(t, func(t *testing.T, b *devBot, pools *changingPools) {
				b.startWeek(t)
				var output bytes.Buffer
				log.SetOutput(&output)
				defer log.SetOutput(os.Stderr)
				tt.trouble(pools)
				anHourLater()
				b.gain(t, "Zezima", 7)
				anHourLater()
				b.wantPictures(t, "after two hours", tt.boss, tt.skill)
				lines := strings.Count(output.String(), "picture")
				if tt.log == "" && lines != 0 || tt.log != "" && !strings.Contains(output.String(), tt.log) {
					t.Errorf("log = %q, want a line with %q", output.String(), tt.log)
				}
				if tt.log != "" && strings.Count(output.String(), tt.log) != 1 {
					t.Errorf("%q is in the log %d times, want once", tt.log, strings.Count(output.String(), tt.log))
				}
				if admins := strings.Join(b.discord.takeAdminLog(), "\n"); strings.Contains(admins, "⚠️") {
					t.Errorf("admin log = %q, want nothing", admins)
				}
			})
		})
	}
}

// The first post after a start, while the pictures give trouble.
func TestFirstWeeklyPostWithoutPictures(t *testing.T) {
	for name, trouble := range map[string]func(p *changingPools){
		"no answer": func(p *changingPools) { p.hangs = true },
		"refused": func(p *changingPools) {
			p.boss, p.skill = "https://refused.example/1.png", "https://refused.example/2.png"
		},
	} {
		t.Run(name, func(t *testing.T) {
			runPictures(t, func(t *testing.T, b *devBot, pools *changingPools) {
				if _, err := b.eventService.StartWeek(t.Context(), "g1", new(sync.Mutex)); err != nil {
					t.Fatalf("StartWeek: %v", err)
				}
				b.stop()
				trouble(pools)
				b.start(t)
				letSchedulerRun()
				b.wantPictures(t, "after the start", "", "")
				if n := len(b.discord.messages(t, eventsName)); n != 1 {
					t.Errorf("%d posts, want 1", n)
				}
			})
		})
	}
}
