package osrs

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const fakeStatsJSON = `{"name":"TestPlayer","skills":[{"id":0,"name":"Overall","rank":1,"level":2277,"xp":200000000}],"activities":[{"id":0,"name":"Zulrah","rank":1,"score":100}]}`

func newTestClient(server *httptest.Server) *Client {
	return &Client{
		httpClient:   server.Client(),
		rateLimiter:  NewRateLimiter(),
		baseURL:      server.URL,
		retryBackoff: 1 * time.Millisecond,
	}
}

func TestPlayerStats_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("player"); got != "TestPlayer" {
			t.Errorf("request player query = %q, want %q", got, "TestPlayer")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, fakeStatsJSON)
	}))
	defer server.Close()

	client := newTestClient(server)
	stats, err := client.PlayerStats(t.Context(), "TestPlayer")
	if err != nil {
		t.Fatalf("PlayerStats(TestPlayer) error = %v", err)
	}
	if stats == nil {
		t.Fatal("PlayerStats(TestPlayer) = nil, want stats")
	}
	if stats.Name != "TestPlayer" {
		t.Errorf("PlayerStats(TestPlayer).Name = %q, want %q", stats.Name, "TestPlayer")
	}
	if len(stats.Skills) == 0 {
		t.Fatal("PlayerStats(TestPlayer).Skills is empty, want skills")
	}
	if stats.Skills[0].Name != "Overall" {
		t.Errorf("PlayerStats(TestPlayer).Skills[0].Name = %q, want %q", stats.Skills[0].Name, "Overall")
	}
	if len(stats.Activities) == 0 {
		t.Error("PlayerStats(TestPlayer).Activities is empty, want activities")
	}
}

func TestPlayerStats_NonExistentAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client := newTestClient(server)
	stats, err := client.PlayerStats(t.Context(), "UnknownPlayer")
	if err == nil {
		t.Fatal("PlayerStats(UnknownPlayer) succeeded, want an error")
	}
	if stats != nil {
		t.Errorf("PlayerStats(UnknownPlayer) = %+v, want nil", stats)
	}

	var notFoundErr *PlayerNotFoundError
	if !errors.As(err, &notFoundErr) {
		t.Fatalf("PlayerStats(UnknownPlayer) error = %T %v, want *PlayerNotFoundError", err, err)
	}
	if notFoundErr.RSN != "UnknownPlayer" {
		t.Errorf("PlayerNotFoundError.RSN = %q, want %q", notFoundErr.RSN, "UnknownPlayer")
	}
}

func TestPlayerExists_ExistingAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, fakeStatsJSON)
	}))
	defer server.Close()

	client := newTestClient(server)
	exists, err := client.PlayerExists(t.Context(), "TestPlayer")
	if err != nil {
		t.Fatalf("PlayerExists(TestPlayer) error = %v", err)
	}
	if !exists {
		t.Error("PlayerExists(TestPlayer) = false, want true")
	}
}

func TestPlayerExists_NonExistentAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client := newTestClient(server)
	exists, err := client.PlayerExists(t.Context(), "UnknownPlayer")
	if err != nil {
		t.Fatalf("PlayerExists(UnknownPlayer) error = %v", err)
	}
	if exists {
		t.Error("PlayerExists(UnknownPlayer) = true, want false")
	}
}

func TestRateLimiter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, fakeStatsJSON)
	}))
	defer server.Close()

	client := newTestClient(server)
	start := time.Now()
	for i := 0; i < 6; i++ {
		if _, err := client.PlayerStats(t.Context(), "TestPlayer"); err != nil {
			t.Fatalf("PlayerStats() request %d error = %v", i, err)
		}
	}
	elapsed := time.Since(start)

	// Burst is 5; the 6th request should wait for the next token (~1s).
	if elapsed < 800*time.Millisecond {
		t.Errorf("6 PlayerStats() requests took %v, want at least 800ms (burst is 5)", elapsed)
	}
}

func TestPlayerStats_429RetrySuccess(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, fakeStatsJSON)
	}))
	defer server.Close()

	client := newTestClient(server)
	stats, err := client.PlayerStats(t.Context(), "TestPlayer")
	if err != nil {
		t.Fatalf("PlayerStats() after one 429 error = %v", err)
	}
	if stats == nil || stats.Name != "TestPlayer" {
		t.Fatalf("PlayerStats() = %+v, want stats for TestPlayer", stats)
	}
	if calls.Load() != 2 {
		t.Errorf("PlayerStats() made %d HTTP calls, want 2 (a 429, then a 200)", calls.Load())
	}
}

func TestParseRetryAfter(t *testing.T) {
	tests := []struct {
		header string
		want   time.Duration
	}{
		{"5", 5 * time.Second},
		{"0", 0},
		{"-1", 0},
		{"abc", 0},
		{"", 0},
	}
	for _, tc := range tests {
		resp := &http.Response{Header: make(http.Header)}
		if tc.header != "" {
			resp.Header.Set("Retry-After", tc.header)
		}
		got := parseRetryAfter(resp)
		if got != tc.want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestPlayerStats_429WithRetryAfterHonored(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, fakeStatsJSON)
	}))
	defer server.Close()

	client := newTestClient(server)
	stats, err := client.PlayerStats(t.Context(), "TestPlayer")
	if err != nil {
		t.Fatalf("PlayerStats() after a 429 with Retry-After error = %v", err)
	}
	if stats == nil || stats.Name != "TestPlayer" {
		t.Fatalf("PlayerStats() = %+v, want stats for TestPlayer", stats)
	}
}

func TestPlayerStats_429Exhaustion_ReturnsRateLimitError(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	client := newTestClient(server)
	_, err := client.PlayerStats(t.Context(), "TestPlayer")
	if err == nil {
		t.Fatal("PlayerStats() succeeded after exhausting retries, want an error")
	}
	var rlErr *RateLimitError
	if !errors.As(err, &rlErr) {
		t.Errorf("PlayerStats() error = %T %v, want *RateLimitError", err, err)
	}
	if got := calls.Load(); got != maxRetries+1 {
		t.Errorf("PlayerStats() made %d HTTP calls, want %d", got, maxRetries+1)
	}
}
