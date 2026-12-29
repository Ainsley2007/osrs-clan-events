package discord

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
)

// fakeDiscordAPI answers REST calls by "METHOD path", without the API prefix.
type fakeDiscordAPI struct {
	responses map[string]fakeResponse
	requests  []string // "METHOD path body"
}

type fakeResponse struct {
	status int
	body   string
}

func (f *fakeDiscordAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	key := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v"+discordgo.APIVersion)
	f.requests = append(f.requests, key+" "+string(body))
	resp, ok := f.responses[key]
	if !ok {
		resp = fakeResponse{http.StatusNoContent, ""}
	}
	return &http.Response{StatusCode: resp.status, Status: http.StatusText(resp.status), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(resp.body)), Request: r}, nil
}

func newFakeSession(t *testing.T, responses map[string]fakeResponse) (*discordgo.Session, *fakeDiscordAPI) {
	t.Helper()
	s, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatalf("discordgo.New: %v", err)
	}
	api := &fakeDiscordAPI{responses: responses}
	s.Client = &http.Client{Transport: api}
	s.State.User = &discordgo.User{ID: "bot"}
	return s, api
}

func TestVoteBoardPostPoll(t *testing.T) {
	s, fake := newFakeSession(t, map[string]fakeResponse{"POST /channels/c/messages": {200, `{"id":"m1"}`}})
	long := "Crowd favourite: " + strings.Repeat("é", 60)
	id, err := (&voteBoard{api: api{s}}).PostPoll(t.Context(), "c", "Next?", []string{long, "Mystery pick"}, 38)
	if err != nil || id != "m1" {
		t.Fatalf("PostPoll() = %q, %v, want m1", id, err)
	}
	var sent struct{ Poll *discordgo.Poll }
	if err := json.Unmarshal([]byte(strings.SplitN(fake.requests[0], " ", 3)[2]), &sent); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if n := len([]rune(sent.Poll.Answers[0].Media.Text)); n != maxPollAnswerLen {
		t.Errorf("long answer has %d characters, want %d", n, maxPollAnswerLen)
	}
	if sent.Poll.Duration != 38 || sent.Poll.AllowMultiselect || sent.Poll.Question.Text != "Next?" || sent.Poll.Answers[1].Media.Text != "Mystery pick" {
		t.Errorf("sent poll = %+v, want a 38-hour single-choice poll", sent.Poll)
	}
}

// A retried post could create a second poll, so a gateway error is returned at once.
func TestVoteBoardPostPollIsNotRetried(t *testing.T) {
	s, fake := newFakeSession(t, map[string]fakeResponse{"POST /channels/c/messages": {502, ""}})
	if _, err := (&voteBoard{api: api{s}}).PostPoll(t.Context(), "c", "Next?", []string{"a"}, 1); err == nil {
		t.Error("PostPoll() succeeded, want an error")
	}
	if len(fake.requests) != 1 {
		t.Errorf("requests = %d, want 1", len(fake.requests))
	}
}

func TestVoteBoardFindPoll(t *testing.T) {
	s, _ := newFakeSession(t, map[string]fakeResponse{"GET /channels/c/messages": {200, `[
		{"id":"m1","author":{"id":"bot"}},
		{"id":"m2","author":{"id":"other"},"poll":{"question":{"text":"Next?"}}},
		{"id":"m4","author":{"id":"bot"},"poll":{"question":{"text":"Next?"}}},
		{"id":"m3","author":{"id":"bot"},"poll":{"question":{"text":"Next?"}}}]`}})
	board := &voteBoard{api: api{s}}
	if id, err := board.FindPoll(t.Context(), "c", "Next?", []string{"m4"}); err != nil || id != "m3" {
		t.Errorf("FindPoll() = %q, %v, want m3", id, err)
	}
	if id, err := board.FindPoll(t.Context(), "c", "Other?", nil); err != nil || id != "" {
		t.Errorf("FindPoll(unknown) = %q, %v, want none", id, err)
	}
}

func TestVoteBoardReadsAndEndsPoll(t *testing.T) {
	s, fake := newFakeSession(t, map[string]fakeResponse{
		"GET /channels/c/messages/closed": {200, `{"id":"closed","poll":{"expiry":"2027-01-03T00:00:20Z",
			"answers":[{"answer_id":4,"poll_media":{"text":"a"}},{"answer_id":5,"poll_media":{"text":"b"}},{"answer_id":6,"poll_media":{"text":"c"}}],
			"results":{"is_finalized":true,"answer_counts":[{"id":6,"count":7},{"id":4,"count":2}]}}}`},
		"GET /channels/c/messages/open":        {200, `{"id":"open","poll":{"answers":[{"answer_id":1}],"results":{"is_finalized":false,"answer_counts":[{"id":1,"count":3}]}}}`},
		"GET /channels/c/messages/deleted":     {404, `{"code":10008,"message":"Unknown Message"}`},
		"GET /channels/c/messages/forbidden":   {403, `{"code":50001,"message":"Missing Access"}`},
		"POST /channels/c/polls/closed/expire": {200, `{}`},
	})
	board := &voteBoard{api: api{s}}

	got, err := board.Poll(t.Context(), "c", "closed")
	if err != nil {
		t.Fatalf("Poll(closed): %v", err)
	}
	want := &competition.PollState{Final: true, EndsAt: time.Date(2027, 1, 3, 0, 0, 20, 0, time.UTC), Votes: []int{2, 0, 7}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Poll(closed) mismatch (-want +got):\n%s", diff)
	}
	if got, err := board.Poll(t.Context(), "c", "open"); err != nil || got.Final {
		t.Errorf("Poll(open) = %+v, %v, want not final", got, err)
	}
	if _, err := board.Poll(t.Context(), "c", "deleted"); !errors.Is(err, competition.ErrPollGone) {
		t.Errorf("Poll(deleted) error = %v, want ErrPollGone", err)
	}
	if _, err := board.Poll(t.Context(), "c", "forbidden"); err == nil || errors.Is(err, competition.ErrPollGone) {
		t.Errorf("Poll(forbidden) error = %v, want one that is retried", err)
	}
	if err := board.EndPoll(t.Context(), "c", "closed"); err != nil {
		t.Errorf("EndPoll: %v", err)
	}
	if last := fake.requests[len(fake.requests)-1]; !strings.HasPrefix(last, "POST /channels/c/polls/closed/expire") {
		t.Errorf("EndPoll sent %q", last)
	}
}

func TestForceNextIsAdminOnly(t *testing.T) {
	store := newBoardStore(t)
	s, fake := newFakeSession(t, map[string]fakeResponse{
		"GET /guilds/g1":              {200, `{"id":"g1","owner_id":"owner"}`},
		"GET /guilds/g1/members/user": {200, `{"user":{"id":"user"},"roles":[]}`},
	})
	b := &Bot{session: s, voteService: competition.NewVoteService(store, nil, &voteBoard{api: api{s}}, nil)}
	if perms := b.forceNextCommand().Definition.DefaultMemberPermissions; perms == nil || *perms != discordgo.PermissionAdministrator {
		t.Error("/force-next is not limited to administrators")
	}

	b.handleForceNext(s, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "i", Token: "tok", GuildID: "g1", Type: discordgo.InteractionApplicationCommand,
		Member: &discordgo.Member{User: &discordgo.User{ID: "user"}},
		Data: discordgo.ApplicationCommandInteractionData{Name: "force-next", Options: []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: "boss", Type: discordgo.ApplicationCommandOptionString, Value: "Vorkath"}}},
	}})
	b.wg.Wait()

	if last := fake.requests[len(fake.requests)-1]; !strings.Contains(last, "you must be an administrator") {
		t.Errorf("reply = %q, want a refusal", last)
	}
	if _, err := store.ForcedMetric(t.Context(), "g1", database.EventTypeBOTW); !errors.Is(err, database.ErrNotFound) {
		t.Errorf("ForcedMetric() error = %v, want nothing stored", err)
	}
}

func TestMetricChoices(t *testing.T) {
	names := make([]string, 30)
	for i := range names {
		names[i] = "Boss"
	}
	if got := len(metricChoices(names, "")); got != maxAutocompleteChoices {
		t.Errorf("metricChoices(30 names) = %d choices, want %d", got, maxAutocompleteChoices)
	}
	if got := metricChoices([]string{"Vorkath", "Zulrah"}, " zul"); len(got) != 1 || got[0].Name != "Zulrah" {
		t.Errorf("metricChoices(zul) = %+v, want Zulrah", got)
	}
}

func TestRemovePollLeavesOtherMessagesAlone(t *testing.T) {
	d := newFakeDiscord()
	logs := d.channel("logs")
	logs.messages = []*fakeMessage{
		{id: "1", author: "bot", content: "older"},
		{id: "2", author: "bot", poll: &fakePoll{}},
		{id: "3", author: "member", content: "hello"},
		{id: "4", author: "bot", kind: messageTypePollResult, resultOf: "9"},
		{id: "5", author: "bot", kind: messageTypePollResult, resultOf: "2"},
	}
	for _, message := range logs.messages {
		if message.poll != nil {
			message.poll.announced = true
		}
	}
	session, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	session.Client = &http.Client{Transport: d}
	removed, err := (&voteBoard{api: api{session}}).RemovePoll(t.Context(), "logs", "2")
	if err != nil || !removed {
		t.Errorf("RemovePoll() = %v, %v, want that the result message was there", removed, err)
	}
	var left []string
	for _, message := range logs.messages {
		left = append(left, message.id)
	}
	if diff := cmp.Diff([]string{"1", "3", "4"}, left); diff != "" {
		t.Errorf("messages left (-want +got):\n%s", diff)
	}
}
