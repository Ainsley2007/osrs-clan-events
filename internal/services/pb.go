package services

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/proofstorage"

	"github.com/bwmarrin/discordgo"
)

// ErrSubmissionNotImproving is returned when an approved time does not beat
// the user's current PB.
var ErrSubmissionNotImproving = errors.New("pb submission is not improving")

// ErrSelfApproval is returned when an admin tries to approve their own PB.
var ErrSelfApproval = errors.New("you cannot approve your own pb submission")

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
	// PBApproveEmoji is the reaction moderators add to approve a submission.
	PBApproveEmoji = "✅"
	// PBRejectEmoji is the reaction moderators add to reject a submission.
	PBRejectEmoji = "❌"

	pbTimeFormatUserMessage = "Invalid time. Use MM:SS.xx or H:MM:SS.xx (e.g. 59:12.34 or 1:05:07.08)."
)

var pbTimePattern = regexp.MustCompile(`^(?:(\d+):)?([0-5]?\d):([0-5]\d)\.(\d{2})$`)

// PBService handles PB submissions, their moderation in the proof queue,
// and the PB leaderboards.
type PBService struct {
	store      PBStore
	proofStore proofstorage.Store
	session    *discordgo.Session
	logger     Logger

	moderationMu                sync.Mutex
	guildRefreshLocks           map[string]*sync.Mutex
	leaderboardRefreshDebouncer *guildWorkDebouncer
}

// NewPBService returns a PBService.
func NewPBService(store PBStore, proofStore proofstorage.Store, session *discordgo.Session, logger Logger) *PBService {
	s := &PBService{
		store:      store,
		proofStore: proofStore,
		session:    session,
		logger:     logger,
	}
	s.leaderboardRefreshDebouncer = newGuildWorkDebouncer(pbLeaderboardRefreshDebounce, func(guildID string) {
		s.runDebouncedGuildLeaderboardRefresh(guildID)
	})
	return s
}

// ActivePBCategories returns the categories PBs can be submitted for.
func (s *PBService) ActivePBCategories(ctx context.Context) ([]*database.PBCategory, error) {
	return s.store.ActivePBCategories(ctx)
}

// IsPBSubmissionAlreadyReviewed reports whether err means the submission was
// already approved or rejected.
func IsPBSubmissionAlreadyReviewed(err error) bool {
	return errors.Is(err, database.ErrPBSubmissionNotPending)
}

// PBSubmissionInput is what a user provides when submitting a PB.
type PBSubmissionInput struct {
	GuildID       string
	CategorySlug  string
	DiscordUserID string
	DisplayName   string
	TeammatesRaw  string
	TimeText      *string
	ProofURL      string
}

// PBModerationResult describes an approved submission.
type PBModerationResult struct {
	Submission           *database.PBSubmission
	Category             *database.PBCategory
	ImprovedPersonalBest bool
}

type pbCategoryGroup struct {
	Name       string
	Order      int
	Categories []*database.PBCategory
	RulesOnly  bool
}

// ParsePBTimeStrict parses a time written as MM:SS.xx or H:MM:SS.xx. It
// returns the time in centiseconds and in canonical text form.
func ParsePBTimeStrict(raw string) (int64, string, error) {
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

// FormatPBTimeCentiseconds formats centiseconds as MM:SS.xx, or H:MM:SS.xx
// for an hour or more.
func FormatPBTimeCentiseconds(total int64) string {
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
func (s *PBService) SubmitPB(ctx context.Context, input *PBSubmissionInput) (*database.PBSubmission, *database.PBCategory, error) {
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

	teammateNames, err := resolvePBTeammates(s.session, input.GuildID, input.DiscordUserID, input.TeammatesRaw)
	if err != nil {
		return nil, nil, err
	}
	leaderboardDisplayName := formatLeaderboardDisplayName(input.DisplayName, teammateNames)

	now := time.Now().UTC()
	submission := &database.PBSubmission{
		GuildID:                input.GuildID,
		CategorySlug:           input.CategorySlug,
		DiscordUserID:          input.DiscordUserID,
		DisplayName:            input.DisplayName,
		LeaderboardDisplayName: leaderboardDisplayName,
		ProofURL:               input.ProofURL,
		Status:                 database.PBSubmissionPending,
		CreatedAt:              now,
		UpdatedAt:              now,
	}

	if input.TimeText == nil || strings.TrimSpace(*input.TimeText) == "" {
		return nil, nil, fmt.Errorf("time is required")
	}
	timeCS, normalized, parseErr := ParsePBTimeStrict(*input.TimeText)
	if parseErr != nil {
		if s.logger != nil {
			s.logger.Printf("submit-pb time parse failed: raw=%q err=%v", *input.TimeText, parseErr)
		}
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
	proofURL, err := s.proofStore.PersistFromURL(ctx, submission.ID, input.ProofURL)
	if err != nil {
		s.abandonSubmission(ctx, submission.ID)
		return nil, nil, fmt.Errorf("could not save your proof image, please try again (%w)", err)
	}
	if err := s.store.UpdatePBSubmissionProofURL(ctx, submission.ID, proofURL, now); err != nil {
		s.abandonSubmission(ctx, submission.ID)
		return nil, nil, fmt.Errorf("save proof url: %w", err)
	}
	submission.ProofURL = proofURL

	embed := s.buildSubmissionProofEmbed(submission, category)
	msg, err := s.session.ChannelMessageSendEmbed(guild.PBProofsChannelID, embed)
	if err != nil {
		s.abandonSubmission(ctx, submission.ID)
		return nil, nil, fmt.Errorf("post proof for review: %w", err)
	}

	if err := s.store.UpdatePBSubmissionProofMessageID(ctx, submission.ID, msg.ID, now); err != nil {
		s.abandonSubmission(ctx, submission.ID)
		if delErr := s.session.ChannelMessageDelete(guild.PBProofsChannelID, msg.ID); delErr != nil && s.logger != nil {
			s.logger.Printf("failed to delete orphaned pb proof message %s: %v", msg.ID, delErr)
		}
		return nil, nil, fmt.Errorf("save proof message id: %w", err)
	}

	submission.ProofMessageID = &msg.ID

	if err := s.session.MessageReactionAdd(guild.PBProofsChannelID, msg.ID, PBApproveEmoji); err != nil && s.logger != nil {
		s.logger.Printf("failed to add approve reaction for pb submission %d: %v", submission.ID, err)
	}
	if err := s.session.MessageReactionAdd(guild.PBProofsChannelID, msg.ID, PBRejectEmoji); err != nil && s.logger != nil {
		s.logger.Printf("failed to add reject reaction for pb submission %d: %v", submission.ID, err)
	}

	return submission, category, nil
}

// PendingProofSubmissionForReaction returns the pending submission behind a
// reaction, and false if the message is not in the guild's proof queue.
func (s *PBService) PendingProofSubmissionForReaction(ctx context.Context, guildID, channelID, proofMessageID string) (*database.PBSubmission, bool) {
	guild, err := s.store.Guild(ctx, guildID)
	if err != nil || guild.PBProofsChannelID == "" || guild.PBProofsChannelID != channelID {
		return nil, false
	}
	submission, err := s.store.PendingPBSubmissionByProofMessageID(ctx, guildID, proofMessageID)
	if err != nil {
		return nil, false
	}
	return submission, true
}

// HandleApproval approves the pending submission behind proofMessageID and
// makes it the user's PB. Approval and the record update happen in one
// transaction: if the time no longer beats the current PB, nothing changes
// and the submission stays pending so it can be rejected.
func (s *PBService) HandleApproval(ctx context.Context, guildID, proofMessageID, reviewerDiscordID string) (*PBModerationResult, error) {
	submission, err := s.store.PendingPBSubmissionByProofMessageID(ctx, guildID, proofMessageID)
	if err != nil {
		return nil, err
	}

	if reviewerDiscordID == submission.DiscordUserID {
		return nil, ErrSelfApproval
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

	existing, err := s.store.PBRecordByUserAndCategory(ctx, submission.GuildID, submission.CategorySlug, submission.DiscordUserID)
	if err != nil && !errors.Is(err, database.ErrPBRecordNotFound) {
		return nil, fmt.Errorf("load existing pb record: %w", err)
	}

	proofURL := submission.ProofURL
	if !s.proofStore.Owns(proofURL) {
		// Submitted before proofs were copied at submit time: copy it now,
		// and keep the copy even if this approval does not go through.
		proofURL, err = s.proofStore.PersistFromURL(ctx, submission.ID, submission.ProofURL)
		if err != nil {
			return nil, err
		}
		if err := s.store.UpdatePBSubmissionProofURL(ctx, submission.ID, proofURL, time.Now().UTC()); err != nil {
			return nil, fmt.Errorf("save proof url: %w", err)
		}
	}

	now := time.Now().UTC()
	record := &database.PBRecord{
		GuildID:           submission.GuildID,
		CategorySlug:      submission.CategorySlug,
		DiscordUserID:     submission.DiscordUserID,
		DisplayName:       submissionLeaderboardDisplayName(submission),
		TimeText:          *submission.TimeText,
		TimeCentiseconds:  *submission.TimeCentiseconds,
		ProofSubmissionID: submission.ID,
		ProofURL:          proofURL,
		UpdatedAt:         now,
		CreatedAt:         now,
	}
	if err := s.store.ApprovePBSubmissionWithRecord(ctx, submission.ID, reviewerDiscordID, now, record); err != nil {
		if errors.Is(err, database.ErrPBRecordNotImproved) {
			return nil, fmt.Errorf("%w: submission is no longer improving; reject it", ErrSubmissionNotImproving)
		}
		return nil, err
	}

	if existing != nil {
		if err := s.proofStore.DeleteBySubmissionID(ctx, existing.ProofSubmissionID); err != nil && s.logger != nil {
			s.logger.Printf("failed to delete superseded pb proof for submission %d: %v", existing.ProofSubmissionID, err)
		}
	}

	category, err := s.store.PBCategoryBySlug(ctx, submission.CategorySlug)
	if err != nil {
		return nil, fmt.Errorf("load pb category: %w", err)
	}

	submission.ProofURL = proofURL

	return &PBModerationResult{
		Submission:           submission,
		Category:             category,
		ImprovedPersonalBest: true,
	}, nil
}

func (s *PBService) validateImprovingSubmission(ctx context.Context, guildID, categorySlug, discordUserID string, timeCS int64, forApproval bool) error {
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

// abandonSubmission closes a submission that could not be fully set up, so
// it never lingers as pending, and removes any proof already uploaded for it.
func (s *PBService) abandonSubmission(ctx context.Context, submissionID int64) {
	if err := s.store.RejectPBSubmission(ctx, submissionID, systemReviewerID, time.Now().UTC()); err != nil && s.logger != nil {
		s.logger.Printf("failed to close abandoned pb submission %d: %v", submissionID, err)
	}
	s.rollbackUploadedProof(ctx, submissionID)
}

func (s *PBService) rollbackUploadedProof(ctx context.Context, submissionID int64) {
	if s.proofStore == nil {
		return
	}
	if err := s.proofStore.DeleteBySubmissionID(ctx, submissionID); err != nil && s.logger != nil {
		s.logger.Printf("failed to roll back uploaded pb proof for submission %d: %v", submissionID, err)
	}
}

// HandleRejection rejects the pending submission behind proofMessageID and
// deletes its stored proof.
func (s *PBService) HandleRejection(ctx context.Context, guildID, proofMessageID, reviewerDiscordID string) (*database.PBSubmission, error) {
	submission, err := s.store.PendingPBSubmissionByProofMessageID(ctx, guildID, proofMessageID)
	if err != nil {
		return nil, err
	}
	if err := s.store.RejectPBSubmission(ctx, submission.ID, reviewerDiscordID, time.Now().UTC()); err != nil {
		return nil, err
	}
	// The proof was copied to storage at submit time; a rejected PB no longer needs it.
	s.rollbackUploadedProof(ctx, submission.ID)
	return submission, nil
}

// RefreshLeaderboard redraws the leaderboard group that contains a category.
func (s *PBService) RefreshLeaderboard(ctx context.Context, guildID, categorySlug string) error {
	category, err := s.store.PBCategoryBySlug(ctx, categorySlug)
	if err != nil {
		return err
	}
	return s.RefreshGroupBundle(ctx, guildID, category.GroupName)
}

// RefreshGroupBundle redraws one leaderboard group's message.
func (s *PBService) RefreshGroupBundle(ctx context.Context, guildID, groupName string) error {
	guild, err := s.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load guild settings: %w", err)
	}
	if guild.PBLeaderboardChannelID == "" {
		return fmt.Errorf("PB leaderboard channel is not configured")
	}

	groups, err := s.allLeaderboardGroups(ctx)
	if err != nil {
		return err
	}

	var group *pbCategoryGroup
	for _, candidate := range groups {
		if candidate.Name == groupName {
			group = candidate
			break
		}
	}
	if group == nil {
		return fmt.Errorf("pb group %q not found", groupName)
	}

	embeds, err := s.buildEmbedsForGroup(ctx, guildID, group)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	state, err := s.store.PBGroupBundleMessage(ctx, guildID, groupName)
	if err != nil || state == nil {
		return s.GlobalRebuildGroupBundles(ctx, guildID)
	}

	if _, err := s.session.ChannelMessage(state.ChannelID, state.MessageID); err != nil {
		return s.GlobalRebuildGroupBundles(ctx, guildID)
	}

	content := s.buildGroupBundleContent(group.Name)
	if _, err := s.session.ChannelMessageEditComplex(&discordgo.MessageEdit{
		ID:      state.MessageID,
		Channel: state.ChannelID,
		Content: &content,
		Embeds:  &embeds,
	}); err != nil {
		return s.GlobalRebuildGroupBundles(ctx, guildID)
	}
	state.UpdatedAt = now
	if err := s.store.UpsertPBGroupBundleMessage(ctx, state); err != nil {
		return err
	}
	return s.refreshQuickLinksForGuild(ctx, guildID, guild.PBLeaderboardChannelID)
}

// RefreshAllGroupBundles redraws every leaderboard group's message.
func (s *PBService) RefreshAllGroupBundles(ctx context.Context, guildID string) error {
	guild, err := s.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load guild settings: %w", err)
	}
	if guild.PBLeaderboardChannelID == "" {
		return fmt.Errorf("PB leaderboard channel is not configured")
	}

	groups, err := s.allLeaderboardGroups(ctx)
	if err != nil {
		return err
	}
	if len(groups) == 0 {
		return nil
	}

	states, err := s.store.ListPBGroupBundleMessagesByGuild(ctx, guildID)
	if err != nil {
		return err
	}
	stateByGroup := make(map[string]*database.PBLeaderboardMessage, len(states))
	for _, state := range states {
		if state == nil {
			continue
		}
		stateByGroup[state.GroupName] = state
	}

	for _, group := range groups {
		state := stateByGroup[group.Name]
		if state == nil {
			return s.GlobalRebuildGroupBundles(ctx, guildID)
		}
		if _, err := s.session.ChannelMessage(state.ChannelID, state.MessageID); err != nil {
			return s.GlobalRebuildGroupBundles(ctx, guildID)
		}

		embeds, err := s.buildEmbedsForGroup(ctx, guildID, group)
		if err != nil {
			return err
		}
		content := s.buildGroupBundleContent(group.Name)
		if _, err := s.session.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID:      state.MessageID,
			Channel: state.ChannelID,
			Content: &content,
			Embeds:  &embeds,
		}); err != nil {
			return s.GlobalRebuildGroupBundles(ctx, guildID)
		}
		state.UpdatedAt = time.Now().UTC()
		if err := s.store.UpsertPBGroupBundleMessage(ctx, state); err != nil {
			return err
		}
	}

	return s.refreshQuickLinksForGuild(ctx, guildID, guild.PBLeaderboardChannelID)
}

func (s *PBService) refreshQuickLinksForGuild(ctx context.Context, guildID, channelID string) error {
	groups, err := s.allLeaderboardGroups(ctx)
	if err != nil {
		return err
	}
	states, err := s.store.ListPBGroupBundleMessagesByGuild(ctx, guildID)
	if err != nil {
		return err
	}
	return s.syncQuickLinks(ctx, guildID, channelID, groups, groupMessageIDsFromStates(states))
}

// GlobalRebuildGroupBundles deletes the guild's leaderboard group messages
// and posts them again, in order.
func (s *PBService) GlobalRebuildGroupBundles(ctx context.Context, guildID string) error {
	guild, err := s.store.Guild(ctx, guildID)
	if err != nil {
		return fmt.Errorf("load guild settings: %w", err)
	}
	if guild.PBLeaderboardChannelID == "" {
		return fmt.Errorf("PB leaderboard channel is not configured")
	}

	states, err := s.store.ListPBGroupBundleMessagesByGuild(ctx, guildID)
	if err != nil {
		return err
	}

	for _, state := range states {
		if state == nil || state.MessageID == "" {
			continue
		}
		_ = s.session.ChannelMessageDelete(state.ChannelID, state.MessageID)
	}

	if err := s.store.DeletePBGroupBundleMessagesByGuild(ctx, guildID); err != nil {
		return err
	}

	groups, err := s.allLeaderboardGroups(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	groupMessageIDs := make(map[string]string, len(groups))
	for _, group := range groups {
		embeds, err := s.buildEmbedsForGroup(ctx, guildID, group)
		if err != nil {
			return err
		}
		msg, err := s.session.ChannelMessageSendComplex(guild.PBLeaderboardChannelID, &discordgo.MessageSend{
			Content: s.buildGroupBundleContent(group.Name),
			Embeds:  embeds,
		})
		if err != nil {
			return fmt.Errorf("create pb group bundle %s: %w", group.Name, err)
		}
		groupMessageIDs[group.Name] = msg.ID
		if err := s.store.UpsertPBGroupBundleMessage(ctx, &database.PBLeaderboardMessage{
			GuildID:   guildID,
			GroupName: group.Name,
			ChannelID: guild.PBLeaderboardChannelID,
			MessageID: msg.ID,
			UpdatedAt: now,
		}); err != nil {
			return err
		}
	}
	return s.syncQuickLinks(ctx, guildID, guild.PBLeaderboardChannelID, groups, groupMessageIDs)
}

func (s *PBService) allLeaderboardGroups(ctx context.Context) ([]*pbCategoryGroup, error) {
	categoryGroups, err := s.groupActiveCategories(ctx)
	if err != nil {
		return nil, err
	}
	return append([]*pbCategoryGroup{submissionRulesGroup()}, categoryGroups...), nil
}

func (s *PBService) buildEmbedsForGroup(ctx context.Context, guildID string, group *pbCategoryGroup) ([]*discordgo.MessageEmbed, error) {
	if group == nil {
		return nil, fmt.Errorf("pb group is required")
	}
	if group.RulesOnly {
		return []*discordgo.MessageEmbed{s.buildSubmissionRulesEmbed()}, nil
	}
	return s.buildGroupEmbeds(ctx, guildID, group.Categories)
}

func (s *PBService) buildGroupEmbeds(ctx context.Context, guildID string, categories []*database.PBCategory) ([]*discordgo.MessageEmbed, error) {
	embeds := make([]*discordgo.MessageEmbed, 0, len(categories))
	for _, category := range categories {
		records, err := s.store.PBRecordsByCategory(ctx, guildID, category.Slug)
		if err != nil {
			return nil, fmt.Errorf("load top pb records for %s: %w", category.Slug, err)
		}
		embeds = append(embeds, s.buildLeaderboardEmbed(category, records))
	}
	return embeds, nil
}

func (s *PBService) buildGroupBundleContent(groupName string) string {
	name := strings.TrimSpace(groupName)
	if strings.HasPrefix(name, "#") {
		return name
	}
	return "# " + name
}

func (s *PBService) groupActiveCategories(ctx context.Context) ([]*pbCategoryGroup, error) {
	categories, err := s.store.ActivePBCategories(ctx)
	if err != nil {
		return nil, fmt.Errorf("load pb categories: %w", err)
	}

	groupMap := make(map[string]*pbCategoryGroup)
	for _, category := range categories {
		if category == nil {
			continue
		}
		group := groupMap[category.GroupName]
		if group == nil {
			group = &pbCategoryGroup{
				Name:       category.GroupName,
				Order:      category.GroupOrder,
				Categories: make([]*database.PBCategory, 0, 1),
			}
			groupMap[category.GroupName] = group
		}
		if category.GroupOrder < group.Order {
			group.Order = category.GroupOrder
		}
		group.Categories = append(group.Categories, category)
	}

	groups := make([]*pbCategoryGroup, 0, len(groupMap))
	for _, group := range groupMap {
		sort.Slice(group.Categories, func(i, j int) bool {
			if group.Categories[i].DisplayOrder != group.Categories[j].DisplayOrder {
				return group.Categories[i].DisplayOrder < group.Categories[j].DisplayOrder
			}
			return group.Categories[i].Slug < group.Categories[j].Slug
		})
		groups = append(groups, group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Order != groups[j].Order {
			return groups[i].Order < groups[j].Order
		}
		return groups[i].Name < groups[j].Name
	})

	return groups, nil
}

func (s *PBService) buildSubmissionProofEmbed(submission *database.PBSubmission, category *database.PBCategory) *discordgo.MessageEmbed {
	timeDisplay := "Not provided"
	if submission.TimeText != nil {
		timeDisplay = *submission.TimeText
	}

	return &discordgo.MessageEmbed{
		Title: "PB Submission Review",
		Description: fmt.Sprintf(
			"**Category:** %s\n**Players:** %s\n**Time:** %s\n**Submission ID:** `%d`\n\nReact with %s to accept or %s to reject.",
			category.DisplayName,
			submissionLeaderboardDisplayName(submission),
			timeDisplay,
			submission.ID,
			PBApproveEmoji,
			PBRejectEmoji,
		),
		Color:     0xF97316,
		Timestamp: submission.CreatedAt.Format(time.RFC3339),
		Image: &discordgo.MessageEmbedImage{
			URL: submission.ProofURL,
		},
	}
}

type pbLeaderboardRow struct {
	record *database.PBRecord
	place  int
}

func rankPBLeaderboardPlaceRows(records []*database.PBRecord) []pbLeaderboardRow {
	if len(records) == 0 {
		return nil
	}

	sorted := append([]*database.PBRecord(nil), records...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].TimeCentiseconds != sorted[j].TimeCentiseconds {
			return sorted[i].TimeCentiseconds < sorted[j].TimeCentiseconds
		}
		return sorted[i].UpdatedAt.Before(sorted[j].UpdatedAt)
	})

	rows := make([]pbLeaderboardRow, 0, len(sorted))
	place := 0
	var lastTime int64
	for _, record := range sorted {
		if record == nil {
			continue
		}
		if place == 0 || record.TimeCentiseconds != lastTime {
			place++
			if place > 3 {
				break
			}
			lastTime = record.TimeCentiseconds
		}
		rows = append(rows, pbLeaderboardRow{record: record, place: place})
	}
	return rows
}

func pbPlaceMedal(place int) string {
	switch place {
	case 1:
		return "🥇"
	case 2:
		return "🥈"
	case 3:
		return "🥉"
	default:
		return fmt.Sprintf("%d.", place)
	}
}

const (
	pbVacantPlaceTimeLabel   = "No record"
	pbVacantPlacePlayerLabel = "Vacant"
)

func pbVacantPlaceLine(place int) string {
	return fmt.Sprintf("%s - %s - %s\n", pbPlaceMedal(place), pbVacantPlaceTimeLabel, pbVacantPlacePlayerLabel)
}

func writeLeaderboardEmbedDescription(b *strings.Builder, rows []pbLeaderboardRow) {
	if len(rows) == 0 {
		b.WriteString("No approved PBs yet.\n\nSubmit your proof with `/submit-pb` to get on the board.")
		return
	}

	rowsByPlace := map[int][]pbLeaderboardRow{1: {}, 2: {}, 3: {}}
	for _, row := range rows {
		if row.place < 1 || row.place > 3 {
			continue
		}
		rowsByPlace[row.place] = append(rowsByPlace[row.place], row)
	}

	for place := 1; place <= 3; place++ {
		placeRows := rowsByPlace[place]
		if len(placeRows) == 0 {
			b.WriteString(pbVacantPlaceLine(place))
			continue
		}
		for _, row := range placeRows {
			b.WriteString(fmt.Sprintf(
				"%s - %s - [Proof](%s) - %s\n",
				pbPlaceMedal(row.place),
				row.record.TimeText,
				row.record.ProofURL,
				row.record.DisplayName,
			))
		}
	}
}

func (s *PBService) buildLeaderboardEmbed(category *database.PBCategory, records []*database.PBRecord) *discordgo.MessageEmbed {
	now := time.Now().UTC()
	rows := rankPBLeaderboardPlaceRows(records)

	var description strings.Builder
	writeLeaderboardEmbedDescription(&description, rows)

	return &discordgo.MessageEmbed{
		Title:       category.DisplayName,
		Description: description.String(),
		Color:       0xF97316,
		Timestamp:   now.Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Last updated",
		},
		Thumbnail: &discordgo.MessageEmbedThumbnail{
			URL: category.EmbedImageURL,
		},
	}
}

// MarkProofSubmissionAccepted clears the reactions on an approved
// submission's proof-queue message and edits it to show the approval.
func (s *PBService) MarkProofSubmissionAccepted(channelID string, result *PBModerationResult, reviewerDiscordID string, reviewedAt time.Time) error {
	if result == nil || result.Submission == nil || result.Category == nil {
		return nil
	}
	if result.Submission.ProofMessageID == nil {
		return nil
	}

	messageID := *result.Submission.ProofMessageID
	if err := s.session.MessageReactionsRemoveAll(channelID, messageID); err != nil && s.logger != nil {
		s.logger.Printf("failed to clear reactions for accepted pb submission %d: %v", result.Submission.ID, err)
	}

	timeDisplay := "Not provided"
	if result.Submission.TimeText != nil {
		timeDisplay = *result.Submission.TimeText
	}

	reviewerName := reviewerDiscordID
	if reviewer, err := s.session.User(reviewerDiscordID); err == nil && reviewer != nil && reviewer.Username != "" {
		reviewerName = reviewer.Username
	}

	improvementText := "Accepted and applied as fastest PB."

	embed := &discordgo.MessageEmbed{
		Title: "PB Submission Reviewed",
		Description: fmt.Sprintf(
			"**Status:** Reviewed (Accepted)\n**Result:** %s\n\n**Category:** %s\n**Players:** %s\n**Time:** %s\n**Submission ID:** `%d`\n**Reviewed by:** %s",
			improvementText,
			result.Category.DisplayName,
			submissionLeaderboardDisplayName(result.Submission),
			timeDisplay,
			result.Submission.ID,
			reviewerName,
		),
		Color:     0x22C55E,
		Timestamp: reviewedAt.UTC().Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Review finalized",
		},
		Image: &discordgo.MessageEmbedImage{
			URL: result.Submission.ProofURL,
		},
	}

	if _, err := s.session.ChannelMessageEditEmbed(channelID, messageID, embed); err != nil {
		return fmt.Errorf("update accepted proof message: %w", err)
	}

	return nil
}
