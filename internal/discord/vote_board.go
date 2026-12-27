package discord

import (
	"context"
	"errors"
	"log"
	"time"

	"osrs-events/internal/competition"

	"github.com/bwmarrin/discordgo"
)

// voteBoard implements competition.PollBoard with native Discord polls.
type voteBoard struct {
	session *discordgo.Session
}

// pollRequestOptions bound every poll request by ctx. discordgo's own retries
// are off: they ignore ctx, and a retried post could create a second poll. The
// vote service retries instead.
func pollRequestOptions(ctx context.Context) []discordgo.RequestOption {
	return []discordgo.RequestOption{
		discordgo.WithContext(ctx),
		discordgo.WithRestRetries(0),
		discordgo.WithRetryOnRatelimit(false),
	}
}

func (b *voteBoard) PostPoll(ctx context.Context, channelID, question string, answers []string, hours int) (string, error) {
	poll := &discordgo.Poll{
		Question:   discordgo.PollMedia{Text: question},
		LayoutType: discordgo.PollLayoutTypeDefault,
		Duration:   hours,
	}
	for _, answer := range answers {
		poll.Answers = append(poll.Answers, discordgo.PollAnswer{Media: &discordgo.PollMedia{Text: truncateRunes(answer, maxPollAnswerLen)}})
	}
	msg, err := b.session.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{Poll: poll}, pollRequestOptions(ctx)...)
	if err != nil {
		return "", err
	}
	return msg.ID, nil
}

const maxPollAnswerLen = 55 // Discord's limit

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func (b *voteBoard) FindPoll(ctx context.Context, channelID, question string) (string, error) {
	msgs, err := b.session.ChannelMessages(channelID, 100, "", "", "", pollRequestOptions(ctx)...)
	if err != nil {
		return "", err
	}
	for _, msg := range msgs {
		if msg.Poll != nil && msg.Poll.Question.Text == question && msg.Author != nil && msg.Author.ID == b.session.State.User.ID {
			return msg.ID, nil
		}
	}
	return "", nil
}

func (b *voteBoard) Poll(ctx context.Context, channelID, messageID string) (*competition.PollState, error) {
	msg, err := b.session.ChannelMessage(channelID, messageID, pollRequestOptions(ctx)...)
	if isGoneErr(err) {
		return nil, competition.ErrPollGone
	}
	if err != nil {
		return nil, err
	}
	if msg.Poll == nil {
		return nil, errors.New("message has no poll")
	}
	return pollState(msg.Poll), nil
}

func pollState(poll *discordgo.Poll) *competition.PollState {
	state := &competition.PollState{}
	if poll.Expiry != nil {
		state.EndsAt = *poll.Expiry
	}
	counts := make(map[int]int)
	if poll.Results != nil {
		state.Final = poll.Results.Finalized
		for _, c := range poll.Results.AnswerCounts {
			counts[c.ID] = c.Count
		}
	}
	for _, answer := range poll.Answers {
		state.Votes = append(state.Votes, counts[answer.AnswerID]) // Discord leaves out answers without votes
	}
	return state
}

func (b *voteBoard) EndPoll(ctx context.Context, channelID, messageID string) error {
	// Session.PollExpire takes no request options, so it can't be bounded by ctx.
	endpoint := discordgo.EndpointPollExpire(channelID, messageID)
	_, err := b.session.RequestWithBucketID("POST", endpoint, nil, endpoint, pollRequestOptions(ctx)...)
	return err
}

func (b *voteBoard) SendAdminLog(ctx context.Context, channelID, message string) {
	embed := &discordgo.MessageEmbed{
		Description: message,
		Color:       0x5865F2,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
	}
	if _, err := b.session.ChannelMessageSendEmbed(channelID, embed, discordgo.WithContext(ctx)); err != nil {
		log.Printf("Failed to send to log channel %s: %v", channelID, err)
	}
}

// isGoneErr reports whether Discord says the message or its channel is deleted.
func isGoneErr(err error) bool {
	var restErr *discordgo.RESTError
	if !errors.As(err, &restErr) || restErr.Message == nil {
		return false
	}
	return restErr.Message.Code == discordgo.ErrCodeUnknownMessage || restErr.Message.Code == discordgo.ErrCodeUnknownChannel
}
