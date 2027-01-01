package discord

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"

	"github.com/bwmarrin/discordgo"
)

// voteBoard implements competition.PollBoard with native Discord polls.
type voteBoard struct {
	api api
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
	msg, err := b.api.send(ctx, channelID, &discordgo.MessageSend{Poll: poll})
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

func (b *voteBoard) FindPoll(ctx context.Context, channelID, question string, known []string) (string, error) {
	msgs, err := b.api.latestMessages(ctx, channelID)
	if isGoneErr(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, msg := range msgs {
		if msg.Poll != nil && msg.Poll.Question.Text == question && b.api.isOwn(msg) && !slices.Contains(known, msg.ID) {
			return msg.ID, nil
		}
	}
	return "", nil
}

func (b *voteBoard) Poll(ctx context.Context, channelID, messageID string) (*competition.PollState, error) {
	msg, err := b.api.message(ctx, channelID, messageID)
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
		state.EndsAt = clock.FromReal(*poll.Expiry)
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
	return b.api.endPoll(ctx, channelID, messageID)
}

// messageTypePollResult is the message that Discord posts when a poll ends;
// discordgo has no constant for it.
const messageTypePollResult discordgo.MessageType = 46

func (b *voteBoard) RemovePoll(ctx context.Context, channelID, messageID string) (resultRemoved bool, err error) {
	msgs, err := b.api.messagesAfter(ctx, channelID, messageID)
	if isGoneErr(err) {
		return true, nil // the whole channel is gone
	}
	if err != nil {
		return false, pollRemovalErr(err)
	}
	for _, msg := range msgs {
		if msg.Type != messageTypePollResult || msg.MessageReference == nil || msg.MessageReference.MessageID != messageID {
			continue
		}
		if err := b.api.deleteMessage(ctx, channelID, msg.ID); err != nil && !isGoneErr(err) {
			return false, pollRemovalErr(err)
		}
		resultRemoved = true
	}
	if err := b.api.deleteMessage(ctx, channelID, messageID); err != nil && !isGoneErr(err) {
		return false, pollRemovalErr(err)
	}
	return resultRemoved, nil
}

func (b *voteBoard) IsVisible(ctx context.Context, channelID string) (bool, error) {
	channel, err := b.api.channel(ctx, channelID)
	if isRefused(err) {
		return false, nil // it is gone, or the bot can't see it
	}
	if err != nil {
		return false, err
	}
	return everyoneRights(channel.GuildID, channel).Deny&discordgo.PermissionViewChannel == 0, nil
}

func pollRemovalErr(err error) error {
	if isRefused(err) {
		return fmt.Errorf("%w: %w", competition.ErrPollRemovalRefused, err)
	}
	return err
}
