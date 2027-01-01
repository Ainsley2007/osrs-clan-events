package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	apiTimeout = 10 * time.Second
	// apiMaxWait is how long a request waits for a rate limit. Short limits,
	// such as 5 messages in 5 seconds, pass; a request over a longer one, such
	// as 2 renames in 10 minutes, fails at once.
	apiMaxWait = 5 * time.Second
)

// api calls Discord for work that must not wait on it. The methods of
// discordgo.Session sleep through every rate limit and retry, whatever their
// context says; these give up after apiTimeout and never retry, because a
// request that failed may still have reached Discord.
type api struct {
	session *discordgo.Session
}

// apiError tells in plain words why a request failed.
type apiError struct{ err error }

func (e *apiError) Unwrap() error { return e.err }

func (e *apiError) Error() string {
	var restErr *discordgo.RESTError
	var limitErr *discordgo.RateLimitError
	var netErr net.Error
	var urlErr *url.Error
	switch {
	case errors.As(e.err, &restErr) && restErr.Message != nil && restErr.Message.Message != "":
		return restErr.Message.Message
	case errors.As(e.err, &restErr) && restErr.Response != nil:
		return "Discord answered " + restErr.Response.Status
	case errors.As(e.err, &limitErr):
		return "Discord asks the bot to slow down"
	case errors.Is(e.err, context.DeadlineExceeded), errors.As(e.err, &netErr), errors.As(e.err, &urlErr):
		return "no answer from Discord" // the original text has the web address
	}
	return e.err.Error()
}

// isRefused reports whether Discord understood the request and said no, so
// that trying it again soon cannot help.
func isRefused(err error) bool {
	var restErr *discordgo.RESTError
	return errors.As(err, &restErr) && restErr.Response != nil && restErr.Response.StatusCode >= 400 && restErr.Response.StatusCode < 500
}

// isForbidden reports whether Discord said that the bot may not do that.
func isForbidden(err error) bool {
	var restErr *discordgo.RESTError
	return errors.As(err, &restErr) && restErr.Response != nil && restErr.Response.StatusCode == http.StatusForbidden
}

// hasCode reports whether Discord refused a request with one of the codes.
func hasCode(err error, codes ...int) bool {
	var restErr *discordgo.RESTError
	return errors.As(err, &restErr) && restErr.Message != nil && slices.Contains(codes, restErr.Message.Code)
}

// tooSoonError means that a request was not sent because of a rate limit.
type tooSoonError struct{ wait time.Duration }

func (e *tooSoonError) Error() string {
	return fmt.Sprintf("discord allows this again in %s", e.wait.Round(time.Second))
}

// patiently repeats a request for as long as Discord says that it is too soon,
// until ctx is done. Such a request had no effect, so repeating it is safe.
func patiently(ctx context.Context, request func() error) error {
	for {
		err := request()
		wait, limited := rateLimit(err)
		if !limited || sleep(ctx, max(wait, time.Second)) != nil {
			return err
		}
	}
}

// rateLimit reports whether a request failed because of a rate limit, and how
// long that lasts.
func rateLimit(err error) (wait time.Duration, limited bool) {
	var tooSoon *tooSoonError
	var limitErr *discordgo.RateLimitError
	switch {
	case errors.As(err, &tooSoon):
		return tooSoon.wait, true
	case errors.As(err, &limitErr):
		return limitErr.RetryAfter, true
	}
	return 0, false
}

// isGoneErr reports whether Discord says the message or the channel does not exist.
func isGoneErr(err error) bool {
	return hasCode(err, discordgo.ErrCodeUnknownMessage, discordgo.ErrCodeUnknownChannel)
}

// call sends one request. Requests with the same bucketID share a rate limit.
func (a api) call(ctx context.Context, method, endpoint, bucketID string, body, result any) error {
	return a.callWithFiles(ctx, method, endpoint, bucketID, body, nil, result)
}

// callWithFiles is like call and sends files along, if there are any.
func (a api) callWithFiles(ctx context.Context, method, endpoint, bucketID string, body any, files []*discordgo.File, result any) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	var data []byte
	var err error
	contentType := "application/json"
	switch {
	case len(files) > 0:
		contentType, data, err = discordgo.MultipartBodyWithJSON(body, files)
	case body != nil:
		data, err = json.Marshal(body)
	}
	if err != nil {
		return err
	}
	if err := a.do(ctx, method, endpoint, bucketID, contentType, data, result); err != nil {
		return &apiError{err}
	}
	return nil
}

func (a api) do(ctx context.Context, method, endpoint, bucketID, contentType string, data []byte, result any) error {
	limiter := a.session.Ratelimiter
	bucket := limiter.GetBucket(bucketID)
	for !bucket.TryLock() {
		if err := sleep(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
	if wait := limiter.GetWaitTime(bucket, 1); wait > apiMaxWait {
		bucket.Unlock()
		return &tooSoonError{wait}
	} else if wait > 0 {
		if err := sleep(ctx, wait); err != nil {
			bucket.Unlock()
			return err
		}
	}
	bucket.Remaining--
	response, err := a.session.RequestWithLockedBucket(method, endpoint, contentType, data, bucket, 0,
		discordgo.WithContext(ctx), discordgo.WithRestRetries(0), discordgo.WithRetryOnRatelimit(false))
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(response, result)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a api) guild(ctx context.Context, guildID string) (*discordgo.Guild, error) {
	var guild discordgo.Guild
	endpoint := discordgo.EndpointGuild(guildID)
	return &guild, a.call(ctx, http.MethodGet, endpoint, endpoint, nil, &guild)
}

func (a api) guildChannels(ctx context.Context, guildID string) ([]*discordgo.Channel, error) {
	var channels []*discordgo.Channel
	endpoint := discordgo.EndpointGuildChannels(guildID)
	err := a.call(ctx, http.MethodGet, endpoint, endpoint, nil, &channels)
	return channels, err
}

// newChannel describes a channel or a category that is made. Without a position
// it comes last; discordgo cannot send the first position.
type newChannel struct {
	Name                 string                           `json:"name"`
	Type                 discordgo.ChannelType            `json:"type"`
	Position             *int                             `json:"position,omitempty"`
	ParentID             string                           `json:"parent_id,omitempty"`
	PermissionOverwrites []*discordgo.PermissionOverwrite `json:"permission_overwrites,omitempty"`
}

func (a api) createChannel(ctx context.Context, guildID string, data newChannel) (*discordgo.Channel, error) {
	var channel discordgo.Channel
	endpoint := discordgo.EndpointGuildChannels(guildID)
	return &channel, a.call(ctx, http.MethodPost, endpoint, endpoint, data, &channel)
}

type channelPosition struct {
	ID       string `json:"id"`
	Position int    `json:"position"`
}

func (a api) orderChannels(ctx context.Context, guildID string, positions []channelPosition) error {
	endpoint := discordgo.EndpointGuildChannels(guildID)
	return a.call(ctx, http.MethodPatch, endpoint, endpoint, positions, nil)
}

func (a api) channel(ctx context.Context, channelID string) (*discordgo.Channel, error) {
	var channel discordgo.Channel
	endpoint := discordgo.EndpointChannel(channelID)
	return &channel, a.call(ctx, http.MethodGet, endpoint, endpoint, nil, &channel)
}

func (a api) moveChannel(ctx context.Context, channelID, parentID string) (*discordgo.Channel, error) {
	var channel discordgo.Channel
	endpoint := discordgo.EndpointChannel(channelID)
	return &channel, a.call(ctx, http.MethodPatch, endpoint, endpoint, discordgo.ChannelEdit{ParentID: parentID}, &channel)
}

// renameChannel has a rate limit of its own, so that running into it does not
// hold up other requests for the channel.
func (a api) renameChannel(ctx context.Context, channelID, name string) error {
	endpoint := discordgo.EndpointChannel(channelID)
	return a.call(ctx, http.MethodPatch, endpoint, endpoint+"#rename", discordgo.ChannelEdit{Name: name}, nil)
}

// setPermissions replaces all rights of a member or a role in a channel.
func (a api) setPermissions(ctx context.Context, channelID string, rights discordgo.PermissionOverwrite) error {
	return a.call(ctx, http.MethodPut, discordgo.EndpointChannelPermission(channelID, rights.ID), discordgo.EndpointChannelPermission(channelID, ""), rights, nil)
}

func (a api) deleteChannel(ctx context.Context, channelID string) error {
	endpoint := discordgo.EndpointChannel(channelID)
	return a.call(ctx, http.MethodDelete, endpoint, endpoint, nil, nil)
}

// send posts a message that pings nobody.
func (a api) send(ctx context.Context, channelID string, message *discordgo.MessageSend) (*discordgo.Message, error) {
	return a.sendTo(ctx, channelID, message, nil)
}

// sendTo posts a message that pings only the given users, if it tags them.
func (a api) sendTo(ctx context.Context, channelID string, message *discordgo.MessageSend, userIDs []string) (*discordgo.Message, error) {
	message.AllowedMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}, Users: userIDs}
	var sent discordgo.Message
	endpoint := discordgo.EndpointChannelMessages(channelID)
	// discordgo sends these two as null when they are empty, and Discord does not
	// allow them in a message with components V2.
	body := struct {
		*discordgo.MessageSend
		Embeds     []*discordgo.MessageEmbed `json:"embeds,omitempty"`
		StickerIDs []string                  `json:"sticker_ids,omitempty"`
	}{message, message.Embeds, message.StickerIDs}
	return &sent, a.call(ctx, http.MethodPost, endpoint, endpoint, body, &sent)
}

func (a api) sendEmbed(ctx context.Context, channelID string, embed *discordgo.MessageEmbed) error {
	_, err := a.send(ctx, channelID, &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{embed}})
	return err
}

// edit replaces the text, the cards and the buttons of a message, and pings nobody.
func (a api) edit(ctx context.Context, channelID, messageID, content string, embeds []*discordgo.MessageEmbed, buttons []discordgo.MessageComponent) error {
	if embeds == nil {
		embeds = []*discordgo.MessageEmbed{}
	}
	if buttons == nil {
		buttons = []discordgo.MessageComponent{}
	}
	return a.call(ctx, http.MethodPatch, discordgo.EndpointChannelMessage(channelID, messageID), discordgo.EndpointChannelMessage(channelID, ""), &discordgo.MessageEdit{
		Content:         &content,
		Embeds:          &embeds,
		Components:      &buttons,
		AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}},
	}, nil)
}

func (a api) message(ctx context.Context, channelID, messageID string) (*discordgo.Message, error) {
	var message discordgo.Message
	return &message, a.call(ctx, http.MethodGet, discordgo.EndpointChannelMessage(channelID, messageID), discordgo.EndpointChannelMessage(channelID, ""), nil, &message)
}

// lookForMessage has a rate limit of its own, so that looking for many messages
// does not hold up other requests for the channel.
func (a api) lookForMessage(ctx context.Context, channelID, messageID string) error {
	return a.call(ctx, http.MethodGet, discordgo.EndpointChannelMessage(channelID, messageID), discordgo.EndpointChannelMessage(channelID, "")+"#look", nil, nil)
}

// latestMessages returns up to 100 messages, newest first.
func (a api) latestMessages(ctx context.Context, channelID string) ([]*discordgo.Message, error) {
	return a.messages(ctx, channelID, discordgo.EndpointChannelMessages(channelID), url.Values{})
}

func (a api) member(ctx context.Context, guildID, userID string) (*discordgo.Member, error) {
	var member discordgo.Member
	return &member, a.call(ctx, http.MethodGet, discordgo.EndpointGuildMember(guildID, userID), discordgo.EndpointGuildMember(guildID, ""), nil, &member)
}

// messagesAfter returns up to 100 messages that directly follow messageID.
func (a api) messagesAfter(ctx context.Context, channelID, messageID string) ([]*discordgo.Message, error) {
	return a.messages(ctx, channelID, discordgo.EndpointChannelMessages(channelID), url.Values{"after": {messageID}})
}

func (a api) messages(ctx context.Context, channelID, bucketID string, query url.Values) ([]*discordgo.Message, error) {
	query.Set("limit", strconv.Itoa(100))
	var messages []*discordgo.Message
	endpoint := discordgo.EndpointChannelMessages(channelID)
	err := a.call(ctx, http.MethodGet, endpoint+"?"+query.Encode(), bucketID, nil, &messages)
	return messages, err
}

func (a api) deleteMessage(ctx context.Context, channelID, messageID string) error {
	return a.call(ctx, http.MethodDelete, discordgo.EndpointChannelMessage(channelID, messageID), discordgo.EndpointChannelMessage(channelID, "")+"#delete", nil, nil)
}

// removeReaction takes the reaction of one user off a message.
func (a api) removeReaction(ctx context.Context, channelID, messageID, emoji, userID string) error {
	return a.call(ctx, http.MethodDelete, discordgo.EndpointMessageReaction(channelID, messageID, emoji, userID), discordgo.EndpointMessageReaction(channelID, "", "", ""), nil, nil)
}

// clearReactions takes all reactions off a message.
func (a api) clearReactions(ctx context.Context, channelID, messageID string) error {
	return a.call(ctx, http.MethodDelete, discordgo.EndpointMessageReactionsAll(channelID, messageID), discordgo.EndpointMessageReactionsAll(channelID, ""), nil, nil)
}

// sendWithNonce posts a message that pings nobody. If Discord already has a
// message with the same nonce from the last minutes, it does not make another.
func (a api) sendWithNonce(ctx context.Context, channelID, bucketID, nonce string, message *discordgo.MessageSend) error {
	message.AllowedMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}
	body := struct {
		*discordgo.MessageSend
		Nonce        string `json:"nonce"`
		EnforceNonce bool   `json:"enforce_nonce"`
	}{message, nonce, true}
	return a.callWithFiles(ctx, http.MethodPost, discordgo.EndpointChannelMessages(channelID), bucketID, body, message.Files, nil)
}

func (a api) endPoll(ctx context.Context, channelID, messageID string) error {
	endpoint := discordgo.EndpointPollExpire(channelID, messageID)
	return a.call(ctx, http.MethodPost, endpoint, endpoint, nil, nil)
}

// openPrivateChat returns the ID of the private channel with a user. Asking for
// it again gives the same one.
func (a api) openPrivateChat(ctx context.Context, userID string) (string, error) {
	var channel discordgo.Channel
	endpoint := discordgo.EndpointUserChannels("@me")
	err := a.call(ctx, http.MethodPost, endpoint, endpoint, map[string]string{"recipient_id": userID}, &channel)
	return channel.ID, err
}

func (a api) directMessage(ctx context.Context, userID string, message *discordgo.MessageSend) error {
	channelID, err := a.openPrivateChat(ctx, userID)
	if err != nil {
		return err
	}
	_, err = a.send(ctx, channelID, message)
	return err
}

// isOwn reports whether the bot wrote the message.
func (a api) isOwn(message *discordgo.Message) bool {
	return message.Author != nil && a.session.State.User != nil && message.Author.ID == a.session.State.User.ID
}

// guildLocks holds a lock per guild.
type guildLocks struct {
	mu    sync.Mutex
	locks map[string]chan struct{}
}

func newGuildLocks() *guildLocks {
	return &guildLocks{locks: make(map[string]chan struct{})}
}

// lock waits for the guild's lock until ctx is done.
func (l *guildLocks) lock(ctx context.Context, guildID string) (unlock func(), err error) {
	l.mu.Lock()
	guildLock := l.locks[guildID]
	if guildLock == nil {
		guildLock = make(chan struct{}, 1)
		l.locks[guildID] = guildLock
	}
	l.mu.Unlock()
	select {
	case guildLock <- struct{}{}:
		return func() { <-guildLock }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
