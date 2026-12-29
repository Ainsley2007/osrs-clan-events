package database

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"time"

	"osrs-events/internal/clock"
)

// Event returns the event with the given ID.
func (s *SQLiteStore) Event(ctx context.Context, id int64) (*Event, error) {
	query := `SELECT id, guild_id, type, week_number, metric_json_id, bosses_to_track, start_time, end_time, is_active, points_per_kc, points_per_xp, threshold_kc, xp_threshold, picked_by FROM events WHERE id = ?`
	var e Event
	err := s.db.QueryRowContext(ctx, query, id).Scan(
		&e.ID, &e.GuildID, &e.Type, &e.WeekNumber, &e.MetricJSONID, &e.BossesToTrack, &e.StartTime, &e.EndTime, &e.IsActive, &e.PointsPerKC, &e.PointsPerXP, &e.ThresholdKC, &e.XPThreshold, &e.PickedBy,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("event: %w", ErrNotFound)
	}
	return &e, err
}

// ActiveEvent returns the guild's running event of the given type, or
// ErrNoActiveEvent. If there are several, it returns the newest.
func (s *SQLiteStore) ActiveEvent(ctx context.Context, guildID string, eventType EventType) (*Event, error) {
	events, err := s.ActiveEvents(ctx, guildID, eventType)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, ErrNoActiveEvent
	}
	s.logDuplicateActiveEventsIfNeeded(events, eventType, guildID)
	return events[0], nil
}

func (s *SQLiteStore) logDuplicateActiveEventsIfNeeded(events []*Event, eventType EventType, guildID string) {
	if len(events) > 1 {
		log.Printf("WARNING: Found %d active %s events for guild %s (should be impossible with unique index). Returning newest.", len(events), eventType, guildID)
	}
}

// ActiveEvents returns the guild's running events of the given type, newest first.
func (s *SQLiteStore) ActiveEvents(ctx context.Context, guildID string, eventType EventType) ([]*Event, error) {
	query := `SELECT id, guild_id, type, week_number, metric_json_id, bosses_to_track, start_time, end_time, is_active, points_per_kc, points_per_xp, threshold_kc, xp_threshold, picked_by
		FROM events WHERE guild_id = ? AND type = ? AND is_active = 1 ORDER BY start_time DESC`

	rows, err := s.db.QueryContext(ctx, query, guildID, eventType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []*Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.GuildID, &e.Type, &e.WeekNumber, &e.MetricJSONID, &e.BossesToTrack, &e.StartTime, &e.EndTime, &e.IsActive, &e.PointsPerKC, &e.PointsPerXP, &e.ThresholdKC, &e.XPThreshold, &e.PickedBy); err != nil {
			return nil, err
		}
		events = append(events, &e)
	}
	return events, rows.Err()
}

// AllEventsByGuildAndType returns every event of a type in a guild, active or not.
func (s *SQLiteStore) AllEventsByGuildAndType(ctx context.Context, guildID string, eventType EventType) ([]*Event, error) {
	query := `SELECT id, guild_id, type, week_number, metric_json_id, bosses_to_track, start_time, end_time, is_active, points_per_kc, points_per_xp, threshold_kc, xp_threshold, picked_by
		FROM events WHERE guild_id = ? AND type = ? ORDER BY start_time DESC`

	rows, err := s.db.QueryContext(ctx, query, guildID, eventType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []*Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.GuildID, &e.Type, &e.WeekNumber, &e.MetricJSONID, &e.BossesToTrack, &e.StartTime, &e.EndTime, &e.IsActive, &e.PointsPerKC, &e.PointsPerXP, &e.ThresholdKC, &e.XPThreshold, &e.PickedBy); err != nil {
			return nil, err
		}
		events = append(events, &e)
	}
	return events, rows.Err()
}

// CreateEvent inserts an event and sets its ID.
func (s *SQLiteStore) CreateEvent(ctx context.Context, e *Event) error {
	return insertEvent(ctx, s.db, e)
}

// CreateEventsWithSnapshots inserts events and their snapshots, all or none,
// and sets their IDs.
func (s *SQLiteStore) CreateEventsWithSnapshots(ctx context.Context, events []*EventWithSnapshots) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range events {
		if err := insertEvent(ctx, tx, e.Event); err != nil {
			return fmt.Errorf("create %s event: %w", e.Event.Type, err)
		}
		for _, snap := range e.Snapshots {
			snap.EventID = e.Event.ID
			if err := insertSnapshot(ctx, tx, snap); err != nil {
				return fmt.Errorf("create %s snapshot for account %d: %w", e.Event.Type, snap.AccountID, err)
			}
		}
	}
	return tx.Commit()
}

// execer is a database or a transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertEvent(ctx context.Context, db execer, e *Event) error {
	query := `INSERT INTO events (guild_id, type, week_number, metric_json_id, bosses_to_track, start_time, end_time, is_active, points_per_kc, points_per_xp, threshold_kc, xp_threshold, picked_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	res, err := db.ExecContext(ctx, query, e.GuildID, e.Type, e.WeekNumber, e.MetricJSONID, e.BossesToTrack, e.StartTime, e.EndTime, e.IsActive, e.PointsPerKC, e.PointsPerXP, e.ThresholdKC, e.XPThreshold, e.PickedBy)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	e.ID = id
	return nil
}

// sqlTime formats t the way SQLite's datetime() does, for comparing with stored times.
func sqlTime(t time.Time) string {
	return t.UTC().Format(time.DateTime)
}

// PendingStartEvents returns active events that started in the last 10 minutes.
func (s *SQLiteStore) PendingStartEvents(ctx context.Context) ([]*Event, error) {
	query := `SELECT id, guild_id, type, week_number, metric_json_id, bosses_to_track, start_time, end_time, is_active, points_per_kc, points_per_xp, threshold_kc, xp_threshold, picked_by
		FROM events 
		WHERE is_active = 1 
		AND start_time <= ?
		AND start_time >= ?
		ORDER BY start_time ASC`

	now := clock.Now()
	rows, err := s.db.QueryContext(ctx, query, sqlTime(now), sqlTime(now.Add(-10*time.Minute)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []*Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.GuildID, &e.Type, &e.WeekNumber, &e.MetricJSONID, &e.BossesToTrack, &e.StartTime, &e.EndTime, &e.IsActive, &e.PointsPerKC, &e.PointsPerXP, &e.ThresholdKC, &e.XPThreshold, &e.PickedBy); err != nil {
			return nil, err
		}
		events = append(events, &e)
	}
	return events, rows.Err()
}

// AllActiveEvents returns active events in all guilds that have started and
// end more than 10 minutes from now.
func (s *SQLiteStore) AllActiveEvents(ctx context.Context) ([]*Event, error) {
	query := `SELECT id, guild_id, type, week_number, metric_json_id, bosses_to_track, start_time, end_time, is_active, points_per_kc, points_per_xp, threshold_kc, xp_threshold, picked_by
		FROM events 
		WHERE is_active = 1 
		AND start_time <= ?
		AND end_time > ?
		ORDER BY guild_id, type`

	now := clock.Now()
	rows, err := s.db.QueryContext(ctx, query, sqlTime(now), sqlTime(now.Add(10*time.Minute)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []*Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.GuildID, &e.Type, &e.WeekNumber, &e.MetricJSONID, &e.BossesToTrack, &e.StartTime, &e.EndTime, &e.IsActive, &e.PointsPerKC, &e.PointsPerXP, &e.ThresholdKC, &e.XPThreshold, &e.PickedBy); err != nil {
			return nil, err
		}
		events = append(events, &e)
	}
	return events, rows.Err()
}

// ExpiredActiveEvents returns active events whose end time has passed, oldest first.
func (s *SQLiteStore) ExpiredActiveEvents(ctx context.Context) ([]*Event, error) {
	query := `SELECT id, guild_id, type, week_number, metric_json_id, bosses_to_track, start_time, end_time, is_active, points_per_kc, points_per_xp, threshold_kc, xp_threshold, picked_by
		FROM events 
		WHERE is_active = 1 
		AND end_time <= ?
		ORDER BY end_time ASC`

	rows, err := s.db.QueryContext(ctx, query, sqlTime(clock.Now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []*Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.GuildID, &e.Type, &e.WeekNumber, &e.MetricJSONID, &e.BossesToTrack, &e.StartTime, &e.EndTime, &e.IsActive, &e.PointsPerKC, &e.PointsPerXP, &e.ThresholdKC, &e.XPThreshold, &e.PickedBy); err != nil {
			return nil, err
		}
		events = append(events, &e)
	}
	return events, rows.Err()
}

// DeactivateEvent marks an event as finished and records, without member
// names, how many members reached its minimum.
func (s *SQLiteStore) DeactivateEvent(ctx context.Context, eventID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE events SET is_active = 0 WHERE id = ?`, eventID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, recordFinishedWeeksSQL); err != nil {
		return fmt.Errorf("record finished weeks: %w", err)
	}
	return tx.Commit()
}
