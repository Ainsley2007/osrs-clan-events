package discord

import (
	"context"
	"errors"
	"time"
)

// insistPause is the wait after no answer or an error of Discord.
const insistPause = 2 * time.Second

// insist sends a request until Discord takes or refuses it, or ctx is done.
// Requests with the same turn go one by one, so that waiting for a rate limit
// does not use up the time that api gives each of them.
//
// When the bot stops, a request that runs may end and no request is repeated.
// One that still waits for its first try gets it at once.
func (b *Bot) insist(ctx context.Context, turn string, request func() error) error {
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(b.running, cancel)()

	var last error
	for {
		unlock, err := b.turns.lock(waiting, turn)
		if err == nil && waiting.Err() != nil {
			unlock()
			err = waiting.Err()
		}
		if err != nil {
			if last == nil && ctx.Err() == nil {
				return request()
			}
			return errors.Join(err, last)
		}
		last = patiently(waiting, request)
		unlock()
		if last == nil || isRefused(last) || sleep(waiting, insistPause) != nil {
			return last
		}
	}
}
