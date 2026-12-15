package osrs

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// statusServer answers each request with the next status in statuses; the
// last one repeats. 200 responses carry body.
func statusServer(t *testing.T, body string, statuses ...int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		status := statuses[min(i, len(statuses)-1)]
		w.WriteHeader(status)
		if status == http.StatusOK {
			fmt.Fprint(w, body)
		} else {
			fmt.Fprint(w, "upstream trouble")
		}
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func TestPlayerStatsServerErrors(t *testing.T) {
	tests := []struct {
		name       string
		statuses   []int
		body       string
		wantStatus int // 0 means success
		wantCalls  int32
	}{
		{"502 then success is retried", []int{http.StatusBadGateway, http.StatusOK}, fakeStatsJSON, 0, 2},
		{"503 every time gives up after 4 attempts", []int{http.StatusServiceUnavailable}, "", http.StatusServiceUnavailable, 4},
		{"504 is retried", []int{http.StatusGatewayTimeout, http.StatusOK}, fakeStatsJSON, 0, 2},
		{"500 is not retried", []int{http.StatusInternalServerError}, "", http.StatusInternalServerError, 1},
		{"400 is not retried", []int{http.StatusBadRequest}, "", http.StatusBadRequest, 1},
		{"200 without a name is an API error", []int{http.StatusOK}, `{"skills":[]}`, http.StatusOK, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, calls := statusServer(t, tt.body, tt.statuses...)
			stats, err := newTestClient(server).PlayerStats(t.Context(), "TestPlayer")

			if got := calls.Load(); got != tt.wantCalls {
				t.Errorf("requests = %d, want %d", got, tt.wantCalls)
			}
			if tt.wantStatus == 0 {
				if err != nil || stats.Name != "TestPlayer" {
					t.Errorf("PlayerStats() = %+v, %v, want TestPlayer's stats", stats, err)
				}
				return
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.wantStatus {
				t.Errorf("PlayerStats() error = %v, want *APIError with status %d", err, tt.wantStatus)
			}
		})
	}
}

func TestPlayerStatsBadJSON(t *testing.T) {
	server, _ := statusServer(t, "{not json", http.StatusOK)
	if _, err := newTestClient(server).PlayerStats(t.Context(), "TestPlayer"); err == nil {
		t.Error("PlayerStats(bad JSON) error = nil, want a decode error")
	}
}

func TestPlayerStatsNetworkErrorIsRetried(t *testing.T) {
	server, _ := statusServer(t, fakeStatsJSON, http.StatusOK)
	client := newTestClient(server)
	server.Close() // every request now fails to connect

	_, err := client.PlayerStats(t.Context(), "TestPlayer")
	if err == nil || !strings.Contains(err.Error(), "execute request") {
		t.Errorf("PlayerStats(server down) error = %v, want an execute request error", err)
	}
}

func TestPlayerExistsPassesOtherErrors(t *testing.T) {
	server, _ := statusServer(t, "", http.StatusBadRequest)
	exists, err := newTestClient(server).PlayerExists(t.Context(), "TestPlayer")
	if exists || err == nil {
		t.Errorf("PlayerExists() = %t, %v, want false and the API error", exists, err)
	}
}

func TestSanitizeErrorMessage(t *testing.T) {
	long := strings.Repeat("x", 600)
	html := "<!DOCTYPE html><html><body>" + strings.Repeat("Service Unavailable ", 5) + "</body></html>"
	tests := []struct {
		name, body, want string
	}{
		{"short text is kept", "  rate limited  ", "rate limited"},
		{"HTML page is summarized", html, fmt.Sprintf("OSRS API returned 503: server error (HTML error page, %d bytes)", len(html))},
		{"long text is truncated", long, strings.Repeat("x", 500) + "... (truncated)"},
		{"medium text is kept", strings.Repeat("y", 100), strings.Repeat("y", 100)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sanitizeErrorMessage([]byte(tt.body), 503); got != tt.want {
				t.Errorf("sanitizeErrorMessage() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestErrorMessages(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{&PlayerNotFoundError{RSN: "Zezima"}, "player not found: Zezima"},
		{&RateLimitError{Message: "slow down"}, "rate limit exceeded: slow down"},
		{&APIError{StatusCode: 502, Message: "bad gateway"}, "API error (status 502): bad gateway"},
	}
	for _, tt := range tests {
		if got := tt.err.Error(); got != tt.want {
			t.Errorf("Error() = %q, want %q", got, tt.want)
		}
	}
}

func TestNewClient(t *testing.T) {
	c := NewClient()
	if c.baseURL != "https://secure.runescape.com/m=hiscore_oldschool" || c.httpClient.Timeout != 10*time.Second || c.retryBackoff != retryBackoffBase {
		t.Errorf("NewClient() = {baseURL: %q, timeout: %v, backoff: %v}, want the production settings", c.baseURL, c.httpClient.Timeout, c.retryBackoff)
	}
}

func TestBackoffFor(t *testing.T) {
	c := &Client{retryBackoff: time.Second}
	tests := []struct {
		attempt    int
		retryAfter time.Duration
		want       time.Duration
	}{
		{0, 0, time.Second},
		{2, 0, 4 * time.Second},
		{0, 10 * time.Second, 10 * time.Second},
		{10, 0, maxBackoff},
		{0, time.Hour, maxBackoff},
	}
	for _, tt := range tests {
		if got := c.backoffFor(tt.attempt, tt.retryAfter); got != tt.want {
			t.Errorf("backoffFor(%d, %v) = %v, want %v", tt.attempt, tt.retryAfter, got, tt.want)
		}
	}
}
