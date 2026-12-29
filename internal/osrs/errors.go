package osrs

import (
	"errors"
	"fmt"
)

// ErrOutOfTime is returned when the rate limit leaves no time for a request
// before the deadline.
var ErrOutOfTime = errors.New("no time left for the request")

// PlayerNotFoundError is returned when a player is not on the hiscores.
type PlayerNotFoundError struct {
	RSN string
}

func (e *PlayerNotFoundError) Error() string {
	return fmt.Sprintf("player not found: %s", e.RSN)
}

// RateLimitError is returned when the hiscores API rate limits the bot.
type RateLimitError struct {
	Message string
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limit exceeded: %s", e.Message)
}

// APIError is returned when the hiscores API responds with an unexpected
// status or an invalid body.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("API error (status %d): %s", e.StatusCode, e.Message)
}
