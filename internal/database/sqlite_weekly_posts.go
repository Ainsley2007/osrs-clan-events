package database

import "context"

// SaveWeeklyPost stores the post of a week, replacing an earlier one.
func (s *SQLiteStore) SaveWeeklyPost(ctx context.Context, p *WeeklyPost) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO weekly_posts (guild_id, week_start, channel_id, message_id, finished) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(guild_id, week_start) DO UPDATE SET
			channel_id = excluded.channel_id, message_id = excluded.message_id, finished = excluded.finished`,
		p.GuildID, p.WeekStart, p.ChannelID, p.MessageID, p.Finished)
	return err
}

// WeeklyPosts returns a guild's posts, latest week first.
func (s *SQLiteStore) WeeklyPosts(ctx context.Context, guildID string) ([]*WeeklyPost, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT guild_id, week_start, channel_id, message_id, finished FROM weekly_posts
		WHERE guild_id = ? ORDER BY week_start DESC`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var posts []*WeeklyPost
	for rows.Next() {
		var p WeeklyPost
		if err := rows.Scan(&p.GuildID, &p.WeekStart, &p.ChannelID, &p.MessageID, &p.Finished); err != nil {
			return nil, err
		}
		posts = append(posts, &p)
	}
	return posts, rows.Err()
}
