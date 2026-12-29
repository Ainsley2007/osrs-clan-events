package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// recordFinishedWeeksSQL adds a metric_weeks row for every finished event that
// has none yet. A member's gains are summed over all their accounts, the same
// way points are awarded, and compared with the event's threshold.
const recordFinishedWeeksSQL = `
	INSERT OR IGNORE INTO metric_weeks (guild_id, type, metric_json_id, start_time, members_reached)
	SELECT e.guild_id, e.type, e.metric_json_id, e.start_time, (
		SELECT COUNT(*) FROM (
			SELECT SUM(MAX(s.current_value - s.start_value, 0)) AS gain
			FROM snapshots s
			JOIN accounts a ON a.id = s.account_id
			WHERE s.event_id = e.id
			GROUP BY a.discord_user_id
		) WHERE gain >= COALESCE(CASE e.type WHEN 'botw' THEN e.threshold_kc ELSE e.xp_threshold END, 0)
	)
	FROM events e
	WHERE e.is_active = 0
	AND e.guild_id IS NOT NULL AND e.metric_json_id IS NOT NULL AND e.start_time IS NOT NULL
	AND NOT EXISTS (
		SELECT 1 FROM metric_weeks w
		WHERE w.guild_id = e.guild_id AND w.type = e.type AND w.start_time = e.start_time
	)`

// MetricScores returns the Crowd Favourite score of every boss or skill with
// any history in a guild, keyed by lower-case name: votes in past polls plus
// members who reached the minimum in past weeks.
func (s *SQLiteStore) MetricScores(ctx context.Context, guildID string, eventType EventType) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT LOWER(metric), SUM(n) FROM (
			SELECT metric_json_id AS metric, members_reached AS n FROM metric_weeks
				WHERE guild_id = ?1 AND type = ?2
			UNION ALL
			SELECT favourite_metric, favourite_votes FROM metric_polls
				WHERE guild_id = ?1 AND type = ?2 AND status = ?3 AND favourite_metric != ''
			UNION ALL
			SELECT repeat_metric, repeat_votes FROM metric_polls
				WHERE guild_id = ?1 AND type = ?2 AND status = ?3
		) GROUP BY LOWER(metric)`, guildID, eventType, MetricPollClosed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	scores := make(map[string]int)
	for rows.Next() {
		var metric string
		var score int
		if err := rows.Scan(&metric, &score); err != nil {
			return nil, err
		}
		scores[metric] = score
	}
	return scores, rows.Err()
}

const metricPollColumns = `id, guild_id, type, closes_at, channel_id, message_id, status,
	favourite_metric, repeat_metric, mystery_metric, favourite_votes, repeat_votes, mystery_votes, message_removed`

// CreateMetricPoll inserts a poll and sets its ID.
func (s *SQLiteStore) CreateMetricPoll(ctx context.Context, p *MetricPoll) error {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO metric_polls (guild_id, type, closes_at, channel_id, message_id, status, favourite_metric, repeat_metric, mystery_metric)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.GuildID, p.Type, p.ClosesAt, p.ChannelID, p.MessageID, p.Status, p.FavouriteMetric, p.RepeatMetric, p.MysteryMetric)
	if err != nil {
		return err
	}
	p.ID, err = res.LastInsertId()
	return err
}

// UpdateMetricPoll saves a poll's channel, message, status and votes. The
// options are fixed when the poll is created.
func (s *SQLiteStore) UpdateMetricPoll(ctx context.Context, p *MetricPoll) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE metric_polls SET channel_id = ?, message_id = ?, status = ?, favourite_votes = ?, repeat_votes = ?, mystery_votes = ?, message_removed = ?
		WHERE id = ?`,
		p.ChannelID, p.MessageID, p.Status, p.FavouriteVotes, p.RepeatVotes, p.MysteryVotes, p.MessageRemoved, p.ID)
	return err
}

// MetricPolls returns a guild's polls of one type, latest first.
func (s *SQLiteStore) MetricPolls(ctx context.Context, guildID string, eventType EventType) ([]*MetricPoll, error) {
	return s.queryMetricPolls(ctx, `SELECT `+metricPollColumns+` FROM metric_polls
		WHERE guild_id = ? AND type = ? ORDER BY closes_at DESC`, guildID, eventType)
}

// UnresolvedMetricPolls returns the polls of all guilds whose final votes are
// neither read nor given up on, oldest first.
func (s *SQLiteStore) UnresolvedMetricPolls(ctx context.Context) ([]*MetricPoll, error) {
	return s.queryMetricPolls(ctx, `SELECT `+metricPollColumns+` FROM metric_polls
		WHERE status IN (?, ?) ORDER BY id`, MetricPollDraft, MetricPollOpen)
}

// MetricPollsToRemove returns the resolved polls of all guilds whose messages
// may still be on Discord, oldest first.
func (s *SQLiteStore) MetricPollsToRemove(ctx context.Context) ([]*MetricPoll, error) {
	return s.queryMetricPolls(ctx, `SELECT `+metricPollColumns+` FROM metric_polls
		WHERE status IN (?, ?) AND message_removed = 0 ORDER BY id`, MetricPollClosed, MetricPollFailed)
}

func (s *SQLiteStore) queryMetricPolls(ctx context.Context, query string, args ...any) ([]*MetricPoll, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var polls []*MetricPoll
	for rows.Next() {
		var p MetricPoll
		if err := rows.Scan(&p.ID, &p.GuildID, &p.Type, &p.ClosesAt, &p.ChannelID, &p.MessageID, &p.Status,
			&p.FavouriteMetric, &p.RepeatMetric, &p.MysteryMetric, &p.FavouriteVotes, &p.RepeatVotes, &p.MysteryVotes, &p.MessageRemoved); err != nil {
			return nil, err
		}
		polls = append(polls, &p)
	}
	return polls, rows.Err()
}

// SaveForcedMetric stores an admin's forced pick, replacing an earlier one of
// the same type.
func (s *SQLiteStore) SaveForcedMetric(ctx context.Context, f *ForcedMetric) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO forced_metrics (guild_id, type, week_start, metric_json_id) VALUES (?, ?, ?, ?)
		ON CONFLICT(guild_id, type) DO UPDATE SET week_start = excluded.week_start, metric_json_id = excluded.metric_json_id`,
		f.GuildID, f.Type, f.WeekStart, f.MetricJSONID)
	return err
}

// ForcedMetric returns the guild's last forced pick of the given type, which
// may be for a week that already started.
func (s *SQLiteStore) ForcedMetric(ctx context.Context, guildID string, eventType EventType) (*ForcedMetric, error) {
	var f ForcedMetric
	err := s.db.QueryRowContext(ctx, `
		SELECT guild_id, type, week_start, metric_json_id FROM forced_metrics WHERE guild_id = ? AND type = ?`,
		guildID, eventType).Scan(&f.GuildID, &f.Type, &f.WeekStart, &f.MetricJSONID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("forced %s: %w", eventType, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}
