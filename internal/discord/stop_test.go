package discord

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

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
