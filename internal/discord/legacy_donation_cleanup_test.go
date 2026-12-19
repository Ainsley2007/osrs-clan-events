package discord

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"
)

type fakeLegacyDonationStore struct {
	channels []database.LegacyDonationChannel
	listErr  error
	dropped  int
}

func (f *fakeLegacyDonationStore) LegacyDonationChannels(context.Context) ([]database.LegacyDonationChannel, error) {
	return f.channels, f.listErr
}

func (f *fakeLegacyDonationStore) DropLegacyDonationData(context.Context) error {
	f.dropped++
	f.channels = nil
	return nil
}

type fakeChannelRemover struct {
	channels  map[string]*discordgo.Channel
	lookupErr map[string]error
	deleteErr map[string]error
	deleted   []string
}

func (f *fakeChannelRemover) Channel(id string, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	if err := f.lookupErr[id]; err != nil {
		return nil, err
	}
	if ch, ok := f.channels[id]; ok {
		return ch, nil
	}
	return nil, restErr(http.StatusNotFound, discordgo.ErrCodeUnknownChannel)
}

func (f *fakeChannelRemover) ChannelDelete(id string, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	if err := f.deleteErr[id]; err != nil {
		return nil, err
	}
	if _, ok := f.channels[id]; !ok {
		return nil, restErr(http.StatusNotFound, discordgo.ErrCodeUnknownChannel)
	}
	f.deleted = append(f.deleted, id)
	return f.channels[id], nil
}

func restErr(status, code int) error {
	return &discordgo.RESTError{
		Response: &http.Response{StatusCode: status},
		Message:  &discordgo.APIErrorMessage{Code: code, Message: "error"},
	}
}

func TestRemoveLegacyDonationChannels(t *testing.T) {
	store := &fakeLegacyDonationStore{channels: []database.LegacyDonationChannel{
		{GuildID: "g1", ChannelID: "ok"},          // deleted
		{GuildID: "g2", ChannelID: "gone"},        // already deleted by hand
		{GuildID: "g3", ChannelID: "forbidden"},   // bot lacks Manage Channels
		{GuildID: "left", ChannelID: "elsewhere"}, // bot left the guild
		{GuildID: "g5", ChannelID: "other-guild"}, // channel ID points into another guild
		{GuildID: "g6", ChannelID: "lookup-fails"},
	}}
	dg := &fakeChannelRemover{
		channels: map[string]*discordgo.Channel{
			"ok":           {ID: "ok", GuildID: "g1", Name: "clan-fund"},
			"forbidden":    {ID: "forbidden", GuildID: "g3", Name: "donations"},
			"elsewhere":    {ID: "elsewhere", GuildID: "left", Name: "donations"},
			"other-guild":  {ID: "other-guild", GuildID: "g9", Name: "general"},
			"lookup-fails": {ID: "lookup-fails", GuildID: "g6", Name: "fund"},
		},
		lookupErr: map[string]error{"lookup-fails": errors.New("timeout")},
		deleteErr: map[string]error{"forbidden": restErr(http.StatusForbidden, discordgo.ErrCodeMissingPermissions)},
	}
	inGuild := func(id string) bool { return id != "left" }

	removeLegacyDonationChannels(t.Context(), store, dg, inGuild)

	if diff := cmp.Diff([]string{"ok", "lookup-fails"}, dg.deleted); diff != "" {
		t.Errorf("deleted channels mismatch (-want +got):\n%s", diff)
	}
	if store.dropped != 1 {
		t.Errorf("DropLegacyDonationData called %d times, want 1 even after a failed deletion", store.dropped)
	}

	// A second run (e.g. after a restart) finds nothing left to delete.
	dg.deleted = nil
	removeLegacyDonationChannels(t.Context(), store, dg, inGuild)
	if len(dg.deleted) != 0 {
		t.Errorf("second run deleted %v, want nothing", dg.deleted)
	}
}

func TestRemoveLegacyDonationChannels_ListErrorKeepsData(t *testing.T) {
	store := &fakeLegacyDonationStore{listErr: errors.New("db locked")}
	dg := &fakeChannelRemover{}

	removeLegacyDonationChannels(t.Context(), store, dg, func(string) bool { return true })

	if store.dropped != 0 {
		t.Error("DropLegacyDonationData ran although the channels could not be listed")
	}
}

func TestIsUnknownChannelErr(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain", errors.New("boom"), false},
		{"unknown channel code", &discordgo.RESTError{Message: &discordgo.APIErrorMessage{Code: discordgo.ErrCodeUnknownChannel}}, true},
		{"404 status", &discordgo.RESTError{Response: &http.Response{StatusCode: http.StatusNotFound}}, true},
		{"403", restErr(http.StatusForbidden, discordgo.ErrCodeMissingPermissions), false},
	}
	for _, tt := range tests {
		if got := isUnknownChannelErr(tt.err); got != tt.want {
			t.Errorf("%s: isUnknownChannelErr() = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// The Discord cleanup works against the real store on a fresh database:
// nothing to delete, nothing to drop, no errors.
func TestRemoveLegacyDonationChannels_FreshStore(t *testing.T) {
	store := newBoardStore(t)
	dg := &fakeChannelRemover{}
	removeLegacyDonationChannels(t.Context(), store, dg, func(string) bool { return true })
	if len(dg.deleted) != 0 {
		t.Errorf("deleted %v on a fresh database, want nothing", dg.deleted)
	}
}
