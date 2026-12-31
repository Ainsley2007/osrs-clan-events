package discord

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/firebase"

	"github.com/bwmarrin/discordgo"
)

const (
	// picturesInterval is how long the links are used before Firebase is asked
	// again. The weekly post is redrawn at least every hour.
	picturesInterval = 30 * time.Minute
	// picturesRetry is the same after a failure, and for a boss or a skill that is
	// not in the last answer.
	picturesRetry = 5 * time.Minute
	// picturesTimeout limits how long the weekly post waits for Firebase.
	picturesTimeout = 5 * time.Second
	maxLinkLength   = 2048 // of Discord
)

// pictures has the links to the pictures of the bosses and skills, which are in
// Firebase. What goes wrong with them is only logged.
type pictures struct {
	pools competition.OSRSConfigProvider

	mu      sync.Mutex
	asked   time.Time         // in the real time
	failed  bool              // the last time that Firebase was asked
	links   map[string]string // last known ones by pictureKey; "" for no usable link
	refused map[string]bool   // links that can't be used, which are in the log
}

func newPictures(pools competition.OSRSConfigProvider) *pictures {
	return &pictures{pools: pools, links: make(map[string]string), refused: make(map[string]bool)}
}

func pictureKey(eventType database.EventType, name string) string {
	return string(eventType) + "/" + strings.ToLower(name)
}

// link returns the picture of a boss or a skill, or "" if there is none.
func (p *pictures) link(ctx context.Context, eventType database.EventType, name string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := pictureKey(eventType, name)
	wait := picturesInterval
	if _, known := p.links[key]; !known || p.failed {
		wait = picturesRetry
	}
	if p.asked.IsZero() || realNow().Sub(p.asked) >= wait {
		p.load(ctx)
	}
	if link := p.links[key]; !p.refused[link] {
		return link
	}
	return ""
}

// load asks Firebase for the links. Without an answer the last known ones stay,
// and so does the link of a boss or skill that is not in the pool any more.
func (p *pictures) load(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, picturesTimeout)
	defer cancel()
	config, err := p.pools.FetchOSRSConfig(ctx)
	p.asked = realNow()
	if err != nil {
		if !p.failed {
			log.Printf("No links to pictures from Firebase, the weekly post keeps the last known ones: %v", err)
		}
		p.failed = true
		return
	}
	p.failed = false
	for _, boss := range config.Bosses {
		p.set(database.EventTypeBOTW, boss.Name, boss.ImageURL)
	}
	for _, skill := range config.Skills {
		p.set(database.EventTypeSOTW, skill.Name, skill.ImageURL)
	}
}

func (p *pictures) set(eventType database.EventType, name string, link firebase.Link) {
	text := strings.TrimSpace(string(link))
	if text != "" && !isWebLink(text) && !p.refused[text] {
		log.Printf("The picture of %s is not a full https:// address: %q", name, text)
		p.refused[text] = true
	}
	p.links[pictureKey(eventType, name)] = text
}

func isWebLink(text string) bool {
	link, err := url.Parse(text)
	return err == nil && link.Scheme == "https" && link.Hostname() != "" && len(text) <= maxLinkLength
}

// withoutRefused sends the cards of the weekly post. If Discord refuses one of
// the pictures, it sends them without that one, and does not use it again.
func (p *pictures) withoutRefused(cards []*discordgo.MessageEmbed, send func(cards []*discordgo.MessageEmbed) error) error {
	err := send(cards)
	if !isBadRequest(err) {
		return err
	}
	var withPicture []int
	for i, card := range cards {
		if card.Thumbnail != nil {
			withPicture = append(withPicture, i)
		}
	}
	attempts := [][]int{withPicture}
	if len(withPicture) > 1 {
		attempts = nil
		for _, i := range withPicture {
			attempts = append(attempts, []int{i})
		}
		attempts = append(attempts, withPicture)
	}
	for _, leaveOut := range attempts {
		if len(leaveOut) == 0 {
			return err
		}
		fewer := append([]*discordgo.MessageEmbed(nil), cards...)
		for _, i := range leaveOut {
			card := *cards[i]
			card.Thumbnail = nil
			fewer[i] = &card
		}
		againErr := send(fewer)
		if isBadRequest(againErr) {
			continue
		}
		if againErr != nil {
			return againErr
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, i := range leaveOut {
			log.Printf("Discord refuses the picture of %s, %q: %v", cards[i].Title, cards[i].Thumbnail.URL, err)
			p.refused[cards[i].Thumbnail.URL] = true
		}
		return nil
	}
	return err
}

// isBadRequest reports whether Discord refused what is in a request.
func isBadRequest(err error) bool {
	var restErr *discordgo.RESTError
	return errors.As(err, &restErr) && restErr.Response != nil && restErr.Response.StatusCode == http.StatusBadRequest
}
