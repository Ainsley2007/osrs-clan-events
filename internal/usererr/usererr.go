// Package usererr has the errors that are written for the person who asked for
// something. Every other error is technical: package discord shows a general
// sentence for it and writes the error itself to the log of the bot.
package usererr

import (
	"errors"
	"fmt"
)

// Error is a text for the reader. Discord markdown is fine in it.
type Error string

func (e Error) Error() string { return string(e) }

// Errors that more than one package returns.
const (
	ChannelsNotReady   = Error("the bot is still setting up its channels. Try again in a minute")
	ScreenshotNotSaved = Error("the screenshot could not be saved. Try again")
)

// New formats a text for the reader.
func New(format string, args ...any) error { return Error(fmt.Sprintf(format, args...)) }

// Text returns what err has for the reader, or false if it is only technical.
func Text(err error) (string, bool) {
	var readable Error
	ok := errors.As(err, &readable)
	return string(readable), ok
}
