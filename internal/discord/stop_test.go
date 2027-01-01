package discord

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/proofstorage"
)

// slowStorage takes two seconds to keep a screenshot.
type slowStorage struct{ proofstorage.OriginalLinks }

func (s slowStorage) PersistFromURL(ctx context.Context, key, url string) (string, error) {
	time.Sleep(2 * time.Second)
	return s.OriginalLinks.PersistFromURL(ctx, key, url)
}

func TestStopWaitsForACommand(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.useStorage(t, slowStorage{})
		b.mustInitialize(t)
		submit := func() {
			b.beginCommand(ada, "submit-pb", textOption("category", "vorkath"), screenshotOption(), textOption("time", "01:00.00"))
		}
		go submit()
		time.Sleep(time.Second)
		if err := b.Stop(); err != nil {
			t.Fatal(err)
		}
		if got := len(b.discord.messages(t, proofsName)); got != 1 {
			t.Fatalf("%d posts after the stop, want the PB", got)
		}

		// discordgo hands over a command that came in just before the stop.
		b.discord.mu.Lock()
		answers := len(b.discord.replies)
		b.discord.mu.Unlock()
		submit()
		synctest.Wait()
		b.discord.mu.Lock()
		if got := len(b.discord.replies); got != answers {
			t.Errorf("%d answers after the stop, want none", got-answers)
		}
		b.discord.mu.Unlock()

		b.restart(t)
		b.react(t, "owner", pb.ApproveEmoji, b.lastProof(t))
		b.wantTotals(t, map[string]int{ada: 3000})
	})
}

func TestStopBreaksOffTheSetup(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.discord.takeAdminLog()
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			select {
			case <-time.After(9 * time.Second):
				return nil, nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		})
		b.wg.Go(b.initializeAllGuilds)
		time.Sleep(30 * time.Second)
		start := time.Now()
		if err := b.Stop(); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took > 10*time.Second {
			t.Errorf("the stop took %v, want at most one request", took)
		}
		b.wantAdminLog(t)

		b.setIntercept(nil)
		b.restart(t)
		b.mustInitialize(t)
		if got := b.discord.tree(); len(got) != 6 {
			t.Errorf("channels = %q, want the one for the admins and a category with four", got)
		}
	})
}

// The setup, a command and the week change run when the bot stops, in the order
// of main.
func TestStopInTheMiddleOfEverything(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.useStorage(t, slowStorage{})
		b.mustInitialize(t)
		b.startWeek(t)
		b.hiscores.delay = 5 * time.Second
		b.jump("owner", "sunday")
		b.hiscoresSay(nil)
		for len(b.lookups()) == 0 { // until the week change runs
			time.Sleep(time.Second)
		}
		b.wg.Go(b.initializeAllGuilds)
		go b.beginCommand(ada, "submit-pb", textOption("category", "vorkath"), screenshotOption(), textOption("time", "01:00.00"))
		time.Sleep(time.Second)

		start := time.Now()
		b.stop()
		if err := b.Stop(); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took > time.Minute {
			t.Errorf("the stop took %v", took)
		}
		synctest.Wait()
		// The hiscores stay slow: two writers at the same moment would wait for the
		// lock of SQLite, and with a mutex in between virtual time can stop.
		b.start(t)
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRandom)
		b.react(t, "owner", pb.ApproveEmoji, b.lastProof(t))
		b.wantTotals(t, map[string]int{ada: 3000})
	})
}
