package discord

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing/fstest"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/ranks"
)

const (
	unknownMember = `{"message":"Unknown Member","code":10007}`
	unknownRole   = `{"message":"Unknown Role","code":10011}`
	tooManyRoles  = `{"message":"Maximum number of server roles reached (250)","code":30005}`
)

// The tests have a list of ranks of their own, so that a change in the real one
// never breaks them.
func init() {
	ranks.All = []ranks.Rank{
		{Name: "Sapphire", Points: 0, Picture: "1.png", Color: 0x1E55E8},
		{Name: "Emerald", Points: 12_500, Picture: "2.png", Color: 0x17E74E},
		{Name: "Ruby", Points: 37_500, Picture: "3.png", Color: 0xE42C08},
		{Name: "Diamond", Points: 75_000, Picture: "4.png", Color: 0x9EE7FF},
		{Name: "Dragonstone", Points: 125_000, Picture: "5.png", Color: 0x9A01F4},
		{Name: "Onyx", Points: 262_500, Picture: "6.png", Color: 0x5E5E5E},
		{Name: "Zenyte", Points: 450_000, Picture: "7.png", Color: 0xE47A1A},
		{Name: "Hero", Points: 687_500, Picture: "8.png", Color: 0x7F09DC},
		{Name: "Legend", Points: 975_000, Picture: "9.png", Color: 0xC2CFA5},
		{Name: "Myth", Points: 1_312_500, Picture: "10.png", Color: 0x1078C1},
	}
	pictures := fstest.MapFS{}
	for i, rank := range ranks.All {
		img := image.NewGray(image.Rect(0, 0, 64, 64))
		img.Pix[i] = 0xFF // no two pictures are the same
		var data bytes.Buffer
		if err := png.Encode(&data, img); err != nil {
			panic(err)
		}
		pictures["pictures/"+rank.Picture] = &fstest.MapFile{Data: data.Bytes()}
	}
	ranks.Pictures = pictures
}

// fakeReplyData is the answer to a command or a button.
type fakeReplyData struct {
	Content    string
	Embeds     []*discordgo.MessageEmbed
	Flags      discordgo.MessageFlags
	Components []sentRow
}

// splitFile takes a multipart request apart.
func splitFile(r *http.Request, body []byte) (payload, file []byte) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || params["boundary"] == "" {
		return body, nil
	}
	form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(1 << 20)
	if err != nil {
		panic(err)
	}
	for _, headers := range form.File {
		opened, err := headers[0].Open()
		if err != nil {
			panic(err)
		}
		if file, err = io.ReadAll(opened); err != nil {
			panic(err)
		}
	}
	return []byte(form.Value["payload_json"][0]), file
}

// checkPicture refuses a card with a picture that is not sent along.
func checkPicture(cards []*discordgo.MessageEmbed, file []byte) (int, string) {
	for _, card := range cards {
		if card.Thumbnail != nil && strings.HasPrefix(card.Thumbnail.URL, "attachment://") && len(file) == 0 {
			return http.StatusBadRequest, `{"message":"Invalid Form Body","code":50035}`
		}
	}
	return 0, ""
}

// updateClicked changes the message with the button that was clicked, but only
// what the bot sent.
func (d *fakeDiscord) updateClicked(messageID string, body []byte) {
	var sent struct {
		Type int
		Data struct {
			Content    *string
			Components *[]any
			Embeds     *[]*discordgo.MessageEmbed
		}
	}
	_ = json.Unmarshal(body, &sent)
	for _, channel := range d.channels {
		for _, message := range channel.messages {
			if message.id != messageID || sent.Type != 7 {
				continue
			}
			if sent.Data.Content != nil {
				message.content = *sent.Data.Content
			}
			if sent.Data.Components != nil {
				message.button = ""
			}
			if sent.Data.Embeds != nil {
				message.embeds = *sent.Data.Embeds
			}
		}
	}
}

func (d *fakeDiscord) guildJSON() string {
	guild := map[string]any{"id": "g1", "owner_id": "owner", "features": []string{}}
	if d.hasIcons {
		guild["features"] = []string{"ROLE_ICONS"}
	}
	guild["roles"] = append([]*discordgo.Role{{ID: "1", Name: "@everyone", Permissions: 1024}}, d.roles...)
	return asJSON(guild)
}

// addRole makes a role that the bot did not make itself.
func (d *fakeDiscord) addRole(name string) *discordgo.Role {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newRole(name)
}

func (d *fakeDiscord) newRole(name string) *discordgo.Role {
	role := &discordgo.Role{ID: d.newID(), Name: name, Position: 1}
	for _, other := range d.roles {
		other.Position++
	}
	d.roles = append(d.roles, role)
	return role
}

func (d *fakeDiscord) role(id string) *discordgo.Role {
	if i := slices.IndexFunc(d.roles, func(r *discordgo.Role) bool { return r.ID == id }); i >= 0 {
		return d.roles[i]
	}
	return nil
}

// deleteRole does what an admin does in the server settings.
func (d *fakeDiscord) deleteRole(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.roles = slices.DeleteFunc(d.roles, func(r *discordgo.Role) bool { return r.ID == id })
	for user, roles := range d.members {
		d.members[user] = slices.DeleteFunc(roles, func(role string) bool { return role == id })
	}
}

// roleNames lists the roles from the top.
func (d *fakeDiscord) roleNames() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	sorted := slices.Clone(d.roles)
	slices.SortFunc(sorted, func(a, b *discordgo.Role) int {
		return cmp.Or(cmp.Compare(b.Position, a.Position), compareIDs(a.ID, b.ID))
	})
	var names []string
	for _, role := range sorted {
		names = append(names, role.Name)
	}
	return names
}

// rolesOf returns the names of a member's roles.
func (d *fakeDiscord) rolesOf(user string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var names []string
	for _, id := range d.members[user] {
		names = append(names, d.role(id).Name)
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

func (d *fakeDiscord) takeRoleChanges() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	taken := d.roleChanges
	d.roleChanges = nil
	return taken
}

func (d *fakeDiscord) user(id string) *discordgo.User {
	return &discordgo.User{ID: id, Username: cmp.Or(d.names[id], id), Avatar: d.avatars[id]}
}

// clicker is who uses a button or a command, as Discord sends them along.
func (d *fakeDiscord) clicker(id string) *discordgo.Member {
	member := &discordgo.Member{User: d.user(id)}
	if d.admins[id] {
		member.Permissions = discordgo.PermissionAdministrator
	}
	return member
}

func (d *fakeDiscord) memberJSON(id string) map[string]any {
	kind := d.people[id]
	return map[string]any{
		"user":  map[string]any{"id": id, "username": d.user(id).Username, "avatar": d.avatars[id], "bot": kind == "bot"},
		"roles": append([]string{}, d.members[id]...), "pending": kind == "pending",
	}
}

// answerMembers returns a page of the list of members, by ID.
func (d *fakeDiscord) answerMembers(query url.Values) (int, string) {
	d.listed++
	if d.noList {
		return http.StatusForbidden, missingAccess
	}
	limit, err := strconv.Atoi(query.Get("limit"))
	if err != nil || limit < 1 || limit > 1000 {
		return http.StatusBadRequest, `{"message":"Invalid Form Body","code":50035}`
	}
	var ids []string
	for id := range d.people {
		if !d.gone[id] && (query.Get("after") == "0" || compareIDs(id, query.Get("after")) > 0) {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, compareIDs)
	page := []map[string]any{}
	for _, id := range ids[:min(limit, len(ids))] {
		page = append(page, d.memberJSON(id))
	}
	return http.StatusOK, asJSON(page)
}

// join lets people come into the server; kind is "", "bot" or "pending".
func (d *fakeDiscord) join(kind string, users ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, user := range users {
		d.people[user] = kind
	}
}

// leave lets someone leave the server, and comeBack lets them return.
func (d *fakeDiscord) leave(user string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gone[user] = true
	d.members[user] = nil
}

func (d *fakeDiscord) comeBack(user string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gone[user] = false
}

func (d *fakeDiscord) answerMember(method string, parts []string) (int, string) {
	user := parts[0]
	if d.gone[user] || strings.HasPrefix(user, "test:") {
		d.roleChanges = append(d.roleChanges, "asked "+user)
		return http.StatusNotFound, unknownMember
	}
	if len(parts) == 1 {
		return http.StatusOK, asJSON(d.memberJSON(user))
	}
	role := d.role(parts[2])
	if role == nil {
		return http.StatusNotFound, unknownRole
	}
	d.members[user] = slices.DeleteFunc(d.members[user], func(id string) bool { return id == role.ID })
	sign := "-"
	if method == http.MethodPut {
		sign = "+"
		d.members[user] = append(d.members[user], role.ID)
	}
	d.roleChanges = append(d.roleChanges, sign+role.Name+" "+user)
	return http.StatusNoContent, ""
}

func (d *fakeDiscord) answerRoles(method string, parts []string, body []byte) (int, string) {
	if len(parts) == 0 && method == http.MethodPatch {
		d.roleChanges = append(d.roleChanges, "order") // the bot must never do this
		return http.StatusForbidden, missingPermissions
	}
	var sent struct {
		Name        *string
		Icon        *string
		Permissions *string
		Color       *int
		Hoist       *bool
		Mentionable *bool
	}
	_ = json.Unmarshal(body, &sent)
	var role *discordgo.Role
	if method == http.MethodPost {
		role = d.newRole(*sent.Name)
		role.Permissions = 1024 // of @everyone
		d.roleChanges = append(d.roleChanges, "make a role")
	} else if role = d.role(parts[0]); role == nil {
		return http.StatusNotFound, unknownRole
	}
	if sent.Name != nil && *sent.Name != role.Name {
		role.Name = *sent.Name
		d.roleChanges = append(d.roleChanges, "name "+role.Name)
	}
	if sent.Icon != nil {
		if !d.hasIcons {
			return http.StatusBadRequest, `{"message":"This server needs more boosts to perform this action","code":50101}`
		}
		d.roleChanges = append(d.roleChanges, "icon "+role.Name)
		d.roleIcons[role.ID] = *sent.Icon
	}
	if sent.Permissions != nil {
		_, _ = fmt.Sscan(*sent.Permissions, &role.Permissions)
	}
	if sent.Color != nil {
		role.Color = *sent.Color
		if method == http.MethodPatch {
			d.roleChanges = append(d.roleChanges, "color "+role.Name)
		}
	}
	if sent.Hoist != nil {
		role.Hoist = *sent.Hoist
		if method == http.MethodPatch {
			d.roleChanges = append(d.roleChanges, "group "+role.Name)
		}
	}
	if sent.Mentionable != nil {
		role.Mentionable = *sent.Mentionable
	}
	return http.StatusOK, asJSON(role)
}
