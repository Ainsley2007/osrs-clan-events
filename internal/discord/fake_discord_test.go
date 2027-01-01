package discord

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// fakeDiscord is the server g1 on Discord. It remembers its channels and
// messages, and runs polls in real time: a poll ends when its duration is over
// or when the bot ends it. A few seconds later its results are final and
// Discord posts a message about them by itself.
type fakeDiscord struct {
	mu         sync.Mutex
	lastID     int64
	channels   []*fakeChannel            // all that exist
	made       []string                  // names of the channels and messages the bot made, in order
	changes    []string                  // "METHOD path" of every request that changes the server
	polls      []*fakePoll               // also deleted ones
	replies    []string                  // what the admin sees
	adminLog   []string                  // embeds in the channel "logs"
	weekLog    []string                  // messages about a week that the bot started; they come in every test
	colors     []int                     // of the embeds in adminLog
	adminCards []*discordgo.MessageEmbed // the same as in adminLog
	avatars    map[string]string         // hashes of pictures by user ID
	dms        int
	private    []shownMessage  // to members
	nonces     map[string]bool // of those messages

	roles       []*discordgo.Role   // without @everyone
	names       map[string]string   // display names by user ID; without one it is the ID
	members     map[string][]string // role IDs; someone who is not in it has none
	gone        map[string]bool     // users who are not in the server
	people      map[string]string   // who is in the list of members: "", "bot" or "pending"
	noList      bool                // Server Members Intent is off
	listed      int                 // requests for the list of members
	roleIcons   map[string]string   // data URI by role ID
	hasIcons    bool                // the server has ROLE_ICONS
	cards       []fakeReplyData     // the answers to commands and buttons
	shown       []shownMessage      // what someone who clicks sees, one after the other
	admins      map[string]bool     // user IDs
	firsts      []discordgo.InteractionResponseType
	windows     []string                  // the answers that open a window
	answers     []*discordgo.MessageEmbed // the cards in answers that came later
	roleChanges []string                  // "+role user", "-role user" and what was done to a role itself

	emojis        []*discordgo.Emoji // of the application of the bot
	emojiPictures map[string][]byte  // by ID

	// gateway is what the bot knows from the gateway. It hears about new channels,
	// but not in time about those that it moves or deletes itself.
	gateway *discordgo.State

	// fail, if set, answers a request when it returns a status. The name is that
	// of the channel or message that is made, or of the channel that is changed.
	fail func(method, path, name string) (status int, body string)
	// intercept, if set, answers a request when it returns a response or an error.
	intercept func(r *http.Request) (*http.Response, error)
	onCreate  func(name string) // runs before something is made
}

type fakeChannel struct {
	discordgo.Channel
	messages []*fakeMessage
	hidden   bool // the bot has no View Channel
}

type fakeMessage struct {
	id, author string
	kind       discordgo.MessageType
	content    string
	embeds     []*discordgo.MessageEmbed
	poll       *fakePoll
	resultOf   string // ID of the poll that this message is about
	reactions  int    // of the bot
	party      bool   // a member put a 🎉 on it
	button     string // custom ID of the first one
	label      string // of that button
	buttons    []string
	nonce      string
	file       []byte
	container  string   // its text
	color      int      // of the container
	notified   []string // user IDs that get a notification
}

type fakePoll struct {
	channelID string
	question  string
	answers   []string
	votes     map[string]int // by the start of the answer
	endsAt    time.Time
	ended     bool // by the bot
	announced bool // Discord posted the results
}

const (
	resultsDelay       = 5 * time.Second
	unknownChannel     = `{"message":"Unknown Channel","code":10003}`
	unknownMessage     = `{"message":"Unknown Message","code":10008}`
	missingPermissions = `{"message":"Missing Permissions","code":50013}`
	missingAccess      = `{"message":"Missing Access","code":50001}`
)

// newFakeDiscord returns a server with only the channel "logs".
func newFakeDiscord() *fakeDiscord {
	d := &fakeDiscord{lastID: 1000, names: map[string]string{}, avatars: map[string]string{}, members: map[string][]string{}, admins: map[string]bool{"owner": true}, gone: map[string]bool{}, people: map[string]string{}, roleIcons: map[string]string{}, nonces: map[string]bool{}, emojiPictures: map[string][]byte{}}
	d.add("logs", "", discordgo.ChannelTypeGuildText).ID = "logs"
	return d
}

// newID returns an ID that holds the time, as on Discord.
func (d *fakeDiscord) newID() string {
	d.lastID = max(d.lastID+1, (time.Now().UnixMilli()-1420070400000)<<22)
	return fmt.Sprint(d.lastID)
}

// add makes a channel that the bot did not make itself.
func (d *fakeDiscord) add(name, parentID string, kind discordgo.ChannelType) *fakeChannel {
	channel := &fakeChannel{Channel: discordgo.Channel{ID: d.newID(), GuildID: "g1", Name: name, ParentID: parentID, Type: kind, Position: len(d.channels)}}
	d.channels = append(d.channels, channel)
	if d.gateway != nil {
		if err := d.gateway.ChannelAdd(channel.gatewayChannel()); err != nil {
			panic(err)
		}
	}
	return channel
}

// gatewayChannel has only what the gateway also tells about a hidden channel.
func (c *fakeChannel) gatewayChannel() *discordgo.Channel {
	return &discordgo.Channel{ID: c.ID, GuildID: c.GuildID, Type: c.Type, ParentID: c.ParentID}
}

// connect sends the server to the state of a bot that has just started.
func (d *fakeDiscord) connect(state *discordgo.State) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	guild := &discordgo.Guild{ID: "g1"}
	for _, channel := range d.channels {
		guild.Channels = append(guild.Channels, channel.gatewayChannel())
	}
	d.gateway = state
	return state.GuildAdd(guild)
}

func (d *fakeDiscord) channel(id string) *fakeChannel {
	for _, channel := range d.channels {
		if channel.ID == id {
			return channel
		}
	}
	return nil
}

func (d *fakeDiscord) channelNamed(name string) *fakeChannel {
	for _, channel := range d.channels {
		if channel.Name == name {
			return channel
		}
	}
	return nil
}

// tree lists the categories with their channels in the order that members see.
func (d *fakeDiscord) tree() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	sorted := slices.Clone(d.channels)
	slices.SortStableFunc(sorted, func(a, b *fakeChannel) int { return a.Position - b.Position })
	var out []string
	for _, channel := range sorted {
		if channel.ParentID != "" {
			continue
		}
		out = append(out, channel.Name)
		for _, child := range sorted {
			if child.ParentID == channel.ID {
				out = append(out, channel.Name+"/"+child.Name)
			}
		}
	}
	return out
}

func (d *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body)) // intercept may pass it on
	if d.intercept != nil {
		if response, err := d.intercept(r); response != nil || err != nil {
			return response, err
		}
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v"+discordgo.APIVersion)
	status, reply := d.answer(r, path, body)
	return fakeReply(r, status, reply, nil), nil
}

func fakeReply(r *http.Request, status int, body string, header map[string]string) *http.Response {
	h := http.Header{}
	for k, v := range header {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

type sentRow struct {
	Type        discordgo.ComponentType
	AccentColor int `json:"accent_color"`
	Components  []struct {
		Type        discordgo.ComponentType
		Content     string
		CustomID    string `json:"custom_id"`
		Label       string
		Style       discordgo.ButtonStyle
		Placeholder string
		Options     []discordgo.SelectMenuOption
	}
}

type shownMessage struct {
	to      string // user ID, only of a private message
	content string
	embeds  []*discordgo.MessageEmbed
	rows    []sentRow
}

type sentToDiscord struct {
	Name, Content string
	ParentID      string `json:"parent_id"`
	Type          discordgo.ChannelType
	Position      *int
	Overwrites    []*discordgo.PermissionOverwrite `json:"permission_overwrites"`
	Poll          *discordgo.Poll
	Embeds        []*discordgo.MessageEmbed
	Data          fakeReplyData
	Components    *[]sentRow
	Mentions      discordgo.MessageAllowedMentions `json:"allowed_mentions"`
	Flags         discordgo.MessageFlags
	Nonce         string
	EnforceNonce  bool   `json:"enforce_nonce"`
	Recipient     string `json:"recipient_id"`
	file          []byte
	rights        discordgo.PermissionOverwrite
}

func (d *fakeDiscord) answer(r *http.Request, path string, body []byte) (int, string) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	var sent sentToDiscord
	body, file := splitFile(r, body)
	_ = json.Unmarshal(body, &sent)
	sent.file = file
	if parts[len(parts)-2] == "permissions" {
		_ = json.Unmarshal(body, &sent.rights)
	}
	for _, card := range sent.Embeds {
		if card.Thumbnail != nil && strings.Contains(card.Thumbnail.URL, "refused") {
			return http.StatusBadRequest, `{"message":"Invalid Form Body","code":50035}`
		}
	}
	if status, reply := checkPicture(slices.Concat(sent.Embeds, sent.Data.Embeds), file); status != 0 {
		return status, reply
	}
	if sent.Flags&discordgo.MessageFlagsIsComponentsV2 != 0 {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(body, &fields)
		for _, field := range []string{"content", "embeds", "sticker_ids", "poll"} {
			if value, ok := fields[field]; ok {
				return http.StatusBadRequest, fmt.Sprintf(`{"message":"%s is %s in a message with components V2","code":50035}`, field, strings.ReplaceAll(string(value), `"`, "'"))
			}
		}
	}
	name := sent.Name + sent.Content
	if name == "" && len(sent.Embeds) > 0 {
		name = sent.Embeds[0].Title
	}
	if d.onCreate != nil && r.Method == http.MethodPost && (path == "/guilds/g1/channels" || parts[len(parts)-1] == "messages") {
		d.onCreate(name)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.announceResults()
	switch parts[0] {
	case "interactions":
		if discordgo.InteractionResponseType(sent.Type) == discordgo.InteractionResponseModal {
			d.firsts = append(d.firsts, discordgo.InteractionResponseModal)
			d.windows = append(d.windows, string(body))
			return http.StatusNoContent, ""
		}
		if messageID, ok := strings.CutPrefix(parts[1], "click-"); ok && sent.Data.Embeds == nil && sent.Data.Flags == 0 {
			d.updateClicked(messageID, body)
			return http.StatusNoContent, ""
		}
		if kind := discordgo.InteractionResponseType(sent.Type); kind == discordgo.InteractionResponseUpdateMessage || kind == discordgo.InteractionResponseChannelMessageWithSource {
			d.shown = append(d.shown, shownMessage{content: sent.Data.Content, embeds: sent.Data.Embeds, rows: sent.Data.Components})
		}
		d.firsts = append(d.firsts, discordgo.InteractionResponseType(sent.Type))
		d.replies = append(d.replies, sent.Data.Content)
		d.cards = append(d.cards, sent.Data)
		return http.StatusOK, `{}`
	case "webhooks":
		reply := sent.Content
		if sent.Components != nil {
			d.shown = append(d.shown, shownMessage{content: sent.Content, embeds: sent.Embeds, rows: *sent.Components})
		}
		for _, card := range sent.Embeds {
			reply += card.Title + "\n" + card.Description
			d.answers = append(d.answers, card)
		}
		d.replies = append(d.replies, reply)
		return http.StatusOK, `{}`
	}
	if d.fail != nil {
		subject := name
		if parts[0] == "channels" && r.Method != http.MethodPost {
			if channel := d.channel(parts[1]); channel != nil {
				subject = channel.Name
			}
		}
		if status, reply := d.fail(r.Method, path, subject); status != 0 {
			return status, reply
		}
	}
	if r.Method != http.MethodGet && !strings.HasPrefix(path, "/channels/logs/") {
		d.changes = append(d.changes, r.Method+" "+path)
	}
	switch {
	case path == "/users/@me/channels":
		d.dms++
		return http.StatusOK, fmt.Sprintf(`{"id":"dm-%s"}`, sent.Recipient)
	case parts[0] == "users":
		return http.StatusOK, fmt.Sprintf(`{"id":%q}`, parts[1])
	case path == emojiPath:
		return d.answerEmojis(r.Method, body)
	case path == "/guilds/g1":
		return http.StatusOK, d.guildJSON()
	case path == "/guilds/g1/members":
		return d.answerMembers(r.URL.Query())
	case strings.HasPrefix(path, "/guilds/g1/members/"):
		return d.answerMember(r.Method, parts[3:])
	case strings.HasPrefix(path, "/guilds/g1/roles"):
		return d.answerRoles(r.Method, parts[3:], body)
	case path == "/guilds/g1/channels":
		return d.answerGuildChannels(r.Method, body, sent)
	case parts[0] == "channels" && strings.HasPrefix(parts[1], "dm-"):
		if sent.EnforceNonce {
			if d.nonces[sent.Nonce] {
				return http.StatusOK, `{}`
			}
			d.nonces[sent.Nonce] = true
		}
		private := shownMessage{to: strings.TrimPrefix(parts[1], "dm-"), content: sent.Content, embeds: sent.Embeds}
		if sent.Components != nil {
			private.rows = *sent.Components
		}
		d.private = append(d.private, private)
		return http.StatusOK, `{}`
	case parts[0] == "channels":
		return d.answerChannel(r, parts[1], parts[2:], sent, name)
	}
	return http.StatusOK, `{}`
}

func (d *fakeDiscord) answerGuildChannels(method string, body []byte, sent sentToDiscord) (int, string) {
	switch method {
	case http.MethodPost:
		channel := d.add(sent.Name, sent.ParentID, sent.Type)
		channel.PermissionOverwrites = sent.Overwrites
		if sent.Position != nil {
			channel.Position = *sent.Position
		}
		d.made = append(d.made, sent.Name)
		return http.StatusOK, asJSON(channel.Channel)
	case http.MethodPatch:
		var positions []channelPosition
		_ = json.Unmarshal(body, &positions)
		for _, p := range positions {
			d.channel(p.ID).Position = p.Position
		}
		return http.StatusNoContent, ""
	}
	var channels []discordgo.Channel
	for _, channel := range d.channels {
		if !channel.hidden {
			channels = append(channels, channel.Channel)
		}
	}
	return http.StatusOK, asJSON(channels)
}

func (d *fakeDiscord) answerChannel(r *http.Request, id string, rest []string, sent sentToDiscord, name string) (int, string) {
	channel := d.channel(id)
	if channel == nil {
		return http.StatusNotFound, unknownChannel
	}
	if channel.hidden {
		return http.StatusForbidden, missingAccess
	}
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodPatch:
			if sent.Name != "" {
				channel.Name = sent.Name
			}
			if sent.ParentID != "" {
				channel.ParentID = sent.ParentID
			}
		case http.MethodDelete:
			d.delete(id)
		}
		return http.StatusOK, asJSON(channel.Channel)
	}
	if rest[0] == "permissions" {
		rights := sent.rights
		channel.PermissionOverwrites = append(slices.DeleteFunc(channel.PermissionOverwrites, func(o *discordgo.PermissionOverwrite) bool { return o.ID == rest[1] }), &rights)
		channel.hidden = !channel.isVisibleTo("bot")
		return http.StatusNoContent, ""
	}
	if len(rest) == 1 && r.Method == http.MethodGet {
		var messages []map[string]any
		for _, message := range slices.Backward(channel.messages) {
			if after := r.URL.Query().Get("after"); message.id > after {
				messages = append(messages, message.json())
			}
		}
		return http.StatusOK, asJSON(messages)
	}
	if len(rest) == 1 {
		if i := slices.IndexFunc(channel.messages, func(m *fakeMessage) bool { return sent.EnforceNonce && m.nonce == sent.Nonce }); i >= 0 {
			return http.StatusOK, asJSON(channel.messages[i].json())
		}
		message := &fakeMessage{id: d.newID(), author: "bot", content: sent.Content, embeds: sent.Embeds, nonce: sent.Nonce, file: sent.file}
		if sent.Flags&discordgo.MessageFlagsIsComponentsV2 != 0 {
			container := (*sent.Components)[0]
			message.container, message.color = container.Components[0].Content, container.AccentColor
			for _, id := range sent.Mentions.Users {
				if strings.Contains(message.container, "<@"+id+">") {
					message.notified = append(message.notified, id)
				}
			}
			name, _, _ = strings.Cut(message.container, "\n")
		} else {
			message.setButtons(sent.Components)
		}
		if sent.Poll != nil {
			message.poll = &fakePoll{channelID: id, question: sent.Poll.Question.Text, endsAt: time.Now().Add(time.Duration(sent.Poll.Duration) * time.Hour)}
			for _, answer := range sent.Poll.Answers {
				message.poll.answers = append(message.poll.answers, answer.Media.Text)
			}
			d.polls = append(d.polls, message.poll)
			name = message.poll.question
		}
		channel.messages = append(channel.messages, message)
		if id == "logs" {
			for _, embed := range sent.Embeds {
				if strings.HasPrefix(embed.Description, "✅ **The week started**") {
					d.weekLog = append(d.weekLog, embed.Description)
					continue
				}
				d.adminLog = append(d.adminLog, embed.Title+" "+embed.Description)
				d.colors = append(d.colors, embed.Color)
				d.adminCards = append(d.adminCards, embed)
			}
		} else {
			d.made = append(d.made, name)
		}
		return http.StatusOK, asJSON(message.json())
	}
	i := slices.IndexFunc(channel.messages, func(m *fakeMessage) bool { return m.id == rest[1] })
	if i < 0 {
		return http.StatusNotFound, unknownMessage
	}
	message := channel.messages[i]
	switch {
	case rest[0] == "polls":
		if message.poll.endsAt.After(time.Now()) {
			message.poll.endsAt, message.poll.ended = time.Now(), true
		}
	case len(rest) > 2: // reactions
		message.reactions++
		if r.Method == http.MethodDelete {
			message.reactions = 0
			message.party = message.party && len(rest) > 3 // only one reaction
		}
	case r.Method == http.MethodDelete:
		channel.messages = slices.Delete(channel.messages, i, i+1)
		return http.StatusNoContent, ""
	case r.Method == http.MethodPatch:
		message.content, message.embeds = sent.Content, sent.Embeds
		message.setButtons(sent.Components)
	}
	return http.StatusOK, asJSON(message.json())
}

// setButtons changes nothing without rows, as Discord does.
func (m *fakeMessage) setButtons(rows *[]sentRow) {
	if rows == nil {
		return
	}
	m.button, m.buttons = "", nil
	for _, row := range *rows {
		for _, button := range row.Components {
			m.buttons = append(m.buttons, fmt.Sprintf("%s (%s, style %d)", button.Label, button.CustomID, button.Style))
		}
		m.button, m.label = row.Components[0].CustomID, row.Components[0].Label
	}
}

// isVisibleTo reports whether someone without roles has View Channel.
func (c *fakeChannel) isVisibleTo(userID string) bool {
	visible := true
	for _, id := range []string{"g1", userID} {
		for _, o := range c.PermissionOverwrites {
			if o.ID == id && (o.Allow|o.Deny)&discordgo.PermissionViewChannel != 0 {
				visible = o.Allow&discordgo.PermissionViewChannel != 0
			}
		}
	}
	return visible
}

func (d *fakeDiscord) delete(channelID string) {
	d.channels = slices.DeleteFunc(d.channels, func(c *fakeChannel) bool { return c.ID == channelID })
	for _, channel := range d.channels {
		if channel.ParentID == channelID {
			channel.ParentID = ""
		}
	}
}

func (d *fakeDiscord) announceResults() {
	for _, channel := range d.channels {
		for _, message := range channel.messages {
			if message.poll != nil && !message.poll.announced && message.poll.isFinal() {
				message.poll.announced = true
				channel.messages = append(channel.messages, &fakeMessage{id: d.newID(), author: "bot", kind: messageTypePollResult, resultOf: message.id})
			}
		}
	}
}

func (p *fakePoll) isFinal() bool { return !time.Now().Before(p.endsAt.Add(resultsDelay)) }

func (m *fakeMessage) json() map[string]any {
	out := map[string]any{"id": m.id, "type": m.kind, "content": m.content, "embeds": m.embeds, "author": map[string]string{"id": m.author}}
	if m.button != "" {
		out["components"] = []any{map[string]any{"type": 1, "components": []any{map[string]any{"type": 2, "style": 3, "label": m.label, "custom_id": m.button}}}}
	}
	if m.container != "" {
		out["components"] = []any{map[string]any{"type": 17, "accent_color": m.color, "components": []any{map[string]any{"type": 10, "content": m.container}}}}
	}
	var reactions []*discordgo.MessageReactions
	for _, emoji := range []string{"✅", "❌"}[:min(m.reactions, 2)] {
		reactions = append(reactions, &discordgo.MessageReactions{Count: 1, Me: true, Emoji: &discordgo.Emoji{Name: emoji}})
	}
	if m.party {
		reactions = append(reactions, &discordgo.MessageReactions{Count: 1, Emoji: &discordgo.Emoji{Name: "🎉"}})
	}
	out["reactions"] = reactions
	if m.resultOf != "" {
		out["message_reference"] = map[string]string{"message_id": m.resultOf}
	}
	if m.poll == nil {
		return out
	}
	poll := discordgo.Poll{Question: discordgo.PollMedia{Text: m.poll.question}, Expiry: &m.poll.endsAt, Results: &discordgo.PollResults{Finalized: m.poll.isFinal()}}
	for i, text := range m.poll.answers {
		poll.Answers = append(poll.Answers, discordgo.PollAnswer{AnswerID: i + 1, Media: &discordgo.PollMedia{Text: text}})
		for start, n := range m.poll.votes {
			if strings.HasPrefix(text, start) {
				poll.Results.AnswerCounts = append(poll.Results.AnswerCounts, &discordgo.PollAnswerCount{ID: i + 1, Count: n})
			}
		}
	}
	out["poll"] = poll
	return out
}

func asJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// messages returns copies of the messages in a channel, oldest first.
func (d *fakeDiscord) messages(t *testing.T, channelName string) []fakeMessage {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	channel := d.channelNamed(channelName)
	if channel == nil {
		t.Fatalf("no channel #%s", channelName)
	}
	var out []fakeMessage
	for _, message := range channel.messages {
		out = append(out, *message)
	}
	return out
}

// weeklyPost returns the last weekly post.
func (d *fakeDiscord) weeklyPost(t *testing.T) fakeMessage {
	t.Helper()
	for _, message := range slices.Backward(d.messages(t, eventsName)) {
		if message.poll == nil && message.resultOf == "" && message.container == "" {
			return message
		}
	}
	t.Fatal("no weekly post")
	return fakeMessage{}
}

// takeAdminLog returns the messages in the log channel since the last call.
func (d *fakeDiscord) takeAdminLog() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	taken := d.adminLog
	d.adminLog, d.colors, d.adminCards = nil, nil, nil
	return taken
}

// setFail changes fail while the bot runs.
func (d *fakeDiscord) setFail(fail func(method, path, name string) (int, string)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fail = fail
}
