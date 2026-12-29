package discord

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"osrs-events/internal/database"
)

func renameReply(r *http.Request, status int, body string, header map[string]string) *http.Response {
	h := http.Header{}
	for k, v := range header {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func TestARenameNeverHoldsUpANewWeek(t *testing.T) {
	limit := map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset-After": "440"}
	tests := map[string]func(r *http.Request) (*http.Response, error){
		"refused": func(r *http.Request) (*http.Response, error) {
			return renameReply(r, http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":440,"global":false}`, limit), nil
		},
		"limit used up by an earlier rename": func(r *http.Request) (*http.Response, error) {
			return renameReply(r, http.StatusOK, `{"id":"c"}`, limit), nil
		},
		"never answered": func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		},
		"server error": func(r *http.Request) (*http.Response, error) {
			return renameReply(r, http.StatusBadGateway, `{}`, nil), nil
		},
	}
	for name, answer := range tests {
		t.Run(name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				guild := &database.Guild{GuildID: "g1", LogChannelID: "logs", BOTWChannelID: "botw", BOTWCategoryID: "category-botw", SOTWCategoryID: "category-sotw"}
				if err := b.store.SaveGuild(t.Context(), guild); err != nil {
					t.Fatalf("SaveGuild: %v", err)
				}
				renames := 0
				b.discord.rename = func(r *http.Request) (*http.Response, error) {
					renames++
					return answer(r)
				}

				start := time.Now()
				wantContains(t, "/start reply", b.command("owner", "start"), "Competitions Started")
				if took := time.Since(start); took > 2*renameTimeout {
					t.Errorf("/start took %v, want at most the time limit of two renames", took)
				}
				if renames != 2 {
					t.Fatalf("%d renames asked by /start, want 2", renames)
				}

				b.jump("owner", "sunday")
				letSchedulerRun()
				b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRandom)
				wantContains(t, "log channel", strings.Join(b.discord.adminLog, "\n"), "Weekly Rollover Complete")
			})
		})
	}
}
