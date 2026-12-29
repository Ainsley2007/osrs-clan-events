// Package pb handles personal best submissions and their review: validating
// times, keeping proof images in durable storage, and approving or
// rejecting submissions. Package discord publishes the proof queue and the
// leaderboards; this package does not import Discord.
package pb

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"osrs-events/internal/clock"
	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/proofstorage"
)

// ErrSubmissionNotImproving is returned when an approved time does not beat
// the user's current PB.
var ErrSubmissionNotImproving = errors.New("pb submission is not improving")

// systemReviewerID is recorded as the reviewer when the bot itself closes a
// submission that could not be completed (e.g. its proof failed to upload).
const systemReviewerID = "system"

// IsSubmissionNotImproving reports whether err is ErrSubmissionNotImproving.
func IsSubmissionNotImproving(err error) bool {
	return errors.Is(err, ErrSubmissionNotImproving)
}

// IsUnavailableSubmissionProof reports whether err means the proof image
// could not be fetched.
func IsUnavailableSubmissionProof(err error) bool {
	return errors.Is(err, proofstorage.ErrUnavailableProof)
}

const (
	// ApproveEmoji is the reaction moderators add to approve a submission.
	ApproveEmoji = "✅"
	// RejectEmoji is the reaction moderators add to reject a submission.
	RejectEmoji = "❌"

	pbTimeFormatUserMessage = "Invalid time. Use MM:SS.xx or H:MM:SS.xx (e.g. 59:12.34 or 1:05:07.08)."
)

var pbTimePattern = regexp.MustCompile(`^(?:(\d+):)?([0-5]?\d):([0-5]\d)\.(\d{2})$`)

// Store is the storage Service needs.
type Store interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error)
	PBCategoryBySlug(ctx context.Context, slug string) (*database.PBCategory, error)
	CreatePBSubmission(ctx context.Context, submission *database.PBSubmission) error
	UpdatePBSubmissionProofMessageID(ctx context.Context, submissionID int64, messageID string, updatedAt time.Time) error
	PBSubmissionByProofMessageID(ctx context.Context, guildID, proofMessageID string) (*database.PBSubmission, error)
	PendingPBSubmissionByProofMessageID(ctx context.Context, guildID, proofMessageID string) (*database.PBSubmission, error)
	ApprovePBSubmissionWithRecord(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time, record *database.PBRecord, awardFor func(board []*database.PBRecord) *database.Award) (*database.AwardResult, error)
	PaidForProof(ctx context.Context, guildID string, source database.PointSource, submissionID int64, members []database.ProofMember) ([]database.MemberAward, error)
	UpdatePBSubmissionProofURL(ctx context.Context, submissionID int64, proofURL string, updatedAt time.Time) error
	RejectPBSubmission(ctx context.Context, submissionID int64, reviewerDiscordID string, reviewedAt time.Time) error
	PBRecordByUserAndCategory(ctx context.Context, guildID, categorySlug, discordUserID string) (*database.PBRecord, error)
}

// ProofQueue posts submissions where moderators review them. Package
// discord implements it.
type ProofQueue interface {
	// PostForReview posts the submission to channelID with the approve and
	// reject reactions, and returns the new message's ID.
	PostForReview(channelID string, submission *database.PBSubmission, category *database.PBCategory) (messageID string, err error)
	// RemoveReview deletes a message posted by PostForReview.
	RemoveReview(channelID, messageID string) error
}

// Service handles PB submissions and their review: validating times,
// storing proof images, and approving or rejecting submissions.
type Service struct {
	store      Store
	proofStore proofstorage.Store
	proofQueue ProofQueue
	points     *competition.PointsService
}

// NewService returns a Service.
func NewService(store Store, proofStore proofstorage.Store, proofQueue ProofQueue, points *competition.PointsService) *Service {
	return &Service{
		store:      store,
		proofStore: proofStore,
		proofQueue: proofQueue,
		points:     points,
	}
}

// ActivePBCategories returns the categories PBs can be submitted for.
func (s *Service) ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error) {
	return s.store.ActivePBCategories(ctx)
}

// IsAlreadyReviewed reports whether err means the submission was
// already approved or rejected.
func IsAlreadyReviewed(err error) bool {
	return errors.Is(err, database.ErrPBSubmissionNotPending)
}

// SubmissionInput is what a user provides when submitting a PB.
type SubmissionInput struct {
	GuildID       string
	CategorySlug  string
	DiscordUserID string
	DisplayName   string
	Teammates     []database.ProofMember
	TimeText      *string
	ProofURL      string
}

// ModerationResult describes an approved submission.
type ModerationResult struct {
	Submission *database.PBSubmission
	Category   *database.PBCategory
	Place      int  // on the board right after the approval; 0 without one
	Pays       bool // false if it was sent in before the points started
	Award      *database.AwardResult
}

// ParseTimeStrict parses a time written as MM:SS.xx or H:MM:SS.xx. It
// returns the time in centiseconds and in canonical text form.
func ParseTimeStrict(raw string) (int64, string, error) {
	matches := pbTimePattern.FindStringSubmatch(strings.TrimSpace(raw))
	if len(matches) != 5 {
		return 0, "", fmt.Errorf("time must be `MM:SS.xx` or `H:MM:SS.xx`")
	}

	hours := 0
	var err error
	if matches[1] != "" {
		hours, err = strconv.Atoi(matches[1])
		if err != nil {
			return 0, "", fmt.Errorf("invalid hours in time")
		}
	}
	minutes, err := strconv.Atoi(matches[2])
	if err != nil {
		return 0, "", fmt.Errorf("invalid minutes in time")
	}
	seconds, err := strconv.Atoi(matches[3])
	if err != nil {
		return 0, "", fmt.Errorf("invalid seconds in time")
	}
	hundredths, err := strconv.Atoi(matches[4])
	if err != nil {
		return 0, "", fmt.Errorf("invalid hundredths in time")
	}

	totalCentiseconds := int64(hours*360000 + minutes*6000 + seconds*100 + hundredths)

	if hours > 0 {
		return totalCentiseconds, fmt.Sprintf("%d:%02d:%02d.%02d", hours, minutes, seconds, hundredths), nil
	}
	return totalCentiseconds, fmt.Sprintf("%02d:%02d.%02d", minutes, seconds, hundredths), nil
}

// FormatTimeCentiseconds formats centiseconds as MM:SS.xx, or H:MM:SS.xx
// for an hour or more.
func FormatTimeCentiseconds(total int64) string {
	hours := total / 360000
	remainder := total % 360000
	minutes := remainder / 6000
	remainder = remainder % 6000
	seconds := remainder / 100
	hundredths := remainder % 100

	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d.%02d", hours, minutes, seconds, hundredths)
	}
	return fmt.Sprintf("%02d:%02d.%02d", minutes, seconds, hundredths)
}

// SubmitPB stores the proof image, saves a pending submission and posts it
// to the proof queue for review.
func (s *Service) SubmitPB(ctx context.Context, input *SubmissionInput) (*database.PBSubmission, *database.PBCategory, error) {
	category, err := s.store.PBCategoryBySlug(ctx, input.CategorySlug)
	if err != nil {
		return nil, nil, fmt.Errorf("unknown PB category")
	}
	if !category.IsActive {
		return nil, nil, fmt.Errorf("that PB category is not active yet")
	}

	guild, err := s.store.Guild(ctx, input.GuildID)
	if err != nil {
		return nil, nil, fmt.Errorf("load guild settings: %w", err)
	}
	if guild.PBProofsChannelID == "" {
		return nil, nil, fmt.Errorf("PB channels are not initialized yet")
	}

	leaderboardDisplayName := formatLeaderboardDisplayName(input.DisplayName, input.Teammates)

	now := clock.Now()
	submission := &database.PBSubmission{
		GuildID:                input.GuildID,
		CategorySlug:           input.CategorySlug,
		DiscordUserID:          input.DiscordUserID,
		DisplayName:            input.DisplayName,
		LeaderboardDisplayName: leaderboardDisplayName,
		Teammates:              input.Teammates,
		ProofURL:               input.ProofURL,
		Status:                 database.PBSubmissionPending,
		CreatedAt:              now,
		UpdatedAt:              now,
	}

	if input.TimeText == nil || strings.TrimSpace(*input.TimeText) == "" {
		return nil, nil, fmt.Errorf("time is required")
	}
	timeCS, normalized, parseErr := ParseTimeStrict(*input.TimeText)
	if parseErr != nil {
		log.Printf("submit-pb time parse failed: raw=%q err=%v", *input.TimeText, parseErr)
		return nil, nil, fmt.Errorf("%s", pbTimeFormatUserMessage)
	}
	submission.TimeText = &normalized
	submission.TimeCentiseconds = &timeCS

	if err := s.validateImprovingSubmission(ctx, input.GuildID, input.CategorySlug, input.DiscordUserID, timeCS, false); err != nil {
		return nil, nil, err
	}

	if s.proofStore == nil {
		return nil, nil, fmt.Errorf("proof storage is not configured")
	}

	if err := s.store.CreatePBSubmission(ctx, submission); err != nil {
		return nil, nil, err
	}

	// Copy the proof to durable storage now. Discord attachment links expire
	// after about a day, and a review can take longer than that.
	proofURL, err := s.proofStore.PersistFromURL(ctx, proofName(submission.ID), input.ProofURL)
	if err != nil {
		s.abandonSubmission(ctx, submission.ID)
		return nil, nil, fmt.Errorf("could not save your proof image, please try again (%w)", err)
	}
	if err := s.store.UpdatePBSubmissionProofURL(ctx, submission.ID, proofURL, now); err != nil {
		s.abandonSubmission(ctx, submission.ID)
		return nil, nil, fmt.Errorf("save proof url: %w", err)
	}
	submission.ProofURL = proofURL

	messageID, err := s.proofQueue.PostForReview(guild.PBProofsChannelID, submission, category)
	if err != nil {
		s.abandonSubmission(ctx, submission.ID)
		return nil, nil, fmt.Errorf("post proof for review: %w", err)
	}

	if err := s.store.UpdatePBSubmissionProofMessageID(ctx, submission.ID, messageID, now); err != nil {
		s.abandonSubmission(ctx, submission.ID)
		if delErr := s.proofQueue.RemoveReview(guild.PBProofsChannelID, messageID); delErr != nil {
			log.Printf("failed to delete orphaned pb proof message %s: %v", messageID, delErr)
		}
		return nil, nil, fmt.Errorf("save proof message id: %w", err)
	}

	submission.ProofMessageID = &messageID
	return submission, category, nil
}

// SubmissionByProofMessage returns the submission that a proof queue message is
// about, also if it is reviewed, with its category. It returns an error wrapping
// database.ErrNotFound if the message is not about a PB.
func (s *Service) SubmissionByProofMessage(ctx context.Context, guildID, proofMessageID string) (*database.PBSubmission, *database.PBCategory, error) {
	submission, err := s.store.PBSubmissionByProofMessageID(ctx, guildID, proofMessageID)
	if err != nil {
		return nil, nil, err
	}
	category, err := s.store.PBCategoryBySlug(ctx, submission.CategorySlug)
	if err != nil {
		return nil, nil, fmt.Errorf("load the category of submission %d: %v", submission.ID, err)
	}
	return submission, category, nil
}

// HandleApproval approves the pending submission behind proofMessageID and
// makes it the user's PB. Approval, the record update and the points for the
// team happen in one transaction: if the time no longer beats the current PB,
// nothing changes and the submission stays pending so it can be rejected.
func (s *Service) HandleApproval(ctx context.Context, guildID, proofMessageID, reviewerDiscordID string) (*ModerationResult, error) {
	submission, err := s.store.PendingPBSubmissionByProofMessageID(ctx, guildID, proofMessageID)
	if err != nil {
		return nil, err
	}

	if submission.TimeText == nil || submission.TimeCentiseconds == nil {
		return nil, fmt.Errorf("submission has no valid time and cannot be approved")
	}

	if err := s.validateImprovingSubmission(ctx, submission.GuildID, submission.CategorySlug, submission.DiscordUserID, *submission.TimeCentiseconds, true); err != nil {
		return nil, err
	}

	if s.proofStore == nil {
		return nil, fmt.Errorf("proof storage is not configured")
	}

	category, err := s.store.PBCategoryBySlug(ctx, submission.CategorySlug)
	if err != nil {
		return nil, fmt.Errorf("load pb category: %w", err)
	}
	existing, err := s.store.PBRecordByUserAndCategory(ctx, submission.GuildID, submission.CategorySlug, submission.DiscordUserID)
	if err != nil && !errors.Is(err, database.ErrPBRecordNotFound) {
		return nil, fmt.Errorf("load existing pb record: %w", err)
	}

	proofURL := submission.ProofURL
	if !s.proofStore.Owns(proofURL) {
		// Submitted before proofs were copied at submit time: copy it now,
		// and keep the copy even if this approval does not go through.
		proofURL, err = s.proofStore.PersistFromURL(ctx, proofName(submission.ID), submission.ProofURL)
		if err != nil {
			return nil, err
		}
		if err := s.store.UpdatePBSubmissionProofURL(ctx, submission.ID, proofURL, clock.Now()); err != nil {
			return nil, fmt.Errorf("save proof url: %w", err)
		}
	}

	now := clock.Now()
	record := &database.PBRecord{
		GuildID:           submission.GuildID,
		CategorySlug:      submission.CategorySlug,
		DiscordUserID:     submission.DiscordUserID,
		DisplayName:       SubmissionLeaderboardDisplayName(submission),
		TimeText:          *submission.TimeText,
		TimeCentiseconds:  *submission.TimeCentiseconds,
		ProofSubmissionID: submission.ID,
		ProofURL:          proofURL,
		UpdatedAt:         now,
		CreatedAt:         now,
	}
	result := &ModerationResult{Submission: submission, Category: category}
	result.Award, err = s.store.ApprovePBSubmissionWithRecord(ctx, submission.ID, reviewerDiscordID, now, record, func(board []*database.PBRecord) *database.Award {
		result.Place = placeOf(board, submission.DiscordUserID)
		result.Pays = s.points.PaysProofFrom(submission.CreatedAt)
		points := competition.PBPoints(result.Place)
		if !result.Pays || points == 0 {
			return nil
		}
		return s.points.ProofAward(database.Award{
			Source:       database.PointSourcePB,
			SubmissionID: submission.ID,
			CategorySlug: submission.CategorySlug,
			Points:       points,
			Members:      Members(submission),
			Reason:       fmt.Sprintf("%s: place %d", submission.CategorySlug, result.Place),
		})
	})
	if err != nil {
		if errors.Is(err, database.ErrPBRecordNotImproved) {
			return nil, fmt.Errorf("%w: submission is no longer improving; reject it", ErrSubmissionNotImproving)
		}
		return nil, err
	}

	if existing != nil {
		if err := s.proofStore.Delete(ctx, proofName(existing.ProofSubmissionID)); err != nil {
			log.Printf("failed to delete superseded pb proof for submission %d: %v", existing.ProofSubmissionID, err)
		}
	}

	submission.ProofURL = proofURL
	return result, nil
}

// Paid returns what the members of an approved submission got for it.
func (s *Service) Paid(ctx context.Context, submission *database.PBSubmission) ([]database.MemberAward, error) {
	return s.store.PaidForProof(ctx, submission.GuildID, database.PointSourcePB, submission.ID, Members(submission))
}

func (s *Service) validateImprovingSubmission(ctx context.Context, guildID, categorySlug, discordUserID string, timeCS int64, forApproval bool) error {
	existing, err := s.store.PBRecordByUserAndCategory(ctx, guildID, categorySlug, discordUserID)
	if errors.Is(err, database.ErrPBRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load current pb record: %w", err)
	}
	if timeCS >= existing.TimeCentiseconds {
		if forApproval {
			return fmt.Errorf("%w: submission is no longer improving; reject it", ErrSubmissionNotImproving)
		}
		return fmt.Errorf("%w: your current PB is %s — this time is not faster", ErrSubmissionNotImproving, existing.TimeText)
	}
	return nil
}

// proofName is the name of a submission's image in the proof store.
func proofName(submissionID int64) string { return strconv.FormatInt(submissionID, 10) }

// abandonTimeout is for closing a submission whose own time may be over.
const abandonTimeout = 10 * time.Second

// abandonSubmission closes a submission that could not be fully set up, so
// it never lingers as pending, and removes any proof already uploaded for it.
func (s *Service) abandonSubmission(ctx context.Context, submissionID int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abandonTimeout)
	defer cancel()
	if err := s.store.RejectPBSubmission(ctx, submissionID, systemReviewerID, clock.Now()); err != nil {
		log.Printf("failed to close abandoned pb submission %d: %v", submissionID, err)
	}
	s.rollbackUploadedProof(ctx, submissionID)
}

func (s *Service) rollbackUploadedProof(ctx context.Context, submissionID int64) {
	if s.proofStore == nil {
		return
	}
	if err := s.proofStore.Delete(ctx, proofName(submissionID)); err != nil {
		log.Printf("failed to roll back uploaded pb proof for submission %d: %v", submissionID, err)
	}
}

// HandleRejection rejects the pending submission behind proofMessageID and
// deletes its stored proof.
func (s *Service) HandleRejection(ctx context.Context, guildID, proofMessageID, reviewerDiscordID string) (*database.PBSubmission, error) {
	submission, err := s.store.PendingPBSubmissionByProofMessageID(ctx, guildID, proofMessageID)
	if err != nil {
		return nil, err
	}
	if err := s.store.RejectPBSubmission(ctx, submission.ID, reviewerDiscordID, clock.Now()); err != nil {
		return nil, err
	}
	// The proof was copied to storage at submit time; a rejected PB no longer needs it.
	s.rollbackUploadedProof(ctx, submission.ID)
	return submission, nil
}
