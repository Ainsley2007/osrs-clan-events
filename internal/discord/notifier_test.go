package discord

import (
	"errors"
	"testing"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/scheduler"
)

func TestClassifyDMError(t *testing.T) {
	restErr := func(code int) error {
		return &discordgo.RESTError{Message: &discordgo.APIErrorMessage{Code: code, Message: "nope"}}
	}
	tests := []struct {
		name            string
		err             error
		wantUnreachable bool
	}{
		{"no_mutual_guilds", restErr(errCodeNoMutualGuilds), true},
		{"dms_closed", restErr(discordgo.ErrCodeCannotSendMessagesToThisUser), true},
		{"other_rest_error", restErr(discordgo.ErrCodeUnknownChannel), false},
		{"network_error", errors.New("connection reset"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classifyDMError(tt.err)
			if errors.Is(got, scheduler.ErrDMUnreachable) != tt.wantUnreachable {
				t.Errorf("classifyDMError(%v) = %v, want unreachable %v", tt.err, got, tt.wantUnreachable)
			}
			if !errors.Is(got, tt.err) {
				t.Errorf("classifyDMError(%v) = %v, want it to wrap the original error", tt.err, got)
			}
		})
	}
}
