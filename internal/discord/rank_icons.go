package discord

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	"osrs-events/internal/ranks"

	"github.com/bwmarrin/discordgo"
)

// rankIconsInterval is the wait before the bot tries again to make the icons
// that are missing.
const rankIconsInterval = 10 * time.Minute

// rankIcons has the pictures of the ranks as emojis, for in a text. They belong
// to the application of the bot and not to a server. It never deletes one,
// because older messages use it.
type rankIcons struct {
	api     api
	running context.Context // cancelled by stop
	cancel  context.CancelFunc
	once    sync.Once
	wg      sync.WaitGroup

	mu    sync.Mutex
	texts map[int]string // by the number of the rank
}

func newRankIcons(api api) *rankIcons {
	running, cancel := context.WithCancel(context.Background())
	return &rankIcons{api: api, running: running, cancel: cancel, texts: make(map[int]string)}
}

// before returns what stands in front of the name of a rank in a text: its icon
// and a space, or nothing as long as there is no icon.
func (r *rankIcons) before(number int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.texts[number]
}

// start makes the missing icons in the background. Only the first call counts.
func (r *rankIcons) start() {
	r.once.Do(func() { r.wg.Go(r.keepTrying) })
}

func (r *rankIcons) stop() {
	r.cancel()
	r.wg.Wait()
}

// keepTrying returns when every rank has an icon, or after stop.
func (r *rankIcons) keepTrying() {
	logged := make(map[string]bool)
	for {
		err := r.makeMissing(r.running)
		if err == nil || r.running.Err() != nil {
			return
		}
		problem := err.Error()
		wait, limited := rateLimit(err)
		if limited {
			problem = "Discord asks the bot to slow down" // the error has another number of seconds every time
		}
		if !logged[problem] {
			logged[problem] = true
			log.Printf("Not every rank has an icon for in the messages, the bot keeps trying: %s", problem)
		}
		if sleep(r.running, max(wait, rankIconsInterval)) != nil {
			return
		}
	}
}

// makeMissing looks up which icons exist and makes the others. It goes on after
// a refusal of Discord, and stops after another problem: an icon whose answer got
// lost may exist, which only a new look at the list can tell.
func (r *rankIcons) makeMissing(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, rankTimeout)
	defer cancel()
	var existing []*discordgo.Emoji
	err := patiently(ctx, func() (err error) {
		existing, err = r.api.ownEmojis(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("load the emojis of the bot: %w", err)
	}
	var refusals []error
	for i, rank := range ranks.All {
		emoji, err := r.findOrMake(ctx, existing, i+1)
		if err != nil {
			err = fmt.Errorf("make the icon of %s: %w", rank.Name, err)
			if !isRefused(err) {
				return errors.Join(append(refusals, err)...)
			}
			refusals = append(refusals, err)
			continue
		}
		r.mu.Lock()
		r.texts[i+1] = emoji.MessageFormat() + " "
		r.mu.Unlock()
	}
	return errors.Join(refusals...)
}

// findOrMake returns the emoji of a rank. Its name tells which picture it has, so
// another picture gives another emoji.
func (r *rankIcons) findOrMake(ctx context.Context, existing []*discordgo.Emoji, number int) (*discordgo.Emoji, error) {
	rank := ranks.Get(number)
	pictureID, err := rank.PictureID()
	if err != nil {
		return nil, err
	}
	name := emojiName(rank.Name, pictureID)
	if i := slices.IndexFunc(existing, func(e *discordgo.Emoji) bool { return e.Name == name }); i >= 0 {
		return existing[i], nil
	}
	png, err := rank.PNG()
	if err != nil {
		return nil, err
	}
	var made *discordgo.Emoji
	err = patiently(ctx, func() (err error) {
		made, err = r.api.createOwnEmoji(ctx, discordgo.EmojiParams{Name: name, Image: pngURI(png)})
		return err
	})
	if err != nil {
		return nil, err
	}
	log.Printf("Made the icon of %s for in the messages: %s", rank.Name, made.ID)
	return made, nil
}

// emojiName returns the name of a rank and a piece of the ID of its picture, in
// the letters, digits and _ that Discord allows, and at most 32 of them.
func emojiName(rankName, pictureID string) string {
	suffix := "_" + pictureID[:12]
	name := regexp.MustCompile(`[^A-Za-z0-9_]`).ReplaceAllString(rankName, "_")
	return name[:min(len(name), 32-len(suffix))] + suffix
}

// pngURI writes a picture the way Discord wants it in a request.
func pngURI(png []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}

// ownEmojis returns the emojis of the application of the bot.
func (a api) ownEmojis(ctx context.Context) ([]*discordgo.Emoji, error) {
	var list struct {
		Items []*discordgo.Emoji `json:"items"`
	}
	endpoint := discordgo.EndpointApplicationEmojis(a.session.State.User.ID)
	err := a.call(ctx, http.MethodGet, endpoint, endpoint, nil, &list)
	return list.Items, err
}

func (a api) createOwnEmoji(ctx context.Context, params discordgo.EmojiParams) (*discordgo.Emoji, error) {
	var emoji discordgo.Emoji
	endpoint := discordgo.EndpointApplicationEmojis(a.session.State.User.ID)
	return &emoji, a.call(ctx, http.MethodPost, endpoint, endpoint, params, &emoji)
}
