// Package splits handles drop splits: a drop whose value was shared with clan
// members. A split waits in the proof queue until an admin approves it, which
// pays points to everyone who shared it. Package discord publishes the proof
// queue; this package does not import Discord.
package splits

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/proofstorage"
)

var (
	// ErrPointsNotStarted is returned as long as a split would pay nothing.
	ErrPointsNotStarted = errors.New("points have not started yet")
	// ErrNotSignedUp is returned when the sender does not take part.
	ErrNotSignedUp = errors.New("not signed up")
)

// systemReviewerID is the reviewer of a split that could not be posted.
const systemReviewerID = "system"

const (
	abandonTimeout = 10 * time.Second // for closing a split whose own time may be over
	maxDropName    = 50
)

// Store is the storage Service needs.
type Store interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	Participant(ctx context.Context, discordUserID, guildID string) (*database.Participant, error)
	CreateSplit(ctx context.Context, split *database.Split) error
	SaveSplitProof(ctx context.Context, splitID int64, proofURL, messageID string) error
	SplitByProofMessageID(ctx context.Context, guildID, messageID string) (*database.Split, error)
	ApproveSplit(ctx context.Context, split *database.Split, reviewerDiscordID string, reviewedAt time.Time, award *database.Award) (*database.AwardResult, error)
	RejectSplit(ctx context.Context, splitID int64, reviewerDiscordID string, reviewedAt time.Time) error
	PaidForProof(ctx context.Context, guildID string, source database.PointSource, submissionID int64, members []database.ProofMember) ([]database.MemberAward, error)
}

// ProofQueue posts splits where admins review them. Package discord implements it.
type ProofQueue interface {
	PostSplitForReview(channelID string, split *database.Split) (messageID string, err error)
	RemoveReview(channelID, messageID string) error
}

// Service handles drop splits and their review.
type Service struct {
	store      Store
	proofStore proofstorage.Store
	proofQueue ProofQueue
	points     *competition.PointsService
}

// NewService returns a Service.
func NewService(store Store, proofStore proofstorage.Store, proofQueue ProofQueue, points *competition.PointsService) *Service {
	return &Service{store: store, proofStore: proofStore, proofQueue: proofQueue, points: points}
}

// CheckSender returns ErrPointsNotStarted or ErrNotSignedUp if a member cannot
// send in a split now.
func (s *Service) CheckSender(ctx context.Context, guildID, discordUserID string) error {
	if !s.points.PaysProofs() {
		return ErrPointsNotStarted
	}
	signedUp, err := s.isSignedUp(ctx, guildID, discordUserID)
	if err == nil && !signedUp {
		return ErrNotSignedUp
	}
	return err
}

func (s *Service) isSignedUp(ctx context.Context, guildID, discordUserID string) (bool, error) {
	_, err := s.store.Participant(ctx, discordUserID, guildID)
	if errors.Is(err, database.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up participant: %w", err)
	}
	return true, nil
}

// Submission is what a member sends in.
type Submission struct {
	GuildID       string
	DropName      string // free text, may be empty
	Value         int64
	Members       []database.ProofMember // the sender comes first
	ScreenshotURL string
}

// Submit stores the screenshot and posts the split in the proof queue. It also
// returns the members who are not signed up.
func (s *Service) Submit(ctx context.Context, sent Submission) (split *database.Split, notSignedUp []database.ProofMember, err error) {
	guild, err := s.store.Guild(ctx, sent.GuildID)
	if err != nil {
		return nil, nil, fmt.Errorf("load guild settings: %w", err)
	}
	if guild.PBProofsChannelID == "" {
		return nil, nil, errors.New("the channel for submissions is not ready yet, please try again later")
	}
	for _, member := range sent.Members {
		signedUp, err := s.isSignedUp(ctx, sent.GuildID, member.DiscordUserID)
		if err != nil {
			return nil, nil, err
		}
		if !signedUp {
			notSignedUp = append(notSignedUp, member)
		}
	}

	split = &database.Split{
		GuildID:   sent.GuildID,
		DropName:  cleanDropName(sent.DropName),
		Value:     sent.Value,
		Members:   sent.Members,
		ProofURL:  sent.ScreenshotURL,
		Status:    database.PBSubmissionPending,
		CreatedAt: clock.Now(),
	}
	if err := s.store.CreateSplit(ctx, split); err != nil {
		return nil, nil, err
	}
	if err := s.publish(ctx, guild.PBProofsChannelID, split); err != nil {
		s.abandon(ctx, split.ID)
		return nil, nil, err
	}
	return split, notSignedUp, nil
}

func (s *Service) publish(ctx context.Context, channelID string, split *database.Split) error {
	// The link of a Discord attachment ends after about a day.
	proofURL, err := s.proofStore.PersistFromURL(ctx, proofName(split.ID), split.ProofURL)
	if err != nil {
		log.Printf("Failed to store the screenshot of split %d: %v", split.ID, err)
		return errors.New("your screenshot could not be saved, please try again")
	}
	split.ProofURL = proofURL
	messageID, err := s.proofQueue.PostSplitForReview(channelID, split)
	if err != nil {
		return fmt.Errorf("the bot could not post it for the admins: %w", err)
	}
	if err := s.store.SaveSplitProof(ctx, split.ID, proofURL, messageID); err != nil {
		if err := s.proofQueue.RemoveReview(channelID, messageID); err != nil {
			log.Printf("Failed to delete the post %s of an abandoned split: %v", messageID, err)
		}
		return err
	}
	split.ProofMessageID = messageID
	return nil
}

func (s *Service) abandon(ctx context.Context, splitID int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abandonTimeout)
	defer cancel()
	if err := s.reject(ctx, splitID, systemReviewerID); err != nil {
		log.Printf("Failed to close the abandoned split %d: %v", splitID, err)
	}
}

// proofName is the name of a split's screenshot in the proof store, where the
// name of a PB is only its number.
func proofName(splitID int64) string { return fmt.Sprintf("split-%d", splitID) }

// ByProofMessage returns the split that a message in the proof queue is about,
// also if it is reviewed, or database.ErrNotFound.
func (s *Service) ByProofMessage(ctx context.Context, guildID, messageID string) (*database.Split, error) {
	return s.store.SplitByProofMessageID(ctx, guildID, messageID)
}

// Approve approves a split and pays everyone who shared it and is signed up. The
// result has no members if the split was sent in before the points started.
func (s *Service) Approve(ctx context.Context, split *database.Split, adminID string) (*database.AwardResult, error) {
	var award *database.Award
	if s.points.PaysProofFrom(split.CreatedAt) {
		award = s.points.ProofAward(database.Award{
			Source:       database.PointSourceSplit,
			SubmissionID: split.ID,
			Points:       competition.SplitPoints(split.Value),
			Members:      split.Members,
			Reason:       "drop split of " + FormatValue(split.Value),
		})
	}
	return s.store.ApproveSplit(ctx, split, adminID, clock.Now(), award)
}

// Reject rejects a split and deletes its screenshot.
func (s *Service) Reject(ctx context.Context, split *database.Split, adminID string) error {
	return s.reject(ctx, split.ID, adminID)
}

func (s *Service) reject(ctx context.Context, splitID int64, reviewerID string) error {
	if err := s.store.RejectSplit(ctx, splitID, reviewerID, clock.Now()); err != nil {
		return err
	}
	if err := s.proofStore.Delete(ctx, proofName(splitID)); err != nil {
		log.Printf("Failed to delete the screenshot of split %d: %v", splitID, err)
	}
	return nil
}

// Paid returns what the members of an approved split got for it.
func (s *Service) Paid(ctx context.Context, split *database.Split) ([]database.MemberAward, error) {
	return s.store.PaidForProof(ctx, split.GuildID, database.PointSourceSplit, split.ID, split.Members)
}

// cleanDropName makes a short plain text of what a member typed: no formatting,
// links or tags.
func cleanDropName(text string) string {
	plain := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("'’-,.()&+", r) {
			return r
		}
		return ' '
	}, text)
	name := []rune(strings.Join(strings.Fields(plain), " "))
	return strings.TrimSpace(string(name[:min(len(name), maxDropName)]))
}
