package discord

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// giveNoAnswer lets Discord never answer the requests that match.
func (b *devBot) giveNoAnswer(match func(method, path, body string) bool) (tries func() int) {
	n := 0
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	b.discord.intercept = func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if !match(r.Method, r.URL.Path, string(body)) {
			return nil, nil
		}
		b.discord.mu.Lock()
		n++
		b.discord.mu.Unlock()
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return func() int {
		b.discord.mu.Lock()
		defer b.discord.mu.Unlock()
		return n
	}
}

func (b *devBot) answerAgain() {
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	b.discord.intercept = nil
}

func countPrefix(lines []string, prefix string) (n int) {
	for _, line := range lines {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

// The members always see the post of the running week, whatever else fails.
func TestNoAnswerDoesNotKeepTheWeeklyPostAway(t *testing.T) {
	const newWeek = "# Quarter 1, week 1 of"
	isWinners := func(method, _, body string) bool {
		return method == http.MethodPost && strings.Contains(body, winnersOfQ4)
	}
	for _, tt := range []struct {
		name  string
		match func(method, path, body string) bool
	}{
		{"winners", isWinners},
		{"rights of the vote channel", func(_, path, _ string) bool { return strings.Contains(path, "/permissions/") }},
		{"polls", func(method, _, body string) bool {
			return method == http.MethodPost && strings.Contains(body, `"poll":`)
		}},
		{"new ranks", func(method, _, body string) bool {
			return method == http.MethodPost && strings.Contains(body, rankDoneButton)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runPaying(t, func(t *testing.T, b *devBot) {
				b.playQuarter(t, "ada", 85_000)
				b.member(t, "bram", 0)
				b.startWeek(t)
				tries := b.giveNoAnswer(tt.match)
				b.jump("owner", "friday")
				letSchedulerRun()
				b.pay(t, "bram", 13_000)
				letSchedulerRun()
				b.jump("owner", "sunday")
				time.Sleep(time.Minute + 6*time.Second) // the week changes in the next minute
				time.Sleep(6 * time.Minute)
				synctest.Wait()
				if lines := b.eventsLines(t); countPrefix(lines, newWeek) != 1 {
					t.Errorf("after some minutes the weekly channel = %q, want the new week", lines)
				}
				time.Sleep(3 * time.Hour)
				synctest.Wait()
				if tries() < 3 {
					t.Fatalf("%d requests got no answer, so this test shows nothing", tries())
				}
				b.answerAgain()
				for range 3 {
					letSchedulerRun()
				}
				lines := b.eventsLines(t)
				if countPrefix(lines, newWeek) != 1 || countPrefix(lines, winnersOfQ4) != 1 || len(lines) != 3 {
					t.Errorf("in the end the weekly channel = %q, want the new week and the winners once", lines)
				}
			})
		})
	}
}

// Also when Discord comes back between two requests of the same attempt.
func TestTheWinnersComeFirstWhenDiscordIsBack(t *testing.T) {
	for _, away := range []time.Duration{4 * time.Minute, 8 * time.Minute, 8*time.Minute + 55*time.Second, 3 * time.Hour} {
		t.Run(away.String(), func(t *testing.T) {
			runPaying(t, func(t *testing.T, b *devBot) {
				b.playQuarter(t, "ada", 85_000)
				b.startWeek(t)
				b.giveNoAnswer(func(_, path, _ string) bool {
					return strings.HasSuffix(path, "/messages") || strings.Contains(path, "/messages/")
				})
				b.jump("owner", "sunday")
				time.Sleep(away)
				b.answerAgain()
				for range 3 {
					letSchedulerRun()
				}
				lines := b.eventsLines(t)
				if len(lines) != 3 || lines[1] != winnersOfQ4 || !strings.HasPrefix(lines[2], "# Quarter 1") {
					t.Errorf("the weekly channel = %q, want the winners above the new week", lines)
				}
			})
		})
	}
}
