package competition

import (
	"errors"
	"fmt"
	"testing"

	"osrs-events/internal/osrs"
)

func TestFailedAccountUpdateReason(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"not_found", &osrs.PlayerNotFoundError{RSN: "x"}, "not on hiscores"},
		{"wrapped_not_found", fmt.Errorf("fetch: %w", &osrs.PlayerNotFoundError{RSN: "x"}), "not on hiscores"},
		{"rate_limited", &osrs.RateLimitError{Message: "slow down"}, "rate limited"},
		{"server_error", &osrs.APIError{StatusCode: 503, Message: "unavailable"}, "hiscores HTTP 503"},
		{"other", errors.New("dial tcp: timeout"), "dial tcp: timeout"},
		{"nil", nil, "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (FailedAccountUpdate{Error: tt.err}).Reason(); got != tt.want {
				t.Errorf("FailedAccountUpdate{Error: %v}.Reason() = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}
