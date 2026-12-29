package discord

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
)

const (
	unknownMember = `{"message":"Unknown Member","code":10007}`
	unknownRole   = `{"message":"Unknown Role","code":10011}`
	tooManyRoles  = `{"message":"Maximum number of server roles reached (250)","code":30005}`
)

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
	if d.newRolesOnTop {
		role.Position = len(d.roles) + 1
	} else {
		for _, other := range d.roles {
			other.Position++
		}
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

func (d *fakeDiscord) answerMember(method string, parts []string) (int, string) {
	user := parts[0]
	if d.gone[user] || strings.HasPrefix(user, "test:") {
		d.roleChanges = append(d.roleChanges, "asked "+user)
		return http.StatusNotFound, unknownMember
	}
	if len(parts) == 1 {
		return http.StatusOK, asJSON(map[string]any{"user": map[string]string{"id": user}, "roles": append([]string{}, d.members[user]...)})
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
		var positions []rolePosition
		_ = json.Unmarshal(body, &positions)
		for _, p := range positions {
			d.role(p.ID).Position = p.Position
		}
		d.roleChanges = append(d.roleChanges, "order")
		return http.StatusOK, `[]`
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
		d.roleChanges = append(d.roleChanges, "make "+role.Name)
	} else if role = d.role(parts[0]); role == nil {
		return http.StatusNotFound, unknownRole
	}
	if sent.Name != nil && *sent.Name != role.Name {
		d.roleChanges = append(d.roleChanges, "rename "+role.Name)
		role.Name = *sent.Name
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
	}
	if sent.Hoist != nil {
		role.Hoist = *sent.Hoist
	}
	if sent.Mentionable != nil {
		role.Mentionable = *sent.Mentionable
	}
	return http.StatusOK, asJSON(role)
}
