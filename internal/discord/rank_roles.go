package discord

import (
	"context"
	"crypto/rand"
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
	for number := len(ranks.All); number >= 1; number-- { // Discord puts a new role at the bottom; the order is up to the admins
		if saved[number] == nil {
			saved[number] = &database.RankRole{GuildID: guildID, Rank: number}
		}
		if hasRole(guild.Roles, saved[number].RoleID) {
			continue
		}
		if err := k.makeRole(ctx, guild.Roles, saved[number]); err != nil {
			if !isRefused(err) {
				return nil, refusals, err
			}
			refusals = append(refusals, err)
			break
		}
		made = true
	}
	if made {
		k.change(guildID, func(tasks *rankTasks) { tasks.everyone, tasks.signedUp = time.Time{}, true })
		if guild, err = k.guild(ctx, guildID); err != nil {
			return nil, refusals, err
		}
	}
	maps.DeleteFunc(saved, func(_ int, role *database.RankRole) bool { return !hasRole(guild.Roles, role.RoleID) })
	if len(saved) < len(ranks.All) && len(refusals) == 0 {
		return nil, nil, errors.New("a role was deleted while the bot made the others")
	}

	for _, step := range []func(context.Context, *discordgo.Guild, map[int]*database.RankRole) error{k.renameRoles, k.groupRoles, k.setColors, k.setIcons} {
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
// made it without the bot knowing. An admin can make a role with the name of a
// rank, so the role first gets a name that only the bot knows, and renameRoles
// gives it the real one.
func (k *rankKeeper) makeRole(ctx context.Context, existing []*discordgo.Role, role *database.RankRole) error {
	rank := ranks.Get(role.Rank)
	if role.RoleID != "" || role.Name == "" { // there is no earlier attempt
		*role = database.RankRole{GuildID: role.GuildID, Rank: role.Rank, Name: "Rank role " + rand.Text()}
		if err := k.saveRole(ctx, role); err != nil {
			return err
		}
	}
	if i := slices.IndexFunc(existing, func(r *discordgo.Role) bool { return r.Name == role.Name }); i >= 0 {
		role.RoleID = existing[i].ID
		log.Printf("[Guild %s] Found the role for %s from an earlier attempt: %s", role.GuildID, rank.Name, role.RoleID)
		return k.saveRole(ctx, role)
	}
	var made *discordgo.Role
	err := patiently(ctx, func() (err error) {
		made, err = k.api.createRole(ctx, role.GuildID, discordgo.RoleParams{
			Name:        role.Name,
			Permissions: ptr(int64(0)), // without it the role gets the rights of @everyone
			Color:       ptr(rank.Color),
			Hoist:       ptr(true), // a group in the member list
			Mentionable: ptr(false),
		})
		return err
	})
	if err != nil {
		return fmt.Errorf("make the role %s: %w", rank.Name, err)
	}
	log.Printf("[Guild %s] Made the role for %s: %s", role.GuildID, rank.Name, made.ID)
	role.RoleID, role.Color = made.ID, rank.Color
	return k.saveRole(ctx, role)
}

// renameRoles changes the roles that do not have the name of the list yet: new
// ones, and those of ranks with a new name. A refusal for one role does not stop
// the others.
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
			err = fmt.Errorf("set the name of the role %s: %w", name, err)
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

// groupRoles makes the member list show the members of every rank role
// separately. A refusal for one role does not stop the others.
func (k *rankKeeper) groupRoles(ctx context.Context, guild *discordgo.Guild, saved map[int]*database.RankRole) error {
	var refusals []error
	for number, role := range saved {
		if slices.ContainsFunc(guild.Roles, func(r *discordgo.Role) bool { return r.ID == role.RoleID && r.Hoist }) {
			continue
		}
		if err := patiently(ctx, func() error {
			return k.api.editRole(ctx, guild.ID, role.RoleID, discordgo.RoleParams{Hoist: ptr(true)})
		}); err != nil {
			err = fmt.Errorf("show the role %s separately in the member list: %w", ranks.Get(number).Name, err)
			if !isRefused(err) {
				return err
			}
			refusals = append(refusals, err)
		}
	}
	return errors.Join(refusals...)
}

// setColors changes the roles that did not get the color of the list yet. It does
// not look at the color on Discord, so one that an admin picked stays. A refusal
// for one role does not stop the others.
func (k *rankKeeper) setColors(ctx context.Context, guild *discordgo.Guild, saved map[int]*database.RankRole) error {
	var refusals []error
	for number, role := range saved {
		rank := ranks.Get(number)
		if role.Color == rank.Color {
			continue
		}
		if err := patiently(ctx, func() error {
			return k.api.editRole(ctx, guild.ID, role.RoleID, discordgo.RoleParams{Color: &rank.Color})
		}); err != nil {
			err = fmt.Errorf("set the color of the role %s: %w", rank.Name, err)
			if !isRefused(err) {
				return err
			}
			refusals = append(refusals, err)
			continue
		}
		log.Printf("[Guild %s] Gave the role %s the color #%06X", guild.ID, rank.Name, rank.Color)
		role.Color = rank.Color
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
			err = fmt.Errorf("set the icon of the role %s: %w", ranks.Get(number).Name, err)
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
