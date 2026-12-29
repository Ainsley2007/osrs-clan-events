package discord

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/ranks"

	"github.com/bwmarrin/discordgo"
)

// keepRoles makes sure that the guild has the ten roles, and changes what is new
// in the list of ranks. It returns the role IDs by the number of the rank. It
// goes on after a refusal of Discord, and stops with err after another problem.
func (k *rankKeeper) keepRoles(ctx context.Context, guildID string) (roles map[int]string, refusals []error, err error) {
	guild, err := k.guild(ctx, guildID)
	if err != nil {
		return nil, nil, err
	}
	saved, err := k.store.RankRoles(ctx, guildID)
	if err != nil {
		return nil, nil, fmt.Errorf("load the rank roles: %w", err)
	}

	made := false
	for number := len(ranks.All); number >= 1; number-- { // Discord puts a new role at the bottom
		if saved[number] == nil {
			saved[number] = &database.RankRole{GuildID: guildID, Rank: number}
		}
		if hasRole(guild.Roles, saved[number].RoleID) {
			continue
		}
		if err := k.makeRole(ctx, guild.Roles, saved, saved[number]); err != nil {
			if !isRefused(err) {
				return nil, refusals, err
			}
			refusals = append(refusals, err)
			break
		}
		made = true
	}
	if made {
		k.change(guildID, func(tasks *rankTasks) { tasks.all = true })
		if guild, err = k.guild(ctx, guildID); err != nil {
			return nil, refusals, err
		}
	}
	maps.DeleteFunc(saved, func(_ int, role *database.RankRole) bool { return !hasRole(guild.Roles, role.RoleID) })
	if len(saved) < len(ranks.All) && len(refusals) == 0 {
		return nil, nil, errors.New("a role was deleted while the bot made the others")
	}

	for _, step := range []func(context.Context, *discordgo.Guild, map[int]*database.RankRole) error{k.placeRoles, k.renameRoles, k.setIcons} {
		if err := step(ctx, guild, saved); isRefused(err) && !hasCode(err, discordgo.ErrCodeUnknownRole) {
			refusals = append(refusals, err)
		} else if err != nil {
			return nil, refusals, err
		}
	}
	roles = make(map[int]string)
	for number, role := range saved {
		roles[number] = role.RoleID
	}
	return roles, refusals, nil
}

func (k *rankKeeper) guild(ctx context.Context, guildID string) (*discordgo.Guild, error) {
	var guild *discordgo.Guild
	err := patiently(ctx, func() (err error) {
		guild, err = k.api.guildForRanks(ctx, guildID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("load the server: %w", err)
	}
	if len(guild.Roles) == 0 { // every server has @everyone
		return nil, errors.New("load the server: Discord did not send its roles")
	}
	return guild, nil
}

func hasRole(existing []*discordgo.Role, roleID string) bool {
	return slices.ContainsFunc(existing, func(r *discordgo.Role) bool { return r.ID == roleID })
}

// saveRole also works when ctx has timed out: what was done on Discord must not be
// forgotten.
func (k *rankKeeper) saveRole(ctx context.Context, role *database.RankRole) error {
	if err := k.store.SaveRankRole(context.WithoutCancel(ctx), role); err != nil {
		return fmt.Errorf("save the role %s: %w", role.Name, err)
	}
	return nil
}

// makeRole makes the role of a rank and saves its ID, unless an earlier attempt
// made it without the bot knowing.
func (k *rankKeeper) makeRole(ctx context.Context, existing []*discordgo.Role, saved map[int]*database.RankRole, role *database.RankRole) error {
	if role.RoleID == "" {
		if found := findUnsavedRole(existing, saved, role); found != nil {
			log.Printf("[Guild %s] Found the role %s from an earlier attempt: %s", role.GuildID, role.Name, found.ID)
			role.RoleID, role.TriedAfter, role.TriedUntil = found.ID, "", ""
			return k.saveRole(ctx, role)
		}
	}
	*role = database.RankRole{
		GuildID:    role.GuildID,
		Rank:       role.Rank,
		Name:       ranks.Get(role.Rank).Name,
		TriedAfter: slices.MaxFunc(existing, func(a, b *discordgo.Role) int { return compareIDs(a.ID, b.ID) }).ID,
		TriedUntil: snowflake(rankTimeout + time.Minute),
	}
	if err := k.saveRole(ctx, role); err != nil {
		return err
	}
	var made *discordgo.Role
	err := patiently(ctx, func() (err error) {
		made, err = k.api.createRole(ctx, role.GuildID, discordgo.RoleParams{
			Name:        role.Name,
			Permissions: ptr(int64(0)), // without it the role gets the rights of @everyone
			Color:       ptr(0),
			Hoist:       ptr(false),
			Mentionable: ptr(false),
		})
		return err
	})
	if err != nil {
		if isRefused(err) {
			role.TriedAfter, role.TriedUntil = "", ""
			err = errors.Join(err, k.saveRole(ctx, role))
		}
		return fmt.Errorf("make the role %s: %w", role.Name, err)
	}
	log.Printf("[Guild %s] Made the role %s: %s", role.GuildID, role.Name, made.ID)
	role.RoleID, role.TriedAfter, role.TriedUntil = made.ID, "", ""
	return k.saveRole(ctx, role)
}

// findUnsavedRole looks for the role from an attempt whose answer got lost, or
// returns nil. An admin can make a role with the same name, so it must also be
// from the time of the attempt and look as the bot made it.
func findUnsavedRole(existing []*discordgo.Role, saved map[int]*database.RankRole, role *database.RankRole) *discordgo.Role {
	if role.TriedAfter == "" {
		return nil
	}
	for _, r := range existing {
		isSaved := false
		for _, other := range saved {
			isSaved = isSaved || other.RoleID == r.ID
		}
		if !isSaved && r.Name == role.Name && compareIDs(r.ID, role.TriedAfter) > 0 && compareIDs(r.ID, role.TriedUntil) < 0 &&
			r.Permissions == 0 && r.Color == 0 && !r.Hoist && !r.Mentionable && !r.Managed {
			return r
		}
	}
	return nil
}

// placeRoles puts new roles in their place, once. After that the order is up to
// the admins.
func (k *rankKeeper) placeRoles(ctx context.Context, guild *discordgo.Guild, saved map[int]*database.RankRole) error {
	var unplaced []*database.RankRole
	for _, role := range saved {
		if !role.Placed {
			unplaced = append(unplaced, role)
		}
	}
	if len(unplaced) == 0 {
		return nil
	}
	if positions := newPositions(guild.Roles, saved); len(positions) > 0 {
		if err := patiently(ctx, func() error { return k.api.orderRoles(ctx, guild.ID, positions) }); err != nil {
			return fmt.Errorf("order the rank roles: %w", err)
		}
	}
	for _, role := range unplaced {
		role.Placed = true
		if err := k.saveRole(ctx, role); err != nil {
			return err
		}
	}
	return nil
}

// newPositions returns the positions that must change to put each role that is
// not placed yet next to the rank above or below it. The other roles keep their
// order.
func newPositions(existing []*discordgo.Role, saved map[int]*database.RankRole) []rolePosition {
	before := slices.Clone(existing)
	slices.SortFunc(before, func(a, b *discordgo.Role) int { // from the bottom, which is @everyone
		return cmp.Or(cmp.Compare(a.Position, b.Position), compareIDs(b.ID, a.ID))
	})
	after := slices.DeleteFunc(slices.Clone(before), func(r *discordgo.Role) bool {
		return slices.ContainsFunc(slices.Collect(maps.Values(saved)), func(role *database.RankRole) bool { return role.RoleID == r.ID && !role.Placed })
	})
	place := func(number int) int { // -1 if it has none yet
		return slices.IndexFunc(after, func(r *discordgo.Role) bool { return saved[number] != nil && saved[number].RoleID == r.ID })
	}
	for number := len(ranks.All); number >= 1; number-- {
		if saved[number] == nil || saved[number].Placed {
			continue
		}
		at := min(1, len(after)) // just above @everyone
		for lower := number - 1; lower >= 1; lower-- {
			if i := place(lower); i >= 0 {
				at = i + 1
				break
			}
		}
		for higher := number + 1; higher <= len(ranks.All); higher++ {
			if i := place(higher); i >= 0 {
				at = i
				break
			}
		}
		i := slices.IndexFunc(before, func(r *discordgo.Role) bool { return r.ID == saved[number].RoleID })
		after = slices.Insert(after, at, before[i])
	}
	if slices.Equal(before, after) {
		return nil
	}
	var changes []rolePosition
	last := -1
	for i, role := range after {
		position := max(before[i].Position, last+1)
		if role.Position != position {
			changes = append(changes, rolePosition{ID: role.ID, Position: position})
		}
		last = position
	}
	return changes
}

// renameRoles changes the roles of ranks that have a new name in the list. A
// refusal for one role does not stop the others.
func (k *rankKeeper) renameRoles(ctx context.Context, guild *discordgo.Guild, saved map[int]*database.RankRole) error {
	var refusals []error
	for number, role := range saved {
		name := ranks.Get(number).Name
		if role.Name == name {
			continue
		}
		if err := patiently(ctx, func() error {
			return k.api.editRole(ctx, guild.ID, role.RoleID, discordgo.RoleParams{Name: name})
		}); err != nil {
			err = fmt.Errorf("rename the role %s to %s: %w", role.Name, name, err)
			if !isRefused(err) {
				return err
			}
			refusals = append(refusals, err)
			continue
		}
		log.Printf("[Guild %s] Renamed the role %s to %s", guild.ID, role.Name, name)
		role.Name = name
		if err := k.saveRole(ctx, role); err != nil {
			return err
		}
	}
	return errors.Join(refusals...)
}

// setIcons gives the roles the pictures of the list, if the server has enough
// boosts for that.
func (k *rankKeeper) setIcons(ctx context.Context, guild *discordgo.Guild, saved map[int]*database.RankRole) error {
	var refusals []error
	problem := ""
	defer func() {
		if k.problems.changed(guild.ID, "log/rank icons", problem) && problem != "" {
			log.Printf("[Guild %s] The rank roles have no icon: %s", guild.ID, problem)
		}
	}()
	for number, role := range saved {
		pictureID, err := ranks.Get(number).PictureID()
		if err != nil {
			return err
		}
		if role.PictureID == pictureID {
			continue
		}
		if !slices.Contains(guild.Features, discordgo.GuildFeatureRoleIcons) {
			problem = "the server needs more boosts"
			return nil
		}
		png, err := ranks.Get(number).PNG()
		if err != nil {
			return err
		}
		err = patiently(ctx, func() error {
			return k.api.editRole(ctx, guild.ID, role.RoleID, discordgo.RoleParams{Icon: ptr("data:image/png;base64," + base64.StdEncoding.EncodeToString(png))})
		})
		if err != nil {
			err = fmt.Errorf("set the icon of the role %s: %w", role.Name, err)
			switch {
			case hasCode(err, discordgo.ErrCodeMissingPermissions):
				refusals = append(refusals, err)
			case isRefused(err) && !hasCode(err, discordgo.ErrCodeUnknownRole):
				problem = err.Error() // the role also works without it
			default:
				return err
			}
			continue
		}
		role.PictureID = pictureID
		if err := k.saveRole(ctx, role); err != nil {
			return err
		}
	}
	return errors.Join(refusals...)
}
