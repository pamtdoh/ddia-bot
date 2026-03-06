package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/open-spaced-repetition/go-fsrs/v3"
	_ "modernc.org/sqlite"
)

type DB struct {
	conn *sql.DB
}

func NewDB(path string) (*DB, error) {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	conn.SetMaxOpenConns(1)
	if _, err := conn.Exec("PRAGMA journal_mode=WAL"); err != nil {
		return nil, fmt.Errorf("set WAL: %w", err)
	}
	conn.Exec("PRAGMA foreign_keys=ON")

	db := &DB{conn: conn}
	if err := db.initSchema(); err != nil {
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if err := db.migrateToFSRS(); err != nil {
		return nil, fmt.Errorf("fsrs migration: %w", err)
	}
	if err := db.migrateToPointFSRS(); err != nil {
		return nil, fmt.Errorf("point fsrs migration: %w", err)
	}
	if err := db.migrateQuizToReview(); err != nil {
		return nil, fmt.Errorf("quiz to review migration: %w", err)
	}
	if err := db.migrateAddReviewSessions(); err != nil {
		return nil, fmt.Errorf("review sessions migration: %w", err)
	}
	return db, nil
}

func (db *DB) Close() error {
	return db.conn.Close()
}

func (db *DB) initSchema() error {
	schema := `
	CREATE TABLE IF NOT EXISTS topics (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		chapter INTEGER NOT NULL,
		section_start TEXT,
		section_end TEXT,
		related_topics TEXT DEFAULT '[]',
		sort_order INTEGER DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS topic_state (
		topic_id TEXT PRIMARY KEY REFERENCES topics(id),
		last_seen DATETIME,
		times_seen INTEGER DEFAULT 0,
		last_review DATETIME,
		review_correct INTEGER DEFAULT 0,
		review_total INTEGER DEFAULT 0,
		card_state INTEGER DEFAULT 0,
		stability REAL DEFAULT 0,
		difficulty REAL DEFAULT 0,
		due DATETIME,
		reps INTEGER DEFAULT 0,
		lapses INTEGER DEFAULT 0,
		last_rating INTEGER DEFAULT 0,
		elapsed_days INTEGER DEFAULT 0,
		scheduled_days INTEGER DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS point_review_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		learning_point_id INTEGER REFERENCES learning_points(id),
		topic_id TEXT REFERENCES topics(id),
		session_id TEXT,
		recall_type TEXT,
		rating INTEGER,
		ai_feedback TEXT,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS interaction_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		topic_ids TEXT DEFAULT '[]',
		summary TEXT,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS learning_points (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		topic_id TEXT REFERENCES topics(id),
		content TEXT NOT NULL,
		source TEXT DEFAULT 'book',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		role TEXT NOT NULL,
		content TEXT NOT NULL,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS config (
		key TEXT PRIMARY KEY,
		value TEXT
	);

	CREATE TABLE IF NOT EXISTS user_notes (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	`
	_, err := db.conn.Exec(schema)
	return err
}

// migrateToFSRS adds FSRS columns if they don't exist yet (idempotent).
func (db *DB) migrateToFSRS() error {
	// Check if card_state column exists
	var colCount int
	db.conn.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('topic_state') WHERE name = 'card_state'`).Scan(&colCount)
	if colCount > 0 {
		// Also check quiz_log for rating column
		db.conn.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('quiz_log') WHERE name = 'rating'`).Scan(&colCount)
		if colCount > 0 {
			return nil // already migrated
		}
	}

	migrations := []string{
		`ALTER TABLE topic_state ADD COLUMN card_state INTEGER DEFAULT 0`,
		`ALTER TABLE topic_state ADD COLUMN stability REAL DEFAULT 0`,
		`ALTER TABLE topic_state ADD COLUMN difficulty REAL DEFAULT 0`,
		`ALTER TABLE topic_state ADD COLUMN due DATETIME`,
		`ALTER TABLE topic_state ADD COLUMN reps INTEGER DEFAULT 0`,
		`ALTER TABLE topic_state ADD COLUMN lapses INTEGER DEFAULT 0`,
		`ALTER TABLE topic_state ADD COLUMN last_rating INTEGER DEFAULT 0`,
		`ALTER TABLE topic_state ADD COLUMN elapsed_days INTEGER DEFAULT 0`,
		`ALTER TABLE topic_state ADD COLUMN scheduled_days INTEGER DEFAULT 0`,
		`ALTER TABLE quiz_log ADD COLUMN rating INTEGER DEFAULT 0`,
	}

	for _, m := range migrations {
		// Ignore errors for columns that already exist
		db.conn.Exec(m)
	}

	// Migrate existing quiz_log entries: correct=1 -> rating=3 (Good), correct=0 -> rating=1 (Again)
	db.conn.Exec(`UPDATE quiz_log SET rating = CASE WHEN correct = 1 THEN 3 ELSE 1 END WHERE rating = 0 AND (correct = 0 OR correct = 1)`)

	// Seed FSRS state for topics that have been seen but have no FSRS data
	db.seedFSRSState()

	return nil
}

// seedFSRSState initializes FSRS card state for topics that have existing review data.
func (db *DB) seedFSRSState() {
	rows, err := db.conn.Query(`
		SELECT topic_id, times_seen, review_correct, review_total, last_seen
		FROM topic_state WHERE times_seen > 0 AND stability = 0`)
	if err != nil {
		return
	}
	defer rows.Close()

	scheduler := NewFSRSScheduler()
	now := time.Now()

	for rows.Next() {
		var topicID string
		var timesSeen, reviewCorrect, reviewTotal int
		var lastSeen *string
		rows.Scan(&topicID, &timesSeen, &reviewCorrect, &reviewTotal, &lastSeen)

		card := fsrs.NewCard()
		card.Due = now

		// Simulate review history to seed reasonable FSRS state
		accuracy := 0.5
		if reviewTotal > 0 {
			accuracy = float64(reviewCorrect) / float64(reviewTotal)
		}

		// Determine a reasonable rating based on accuracy
		rating := fsrs.Good
		if accuracy < 0.3 {
			rating = fsrs.Again
		} else if accuracy < 0.6 {
			rating = fsrs.Hard
		} else if accuracy >= 0.9 {
			rating = fsrs.Easy
		}

		// Apply one review to get initial FSRS state
		info := scheduler.Next(card, now, rating)
		card = info.Card

		// If they've been seen many times with high accuracy, simulate more reviews
		if timesSeen >= 3 && accuracy >= 0.7 {
			for i := 0; i < min(timesSeen-1, 5); i++ {
				r := fsrs.Good
				if accuracy >= 0.9 {
					r = fsrs.Easy
				}
				info = scheduler.Next(card, card.Due, r)
				card = info.Card
			}
		}

		// Update the topic state with seeded FSRS data
		cardState, stability, difficulty, due, reps, lapses, elapsedDays, scheduledDays := FSRSCardToPointStateFields(card)
		db.conn.Exec(`UPDATE topic_state SET
			card_state = ?, stability = ?, difficulty = ?, due = ?,
			reps = ?, lapses = ?, elapsed_days = ?, scheduled_days = ?
			WHERE topic_id = ?`,
			cardState, stability, difficulty, due, reps, lapses, elapsedDays, scheduledDays,
			topicID)
	}
}

// migrateToPointFSRS adds FSRS columns to learning_points and creates point_review_log (idempotent).
func (db *DB) migrateToPointFSRS() error {
	var colCount int
	db.conn.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('learning_points') WHERE name = 'card_state'`).Scan(&colCount)
	if colCount > 0 {
		return nil // already migrated
	}

	migrations := []string{
		`ALTER TABLE learning_points ADD COLUMN card_state INTEGER DEFAULT 0`,
		`ALTER TABLE learning_points ADD COLUMN stability REAL DEFAULT 0`,
		`ALTER TABLE learning_points ADD COLUMN difficulty REAL DEFAULT 0`,
		`ALTER TABLE learning_points ADD COLUMN due DATETIME`,
		`ALTER TABLE learning_points ADD COLUMN reps INTEGER DEFAULT 0`,
		`ALTER TABLE learning_points ADD COLUMN lapses INTEGER DEFAULT 0`,
		`ALTER TABLE learning_points ADD COLUMN last_rating INTEGER DEFAULT 0`,
		`ALTER TABLE learning_points ADD COLUMN elapsed_days INTEGER DEFAULT 0`,
		`ALTER TABLE learning_points ADD COLUMN scheduled_days INTEGER DEFAULT 0`,
	}

	for _, m := range migrations {
		db.conn.Exec(m)
	}

	// Create point_review_log if not exists (in case initSchema ran before this migration)
	db.conn.Exec(`CREATE TABLE IF NOT EXISTS point_review_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		learning_point_id INTEGER REFERENCES learning_points(id),
		topic_id TEXT REFERENCES topics(id),
		session_id TEXT,
		recall_type TEXT,
		rating INTEGER,
		ai_feedback TEXT,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)

	// Seed point FSRS state from topic-level state
	db.seedPointFSRSState()

	return nil
}

// seedPointFSRSState copies topic-level FSRS state to all its learning points.
func (db *DB) seedPointFSRSState() {
	rows, err := db.conn.Query(`
		SELECT topic_id, card_state, stability, difficulty, due, reps, lapses,
		       last_rating, elapsed_days, scheduled_days
		FROM topic_state WHERE stability > 0`)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var topicID string
		var cardState, reps, lapses, lastRating, elapsedDays, scheduledDays int
		var stability, difficulty float64
		var due *string
		var dueNS sql.NullString
		rows.Scan(&topicID, &cardState, &stability, &difficulty, &dueNS,
			&reps, &lapses, &lastRating, &elapsedDays, &scheduledDays)
		if dueNS.Valid {
			due = &dueNS.String
		}

		db.conn.Exec(`UPDATE learning_points SET
			card_state = ?, stability = ?, difficulty = ?, due = ?,
			reps = ?, lapses = ?, last_rating = ?,
			elapsed_days = ?, scheduled_days = ?
			WHERE topic_id = ? AND stability = 0`,
			cardState, stability, difficulty, due,
			reps, lapses, lastRating,
			elapsedDays, scheduledDays, topicID)
	}
}

// migrateQuizToReview renames quiz columns to review in topic_state (idempotent).
func (db *DB) migrateQuizToReview() error {
	var colCount int
	db.conn.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('topic_state') WHERE name = 'last_quiz'`).Scan(&colCount)
	if colCount == 0 {
		return nil // already migrated or new database
	}

	migrations := []string{
		`ALTER TABLE topic_state RENAME COLUMN last_quiz TO last_review`,
		`ALTER TABLE topic_state RENAME COLUMN quiz_correct TO review_correct`,
		`ALTER TABLE topic_state RENAME COLUMN quiz_total TO review_total`,
	}
	for _, m := range migrations {
		if _, err := db.conn.Exec(m); err != nil {
			return fmt.Errorf("migration %q: %w", m, err)
		}
	}
	return nil
}

// migrateAddReviewSessions creates the review_sessions table for session-level data.
func (db *DB) migrateAddReviewSessions() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS review_sessions (
			session_id TEXT PRIMARY KEY,
			overall_quality TEXT,
			ai_summary TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`)
	return err
}

// Topic CRUD

func (db *DB) UpsertTopic(t Topic) error {
	related, _ := t.RelatedTopics.Value()
	_, err := db.conn.Exec(`
		INSERT INTO topics (id, name, chapter, section_start, section_end, related_topics, sort_order)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, chapter=excluded.chapter,
			section_start=excluded.section_start, section_end=excluded.section_end,
			related_topics=excluded.related_topics, sort_order=excluded.sort_order`,
		t.ID, t.Name, t.Chapter, t.SectionStart, t.SectionEnd, related, t.SortOrder)
	return err
}

func (db *DB) EnsureTopicState(topicID string) error {
	_, err := db.conn.Exec(`
		INSERT OR IGNORE INTO topic_state (topic_id, card_state, stability, difficulty)
		VALUES (?, 0, 0, 0)`, topicID)
	return err
}

func (db *DB) GetAllTopicsWithState() ([]TopicWithState, error) {
	rows, err := db.conn.Query(`
		SELECT t.id, t.name, t.chapter, t.section_start, t.section_end, t.related_topics, t.sort_order,
			   COALESCE(ts.last_seen, ''), ts.times_seen, COALESCE(ts.last_review, ''),
			   ts.review_correct, ts.review_total,
			   COALESCE(lp_agg.min_stability, 0),
			   COALESCE(lp_agg.avg_difficulty, 0),
			   COALESCE(lp_agg.min_due, ''),
			   COALESCE(lp_agg.worst_card_state, 0),
			   COALESCE(lp_agg.total_reps, 0),
			   COALESCE(lp_agg.total_lapses, 0),
			   COALESCE(lp_agg.last_rating, 0),
			   COALESCE(lp_agg.due_point_count, 0),
			   COALESCE(lp_agg.total_points, 0),
			   COALESCE(lp_agg.reviewed_points, 0)
		FROM topics t
		LEFT JOIN topic_state ts ON t.id = ts.topic_id
		LEFT JOIN (
			SELECT topic_id,
				   MIN(CASE WHEN stability > 0 THEN stability END) as min_stability,
				   AVG(difficulty) as avg_difficulty,
				   MIN(due) as min_due,
				   MAX(CASE card_state WHEN 3 THEN 4 WHEN 1 THEN 3 WHEN 0 THEN 2 ELSE 1 END) as worst_card_state_ord,
				   CASE MAX(CASE card_state WHEN 3 THEN 4 WHEN 1 THEN 3 WHEN 0 THEN 2 ELSE 1 END)
					   WHEN 4 THEN 3 WHEN 3 THEN 1 WHEN 2 THEN 0 ELSE 2 END as worst_card_state,
				   SUM(reps) as total_reps,
				   SUM(lapses) as total_lapses,
				   (SELECT last_rating FROM learning_points lp2 WHERE lp2.topic_id = learning_points.topic_id ORDER BY lp2.due DESC LIMIT 1) as last_rating,
				   SUM(CASE WHEN due IS NOT NULL AND due <= datetime('now') THEN 1 ELSE 0 END) as due_point_count,
				   COUNT(*) as total_points,
				   SUM(CASE WHEN stability > 0 THEN 1 ELSE 0 END) as reviewed_points
			FROM learning_points
			GROUP BY topic_id
		) lp_agg ON t.id = lp_agg.topic_id
		ORDER BY t.sort_order`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []TopicWithState
	for rows.Next() {
		var tw TopicWithState
		var lastSeen, lastReview, due string
		var duePointCount, totalPoints, reviewedPoints int
		err := rows.Scan(&tw.ID, &tw.Name, &tw.Chapter, &tw.SectionStart, &tw.SectionEnd,
			&tw.RelatedTopics, &tw.SortOrder,
			&lastSeen, &tw.TimesSeen, &lastReview,
			&tw.ReviewCorrect, &tw.ReviewTotal,
			&tw.Stability, &tw.Difficulty, &due, &tw.CardState,
			&tw.Reps, &tw.Lapses, &tw.LastRating,
			&duePointCount, &totalPoints, &reviewedPoints)
		if err != nil {
			return nil, err
		}
		if lastSeen != "" {
			tw.TopicState.LastSeen = &lastSeen
		}
		if lastReview != "" {
			tw.TopicState.LastReview = &lastReview
		}
		if due != "" {
			tw.TopicState.Due = &due
		}
		tw.TopicState.TopicID = tw.Topic.ID
		tw.DuePointCount = duePointCount
		tw.TotalPoints = totalPoints
		tw.ReviewedPoints = reviewedPoints
		tw.StatusLabel = topicStatus(tw)
		tw.StrengthLabel = StrengthClassification(tw.Stability, tw.CardState)
		results = append(results, tw)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func (db *DB) GetTopicWithState(topicID string) (*TopicWithState, error) {
	var tw TopicWithState
	var lastSeen, lastReview, due string
	var duePointCount, totalPoints, reviewedPoints int
	err := db.conn.QueryRow(`
		SELECT t.id, t.name, t.chapter, t.section_start, t.section_end, t.related_topics, t.sort_order,
			   COALESCE(ts.last_seen, ''), ts.times_seen, COALESCE(ts.last_review, ''),
			   ts.review_correct, ts.review_total,
			   COALESCE(lp_agg.min_stability, 0),
			   COALESCE(lp_agg.avg_difficulty, 0),
			   COALESCE(lp_agg.min_due, ''),
			   COALESCE(lp_agg.worst_card_state, 0),
			   COALESCE(lp_agg.total_reps, 0),
			   COALESCE(lp_agg.total_lapses, 0),
			   COALESCE(lp_agg.last_rating, 0),
			   COALESCE(lp_agg.due_point_count, 0),
			   COALESCE(lp_agg.total_points, 0),
			   COALESCE(lp_agg.reviewed_points, 0)
		FROM topics t
		LEFT JOIN topic_state ts ON t.id = ts.topic_id
		LEFT JOIN (
			SELECT topic_id,
				   MIN(CASE WHEN stability > 0 THEN stability END) as min_stability,
				   AVG(difficulty) as avg_difficulty,
				   MIN(due) as min_due,
				   CASE MAX(CASE card_state WHEN 3 THEN 4 WHEN 1 THEN 3 WHEN 0 THEN 2 ELSE 1 END)
					   WHEN 4 THEN 3 WHEN 3 THEN 1 WHEN 2 THEN 0 ELSE 2 END as worst_card_state,
				   SUM(reps) as total_reps,
				   SUM(lapses) as total_lapses,
				   (SELECT last_rating FROM learning_points lp2 WHERE lp2.topic_id = learning_points.topic_id ORDER BY lp2.due DESC LIMIT 1) as last_rating,
				   SUM(CASE WHEN due IS NOT NULL AND due <= datetime('now') THEN 1 ELSE 0 END) as due_point_count,
				   COUNT(*) as total_points,
				   SUM(CASE WHEN stability > 0 THEN 1 ELSE 0 END) as reviewed_points
			FROM learning_points
			GROUP BY topic_id
		) lp_agg ON t.id = lp_agg.topic_id
		WHERE t.id = ?`, topicID).Scan(
		&tw.ID, &tw.Name, &tw.Chapter, &tw.SectionStart, &tw.SectionEnd,
		&tw.RelatedTopics, &tw.SortOrder,
		&lastSeen, &tw.TimesSeen, &lastReview,
		&tw.ReviewCorrect, &tw.ReviewTotal,
		&tw.Stability, &tw.Difficulty, &due, &tw.CardState,
		&tw.Reps, &tw.Lapses, &tw.LastRating,
		&duePointCount, &totalPoints, &reviewedPoints)
	if err != nil {
		return nil, err
	}
	if lastSeen != "" {
		tw.TopicState.LastSeen = &lastSeen
	}
	if lastReview != "" {
		tw.TopicState.LastReview = &lastReview
	}
	if due != "" {
		tw.TopicState.Due = &due
	}
	tw.TopicState.TopicID = tw.Topic.ID
	tw.DuePointCount = duePointCount
	tw.TotalPoints = totalPoints
	tw.ReviewedPoints = reviewedPoints
	tw.StatusLabel = topicStatus(tw)
	tw.StrengthLabel = StrengthClassification(tw.Stability, tw.CardState)
	return &tw, nil
}

func topicStatus(tw TopicWithState) string {
	if tw.TimesSeen == 0 {
		return "unseen"
	}
	strength := StrengthClassification(tw.Stability, tw.CardState)
	switch strength {
	case "critical":
		return "needs-review"
	case "weak":
		return "learning"
	case "moderate", "strong":
		return "solid"
	default:
		return "learning"
	}
}

// Topic State Updates

func (db *DB) MarkTopicSeen(topicID string) error {
	_, err := db.conn.Exec(`
		UPDATE topic_state SET
			last_seen = CURRENT_TIMESTAMP,
			times_seen = times_seen + 1
		WHERE topic_id = ?`, topicID)
	return err
}

// RecordPointReview records an FSRS review for a single learning point.
func (db *DB) RecordPointReview(pointID int, rating int) error {
	var cardState, reps, lapses, elapsedDays, scheduledDays int
	var stability, difficulty float64
	var dueNS sql.NullString
	err := db.conn.QueryRow(`
		SELECT card_state, stability, difficulty, due, reps, lapses, elapsed_days, scheduled_days
		FROM learning_points WHERE id = ?`, pointID).Scan(
		&cardState, &stability, &difficulty, &dueNS,
		&reps, &lapses, &elapsedDays, &scheduledDays)
	if err != nil {
		return fmt.Errorf("point not found: %d", pointID)
	}

	card := fsrs.Card{
		State:         fsrs.State(cardState),
		Stability:     stability,
		Difficulty:    difficulty,
		Reps:          uint64(reps),
		Lapses:        uint64(lapses),
		ElapsedDays:   uint64(elapsedDays),
		ScheduledDays: uint64(scheduledDays),
	}
	if dueNS.Valid {
		if t, err := time.Parse("2006-01-02 15:04:05", dueNS.String); err == nil {
			card.Due = t
		}
	}

	scheduler := NewFSRSScheduler()
	now := time.Now()

	if card.State == fsrs.New && card.Stability == 0 {
		card = fsrs.NewCard()
		card.Due = now
	}

	info := scheduler.Next(card, now, fsrs.Rating(rating))
	newCard := info.Card

	cs, stab, diff, due, r, l, ed, sd := FSRSCardToPointStateFields(newCard)
	_, err = db.conn.Exec(`UPDATE learning_points SET
		card_state = ?, stability = ?, difficulty = ?, due = ?,
		reps = ?, lapses = ?, last_rating = ?,
		elapsed_days = ?, scheduled_days = ?
		WHERE id = ?`,
		cs, stab, diff, due, r, l, rating, ed, sd, pointID)
	return err
}

// SavePointReviewLog inserts a per-point review log entry.
func (db *DB) SavePointReviewLog(pointID int, topicID, sessionID, recallType string, rating int, aiFeedback string) error {
	_, err := db.conn.Exec(`
		INSERT INTO point_review_log (learning_point_id, topic_id, session_id, recall_type, rating, ai_feedback)
		VALUES (?, ?, ?, ?, ?, ?)`, pointID, topicID, sessionID, recallType, rating, aiFeedback)
	return err
}

// UndoLastPointReview removes the last review log for a point and rebuilds its FSRS state.
func (db *DB) UndoLastPointReview(pointID int) error {
	var lastID int
	err := db.conn.QueryRow(`SELECT id FROM point_review_log WHERE learning_point_id = ? ORDER BY timestamp DESC LIMIT 1`, pointID).Scan(&lastID)
	if err != nil {
		return fmt.Errorf("no review to undo for point %d", pointID)
	}
	db.conn.Exec(`DELETE FROM point_review_log WHERE id = ?`, lastID)

	// Rebuild from remaining log entries
	rows, err := db.conn.Query(`SELECT rating, timestamp FROM point_review_log WHERE learning_point_id = ? ORDER BY timestamp ASC`, pointID)
	if err != nil {
		return err
	}
	defer rows.Close()

	scheduler := NewFSRSScheduler()
	card := fsrs.NewCard()
	card.Due = time.Now()
	lastRating := 0

	for rows.Next() {
		var r int
		var ts string
		rows.Scan(&r, &ts)
		reviewTime, _ := time.Parse("2006-01-02 15:04:05", ts)
		if reviewTime.IsZero() {
			reviewTime = time.Now()
		}
		info := scheduler.Next(card, reviewTime, fsrs.Rating(r))
		card = info.Card
		lastRating = r
	}

	if lastRating == 0 {
		_, err = db.conn.Exec(`UPDATE learning_points SET
			card_state = 0, stability = 0, difficulty = 0, due = NULL,
			reps = 0, lapses = 0, last_rating = 0, elapsed_days = 0, scheduled_days = 0
			WHERE id = ?`, pointID)
		return err
	}

	cs, stab, diff, due, rp, l, ed, sd := FSRSCardToPointStateFields(card)
	_, err = db.conn.Exec(`UPDATE learning_points SET
		card_state = ?, stability = ?, difficulty = ?, due = ?,
		reps = ?, lapses = ?, last_rating = ?,
		elapsed_days = ?, scheduled_days = ?
		WHERE id = ?`,
		cs, stab, diff, due, rp, l, lastRating, ed, sd, pointID)
	return err
}

// PostponePoint reschedules a single learning point.
func (db *DB) PostponePoint(pointID int, days int) error {
	newDue := time.Now().Add(time.Duration(days) * 24 * time.Hour).Format("2006-01-02 15:04:05")
	_, err := db.conn.Exec(`UPDATE learning_points SET due = ? WHERE id = ?`, newDue, pointID)
	return err
}

// PostponeAllPoints reschedules all learning points for a topic.
func (db *DB) PostponeAllPoints(topicID string, days int) error {
	newDue := time.Now().Add(time.Duration(days) * 24 * time.Hour).Format("2006-01-02 15:04:05")
	_, err := db.conn.Exec(`UPDATE learning_points SET due = ? WHERE topic_id = ?`, newDue, topicID)
	return err
}

// GetDuePoints returns due learning points for a topic, ordered by stability.
func (db *DB) GetDuePoints(topicID string) ([]LearningPointWithState, error) {
	rows, err := db.conn.Query(`
		SELECT id, topic_id, content, source, created_at, updated_at,
		       card_state, stability, difficulty, due, reps, lapses, last_rating, elapsed_days, scheduled_days
		FROM learning_points
		WHERE topic_id = ? AND due IS NOT NULL AND due <= datetime('now')
		ORDER BY stability ASC`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPointsWithState(rows)
}

// GetLearningPointsWithState returns all learning points for a topic with FSRS state.
func (db *DB) GetLearningPointsWithState(topicID string) ([]LearningPointWithState, error) {
	rows, err := db.conn.Query(`
		SELECT id, topic_id, content, source, created_at, updated_at,
		       card_state, stability, difficulty, due, reps, lapses, last_rating, elapsed_days, scheduled_days
		FROM learning_points WHERE topic_id = ? ORDER BY id`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPointsWithState(rows)
}

func scanPointsWithState(rows *sql.Rows) ([]LearningPointWithState, error) {
	var points []LearningPointWithState
	for rows.Next() {
		var p LearningPointWithState
		var dueNS sql.NullString
		err := rows.Scan(&p.ID, &p.TopicID, &p.Content, &p.Source, &p.CreatedAt, &p.UpdatedAt,
			&p.CardState, &p.Stability, &p.Difficulty, &dueNS,
			&p.Reps, &p.Lapses, &p.LastRating, &p.ElapsedDays, &p.ScheduledDays)
		if err != nil {
			return nil, err
		}
		if dueNS.Valid {
			p.Due = &dueNS.String
		}
		p.StrengthLabel = StrengthClassification(p.Stability, p.CardState)
		points = append(points, p)
	}
	return points, rows.Err()
}

// GetDueTopicsWithPoints returns topics with any due points, aggregated.
func (db *DB) GetDueTopicsWithPoints() ([]DueTopicWithPoints, error) {
	rows, err := db.conn.Query(`
		SELECT lp.topic_id, t.name, t.chapter,
		       SUM(CASE WHEN lp.due IS NOT NULL AND lp.due <= datetime('now') THEN 1 ELSE 0 END) as due_count,
		       COUNT(*) as total_count,
		       MIN(lp.stability) as min_stability
		FROM learning_points lp
		JOIN topics t ON lp.topic_id = t.id
		GROUP BY lp.topic_id
		HAVING due_count > 0
		ORDER BY min_stability ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []DueTopicWithPoints
	for rows.Next() {
		var d DueTopicWithPoints
		rows.Scan(&d.TopicID, &d.TopicName, &d.Chapter, &d.DuePointCount, &d.TotalPoints, &d.MinStability)
		d.StrengthLabel = StrengthClassification(d.MinStability, 0)
		if d.MinStability > 0 {
			d.StrengthLabel = StrengthClassification(d.MinStability, int(fsrs.Review))
		}
		results = append(results, d)
	}
	return results, nil
}

// GetPointReviewLog returns paginated point review log entries.
func (db *DB) GetPointReviewLog(limit, offset int, topicFilter, ratingFilter, recallTypeFilter string) ([]PointReviewLogEntry, int, error) {
	where := "1=1"
	args := []interface{}{}
	if topicFilter != "" {
		where += " AND prl.topic_id = ?"
		args = append(args, topicFilter)
	}
	switch ratingFilter {
	case "again":
		where += " AND prl.rating = 1"
	case "hard":
		where += " AND prl.rating = 2"
	case "good":
		where += " AND prl.rating = 3"
	case "easy":
		where += " AND prl.rating = 4"
	}
	if recallTypeFilter != "" {
		where += " AND prl.recall_type = ?"
		args = append(args, recallTypeFilter)
	}

	var total int
	countArgs := make([]interface{}, len(args))
	copy(countArgs, args)
	db.conn.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM point_review_log prl WHERE %s", where), countArgs...).Scan(&total)

	args = append(args, limit, offset)
	rows, err := db.conn.Query(fmt.Sprintf(`
		SELECT prl.id, prl.learning_point_id, prl.topic_id, COALESCE(t.name, prl.topic_id),
		       prl.session_id, prl.recall_type, prl.rating, prl.ai_feedback, prl.timestamp,
		       COALESCE(lp.content, '')
		FROM point_review_log prl
		LEFT JOIN topics t ON prl.topic_id = t.id
		LEFT JOIN learning_points lp ON prl.learning_point_id = lp.id
		WHERE %s
		ORDER BY prl.timestamp DESC
		LIMIT ? OFFSET ?`, where), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var entries []PointReviewLogEntry
	for rows.Next() {
		var e PointReviewLogEntry
		err := rows.Scan(&e.ID, &e.LearningPointID, &e.TopicID, &e.TopicName,
			&e.SessionID, &e.RecallType, &e.Rating, &e.AIFeedback, &e.Timestamp,
			&e.PointContent)
		if err != nil {
			return nil, 0, err
		}
		entries = append(entries, e)
	}
	return entries, total, nil
}

// GetPointReviewLogForTopic returns point review log entries for a specific topic.
func (db *DB) GetPointReviewLogForTopic(topicID string) ([]PointReviewLogEntry, error) {
	rows, err := db.conn.Query(`
		SELECT prl.id, prl.learning_point_id, prl.topic_id, '',
		       prl.session_id, prl.recall_type, prl.rating, prl.ai_feedback, prl.timestamp,
		       COALESCE(lp.content, '')
		FROM point_review_log prl
		LEFT JOIN learning_points lp ON prl.learning_point_id = lp.id
		WHERE prl.topic_id = ?
		ORDER BY prl.timestamp DESC`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []PointReviewLogEntry
	for rows.Next() {
		var e PointReviewLogEntry
		err := rows.Scan(&e.ID, &e.LearningPointID, &e.TopicID, &e.TopicName,
			&e.SessionID, &e.RecallType, &e.Rating, &e.AIFeedback, &e.Timestamp,
			&e.PointContent)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// Interaction Log

func (db *DB) SaveInteractionLog(topicIDs []string, summary string) error {
	topicsJSON, _ := json.Marshal(topicIDs)
	_, err := db.conn.Exec(`
		INSERT INTO interaction_log (topic_ids, summary) VALUES (?, ?)`,
		string(topicsJSON), summary)
	return err
}

// Learning Points

func (db *DB) AddLearningPoint(topicID, content, source string) (int64, error) {
	result, err := db.conn.Exec(`
		INSERT INTO learning_points (topic_id, content, source) VALUES (?, ?, ?)`, topicID, content, source)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (db *DB) UpdateLearningPoint(id int, content string) error {
	_, err := db.conn.Exec(`
		UPDATE learning_points SET content = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, content, id)
	return err
}

func (db *DB) DeleteLearningPoint(id int) error {
	_, err := db.conn.Exec(`DELETE FROM learning_points WHERE id = ?`, id)
	return err
}

func (db *DB) MergeLearningPoints(keepID, removeID int, mergedContent string) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`UPDATE learning_points SET content = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, mergedContent, keepID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM learning_points WHERE id = ?`, removeID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) GetLearningPointsForTopic(topicID string) ([]LearningPoint, error) {
	rows, err := db.conn.Query(`
		SELECT id, topic_id, content, source, created_at, updated_at
		FROM learning_points WHERE topic_id = ? ORDER BY id`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var points []LearningPoint
	for rows.Next() {
		var p LearningPoint
		if err := rows.Scan(&p.ID, &p.TopicID, &p.Content, &p.Source, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

func (db *DB) GetRecentLearningPointChanges(limit int) ([]LearningPoint, error) {
	rows, err := db.conn.Query(`
		SELECT lp.id, lp.topic_id, lp.content, lp.source, lp.created_at, lp.updated_at,
		       COALESCE(t.name, lp.topic_id)
		FROM learning_points lp
		LEFT JOIN topics t ON lp.topic_id = t.id
		ORDER BY lp.updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var points []LearningPoint
	for rows.Next() {
		var p LearningPoint
		if err := rows.Scan(&p.ID, &p.TopicID, &p.Content, &p.Source, &p.CreatedAt, &p.UpdatedAt, &p.TopicName); err != nil {
			return nil, err
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

func (db *DB) CountLearningPointsForTopic(topicID string) int {
	var count int
	db.conn.QueryRow(`SELECT COUNT(*) FROM learning_points WHERE topic_id = ?`, topicID).Scan(&count)
	return count
}

func (db *DB) GetLearningPointCount() int {
	var count int
	db.conn.QueryRow(`SELECT COUNT(*) FROM learning_points`).Scan(&count)
	return count
}

// Chat History

func (db *DB) SaveChatMessage(role, content string) error {
	_, err := db.conn.Exec(`INSERT INTO chat_history (role, content) VALUES (?, ?)`, role, content)
	return err
}

func (db *DB) GetSessionChat(limit int) ([]ChatMessage, string, error) {
	rows, err := db.conn.Query(`
		SELECT id, role, content, timestamp FROM chat_history
		ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var all []ChatMessage
	for rows.Next() {
		var m ChatMessage
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &m.Timestamp); err != nil {
			return nil, "", err
		}
		all = append(all, m)
	}

	if len(all) == 0 {
		return nil, "", nil
	}

	// Find session boundary (2+ hour gap)
	var session []ChatMessage
	prevSummary := ""
	for i, m := range all {
		if i == 0 {
			session = append(session, m)
			continue
		}
		t1, e1 := time.Parse("2006-01-02 15:04:05", all[i-1].Timestamp)
		t2, e2 := time.Parse("2006-01-02 15:04:05", m.Timestamp)
		if e1 == nil && e2 == nil && t1.Sub(t2).Hours() > 2 {
			// Summarize previous session
			var parts []string
			for _, pm := range all[i:] {
				parts = append(parts, fmt.Sprintf("[%s]: %s", pm.Role, truncate(pm.Content, 200)))
			}
			if len(parts) > 0 {
				prevSummary = "Previous session topics: " + strings.Join(parts[:min(len(parts), 5)], " | ")
			}
			break
		}
		session = append(session, m)
	}

	// Reverse to chronological order
	for i, j := 0, len(session)-1; i < j; i, j = i+1, j-1 {
		session[i], session[j] = session[j], session[i]
	}

	return session, prevSummary, nil
}

// Config

func (db *DB) GetConfig(key string) string {
	var val string
	db.conn.QueryRow("SELECT value FROM config WHERE key = ?", key).Scan(&val)
	return val
}

func (db *DB) SetConfig(key, value string) {
	db.conn.Exec(`INSERT INTO config (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
}

// User Notes

func (db *DB) GetNotes() ([]UserNote, error) {
	rows, err := db.conn.Query("SELECT key, value, updated_at FROM user_notes ORDER BY key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var notes []UserNote
	for rows.Next() {
		var n UserNote
		if err := rows.Scan(&n.Key, &n.Value, &n.UpdatedAt); err != nil {
			return nil, err
		}
		notes = append(notes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return notes, nil
}

func (db *DB) SetNote(key, value string) error {
	_, err := db.conn.Exec(`INSERT INTO user_notes (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, key, value)
	return err
}

func (db *DB) DeleteNote(key string) error {
	_, err := db.conn.Exec("DELETE FROM user_notes WHERE key = ?", key)
	return err
}

// Stats

func (db *DB) GetTotalStats() TotalStats {
	var s TotalStats
	db.conn.QueryRow("SELECT COUNT(*) FROM topics").Scan(&s.TotalTopics)
	db.conn.QueryRow("SELECT COUNT(*) FROM topic_state WHERE times_seen > 0").Scan(&s.TopicsSeen)
	db.conn.QueryRow("SELECT COUNT(*) FROM point_review_log").Scan(&s.TotalReviews)
	db.conn.QueryRow("SELECT COUNT(*) FROM learning_points WHERE due IS NOT NULL AND due <= datetime('now')").Scan(&s.DuePoints)

	var correct, total int
	db.conn.QueryRow("SELECT COUNT(*) FROM point_review_log WHERE rating >= 3").Scan(&correct)
	db.conn.QueryRow("SELECT COUNT(*) FROM point_review_log").Scan(&total)
	if total > 0 {
		s.ReviewAccuracy = float64(correct) / float64(total)
	}

	s.Streak = db.calcStreak()
	return s
}

func (db *DB) calcStreak() int {
	rows, err := db.conn.Query(`
		SELECT DISTINCT date(timestamp) as d FROM (
			SELECT timestamp FROM point_review_log
			UNION ALL
			SELECT updated_at FROM learning_points
			UNION ALL
			SELECT timestamp FROM interaction_log
		) ORDER BY d DESC`)
	if err != nil {
		return 0
	}
	defer rows.Close()

	streak := 0
	expected := time.Now().Truncate(24 * time.Hour)
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			continue
		}
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			continue
		}
		if t.Equal(expected) || t.Equal(expected.AddDate(0, 0, -1)) {
			streak++
			expected = t.AddDate(0, 0, -1)
		} else if t.Before(expected) {
			break
		}
	}
	return streak
}

func (db *DB) GetChapterProgress() []ChapterProgress {
	topics, _ := db.GetAllTopicsWithState()
	chapterMap := map[int]*ChapterProgress{}

	for _, t := range topics {
		cp, ok := chapterMap[t.Chapter]
		if !ok {
			cp = &ChapterProgress{
				Chapter: t.Chapter,
				Name:    ChapterNames[t.Chapter],
			}
			chapterMap[t.Chapter] = cp
		}
		cp.Total++
		if t.TimesSeen > 0 {
			cp.Seen++
		}
		cp.Topics = append(cp.Topics, t)
	}

	var result []ChapterProgress
	for ch := 1; ch <= 12; ch++ {
		if cp, ok := chapterMap[ch]; ok {
			result = append(result, *cp)
		}
	}
	return result
}

func (db *DB) GetActivityHeatmap(days int) []ActivityDay {
	rows, err := db.conn.Query(`
		SELECT date(timestamp) as d, COUNT(*) as c FROM (
			SELECT timestamp FROM point_review_log
			UNION ALL
			SELECT updated_at AS timestamp FROM learning_points
			UNION ALL
			SELECT timestamp FROM interaction_log
		)
		WHERE timestamp >= date('now', ?)
		GROUP BY d ORDER BY d`, fmt.Sprintf("-%d days", days))
	if err != nil {
		return nil
	}
	defer rows.Close()

	var result []ActivityDay
	for rows.Next() {
		var a ActivityDay
		if err := rows.Scan(&a.Date, &a.Count); err != nil {
			continue
		}
		result = append(result, a)
	}
	return result
}

func (db *DB) GetContextSummary() (string, error) {
	var totalTopics, seenTopics int
	db.conn.QueryRow("SELECT COUNT(*) FROM topics").Scan(&totalTopics)
	db.conn.QueryRow("SELECT COUNT(*) FROM topic_state WHERE times_seen > 0").Scan(&seenTopics)

	var criticalPoints, weakPoints, duePoints int
	db.conn.QueryRow("SELECT COUNT(*) FROM learning_points WHERE stability > 0 AND stability < 3").Scan(&criticalPoints)
	db.conn.QueryRow("SELECT COUNT(*) FROM learning_points WHERE stability >= 3 AND stability < 14").Scan(&weakPoints)
	db.conn.QueryRow("SELECT COUNT(*) FROM learning_points WHERE due IS NOT NULL AND due <= datetime('now')").Scan(&duePoints)

	var dueTopicCount int
	db.conn.QueryRow(`SELECT COUNT(DISTINCT topic_id) FROM learning_points WHERE due IS NOT NULL AND due <= datetime('now')`).Scan(&dueTopicCount)

	var recentCorrect, recentTotal int
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE rating >= 3 AND timestamp >= date('now', '-30 days')`).Scan(&recentCorrect)
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE timestamp >= date('now', '-30 days')`).Scan(&recentTotal)

	retentionStr := "N/A"
	if recentTotal > 0 {
		retentionStr = fmt.Sprintf("%.0f%%", float64(recentCorrect)/float64(recentTotal)*100)
	}

	summary := fmt.Sprintf(`## Current Coverage
- Topics: %d/%d seen
- Due for review now: %d topics (%d points)
- Critical points (stability < 3 days): %d
- Weak points (stability 3-14 days): %d
- 30-day retention rate: %s (target: 90%%)`, seenTopics, totalTopics, dueTopicCount, duePoints, criticalPoints, weakPoints, retentionStr)

	return summary, nil
}

// FSRS-specific queries

// GetStrengthDistribution returns counts of learning points by strength classification.
func (db *DB) GetStrengthDistribution() StrengthDistribution {
	var dist StrengthDistribution
	rows, err := db.conn.Query(`SELECT card_state, stability FROM learning_points`)
	if err != nil {
		return dist
	}
	defer rows.Close()
	for rows.Next() {
		var cardState int
		var stability float64
		rows.Scan(&cardState, &stability)
		switch StrengthClassification(stability, cardState) {
		case "new":
			dist.New++
		case "critical":
			dist.Critical++
		case "weak":
			dist.Weak++
		case "moderate":
			dist.Moderate++
		case "strong":
			dist.Strong++
		}
	}
	return dist
}

// GetMasteryScore calculates the composite DDIA mastery metric from point-level data.
func (db *DB) GetMasteryScore() MasteryScore {
	var totalTopics, seenCount int
	db.conn.QueryRow("SELECT COUNT(*) FROM topics").Scan(&totalTopics)
	db.conn.QueryRow("SELECT COUNT(*) FROM topic_state WHERE times_seen > 0").Scan(&seenCount)
	if totalTopics == 0 {
		return MasteryScore{}
	}

	// Coverage (30%): topics seen / total
	coverage := float64(seenCount) / float64(totalTopics)

	// Strength (25%): normalized average stability from learning points
	var avgStability sql.NullFloat64
	db.conn.QueryRow(`SELECT AVG(stability) FROM learning_points WHERE stability > 0`).Scan(&avgStability)
	strength := 0.0
	if avgStability.Valid {
		strength = min(avgStability.Float64/60.0, 1.0)
	}

	// Retention (25%): 30-day point review success rate
	var recentCorrect, recentTotal int
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE rating >= 3 AND timestamp >= date('now', '-30 days')`).Scan(&recentCorrect)
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE timestamp >= date('now', '-30 days')`).Scan(&recentTotal)
	retention := 0.0
	if recentTotal > 0 {
		retention = float64(recentCorrect) / float64(recentTotal)
	}

	// Recency (20%): % of learning points not overdue
	var totalPoints, overduePoints int
	db.conn.QueryRow(`SELECT COUNT(*) FROM learning_points WHERE stability > 0`).Scan(&totalPoints)
	db.conn.QueryRow(`SELECT COUNT(*) FROM learning_points WHERE due IS NOT NULL AND due < datetime('now') AND stability > 0`).Scan(&overduePoints)
	recency := 0.0
	if totalPoints > 0 {
		recency = float64(totalPoints-overduePoints) / float64(totalPoints)
	}

	overall := (coverage*30 + strength*25 + retention*25 + recency*20)
	colorClass := "red"
	if overall >= 70 {
		colorClass = "green"
	} else if overall >= 40 {
		colorClass = "yellow"
	}

	return MasteryScore{
		Overall:    overall,
		Coverage:   coverage * 100,
		Strength:   strength * 100,
		Retention:  retention * 100,
		Recency:    recency * 100,
		ColorClass: colorClass,
	}
}

// GetDueTopics returns topics with due learning points, ordered by urgency.
func (db *DB) GetDueTopics() []DueTopicSummary {
	rows, err := db.conn.Query(`
		SELECT t.id, t.name, t.chapter, t.section_start, MIN(CASE WHEN lp.stability > 0 THEN lp.stability END) as min_stability,
		       SUM(CASE WHEN lp.due IS NOT NULL AND lp.due <= datetime('now') THEN 1 ELSE 0 END) as due_count
		FROM topics t
		JOIN learning_points lp ON t.id = lp.topic_id
		GROUP BY t.id
		HAVING due_count > 0
		ORDER BY min_stability ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var results []DueTopicSummary
	for rows.Next() {
		var d DueTopicSummary
		var dueCount int
		rows.Scan(&d.TopicID, &d.TopicName, &d.Chapter, &d.SectionStart, &d.Stability, &dueCount)
		if d.Stability > 0 {
			d.StrengthLabel = StrengthClassification(d.Stability, int(fsrs.Review))
		} else {
			d.StrengthLabel = StrengthClassification(d.Stability, int(fsrs.New))
		}
		d.DuePointCount = dueCount
		results = append(results, d)
	}
	return results
}

// GetReviewForecast returns a 30-day forecast of expected daily point review counts.
func (db *DB) GetReviewForecast() []ReviewForecastDay {
	now := time.Now().Truncate(24 * time.Hour)
	var forecast []ReviewForecastDay

	for i := 0; i < 30; i++ {
		day := now.AddDate(0, 0, i)
		dayStart := day.Format("2006-01-02 00:00:00")
		dayEnd := day.AddDate(0, 0, 1).Format("2006-01-02 00:00:00")

		var count int
		db.conn.QueryRow(`
			SELECT COUNT(*) FROM learning_points
			WHERE due IS NOT NULL AND due >= ? AND due < ?`, dayStart, dayEnd).Scan(&count)

		if i == 0 {
			var overdue int
			db.conn.QueryRow(`
				SELECT COUNT(*) FROM learning_points
				WHERE due IS NOT NULL AND due < ?`, dayStart).Scan(&overdue)
			count += overdue
		}

		colorClass := "green"
		if count > 20 {
			colorClass = "red"
		} else if count > 10 {
			colorClass = "yellow"
		}

		forecast = append(forecast, ReviewForecastDay{
			Date:       day.Format("2006-01-02"),
			Count:      count,
			ColorClass: colorClass,
		})
	}
	return forecast
}

// GetRetentionRate returns the 30-day retention rate as a percentage.
func (db *DB) GetRetentionRate() (float64, int) {
	var correct, total int
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE rating >= 3 AND timestamp >= date('now', '-30 days')`).Scan(&correct)
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE timestamp >= date('now', '-30 days')`).Scan(&total)
	if total == 0 {
		return 0, 0
	}
	return float64(correct) / float64(total) * 100, total
}

// Burnout detection

type BurnoutIndicators struct {
	ReviewsLast7d         int
	AccuracyLast7d        float64
	MissedDays            int
	LearningPointsLast7d  int
}

func (db *DB) GetBurnoutIndicators() BurnoutIndicators {
	var b BurnoutIndicators

	var correct int
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE timestamp >= date('now', '-7 days')`).Scan(&b.ReviewsLast7d)
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE rating >= 3 AND timestamp >= date('now', '-7 days')`).Scan(&correct)
	if b.ReviewsLast7d > 0 {
		b.AccuracyLast7d = float64(correct) / float64(b.ReviewsLast7d)
	}

	db.conn.QueryRow(`SELECT COUNT(*) FROM learning_points WHERE updated_at >= date('now', '-7 days')`).Scan(&b.LearningPointsLast7d)

	var activeDays int
	db.conn.QueryRow(`
		SELECT COUNT(DISTINCT date(timestamp)) FROM (
			SELECT timestamp FROM point_review_log WHERE timestamp >= date('now', '-7 days')
			UNION ALL
			SELECT updated_at AS timestamp FROM learning_points WHERE updated_at >= date('now', '-7 days')
			UNION ALL
			SELECT timestamp FROM interaction_log WHERE timestamp >= date('now', '-7 days')
		)`).Scan(&activeDays)
	b.MissedDays = 7 - activeDays

	return b
}

// Weekly review summary for dashboard

type WeeklyReviewSummary struct {
	ReviewsThisWeek int
	CorrectThisWeek int
	TopicsCovered   int
}

func (db *DB) GetWeeklyReviewSummary() WeeklyReviewSummary {
	var s WeeklyReviewSummary
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE timestamp >= date('now', 'weekday 0', '-7 days')`).Scan(&s.ReviewsThisWeek)
	db.conn.QueryRow(`SELECT COUNT(*) FROM point_review_log WHERE rating >= 3 AND timestamp >= date('now', 'weekday 0', '-7 days')`).Scan(&s.CorrectThisWeek)
	db.conn.QueryRow(`SELECT COUNT(DISTINCT topic_id) FROM point_review_log WHERE timestamp >= date('now', 'weekday 0', '-7 days')`).Scan(&s.TopicsCovered)
	return s
}

// Helpers

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "..."
}

// GetRecentReviewSessions returns the N most recent review sessions for the dashboard.
func (db *DB) GetRecentReviewSessions(limit int) []RecentReviewSession {
	rows, err := db.conn.Query(`
		SELECT prl.session_id, prl.topic_id,
			   COALESCE((SELECT name FROM topics WHERE id = prl.topic_id), prl.topic_id) as topic_name,
			   MIN(prl.timestamp) as ts,
			   COUNT(*) as point_count,
			   SUM(CASE WHEN prl.rating >= 3 THEN 1 ELSE 0 END) as good,
			   SUM(CASE WHEN prl.rating <= 2 THEN 1 ELSE 0 END) as weak,
			   COALESCE(rs.overall_quality, '') as overall_quality
		FROM point_review_log prl
		LEFT JOIN review_sessions rs ON rs.session_id = prl.session_id
		GROUP BY prl.session_id
		ORDER BY ts DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var results []RecentReviewSession
	for rows.Next() {
		var s RecentReviewSession
		rows.Scan(&s.SessionID, &s.TopicID, &s.TopicName, &s.Timestamp, &s.PointCount, &s.Good, &s.Weak, &s.OverallQuality)
		results = append(results, s)
	}
	return results
}

// GetReviewSessions returns paginated review sessions with their entries.
func (db *DB) GetReviewSessions(limit, offset int, topicFilter string) ([]ReviewSession, int, error) {
	// Count distinct sessions
	var total int
	if topicFilter != "" {
		db.conn.QueryRow(`SELECT COUNT(DISTINCT session_id) FROM point_review_log WHERE topic_id = ?`, topicFilter).Scan(&total)
	} else {
		db.conn.QueryRow(`SELECT COUNT(DISTINCT session_id) FROM point_review_log`).Scan(&total)
	}

	// Get session summaries
	var query string
	var args []interface{}
	if topicFilter != "" {
		query = `SELECT prl.session_id, prl.topic_id,
				COALESCE((SELECT name FROM topics WHERE id = prl.topic_id), prl.topic_id) as topic_name,
				MIN(prl.timestamp) as ts,
				COUNT(*) as entry_count,
				SUM(CASE WHEN prl.recall_type = 'unprompted' THEN 1 ELSE 0 END) as unprompted,
				SUM(CASE WHEN prl.recall_type = 'nudged' THEN 1 ELSE 0 END) as nudged,
				SUM(CASE WHEN prl.recall_type = 'missed' THEN 1 ELSE 0 END) as missed,
				SUM(CASE WHEN prl.rating >= 3 THEN 1 ELSE 0 END) as good,
				SUM(CASE WHEN prl.rating <= 2 THEN 1 ELSE 0 END) as weak,
				COALESCE(rs.overall_quality, '') as overall_quality,
				COALESCE(rs.ai_summary, '') as ai_summary
			FROM point_review_log prl
			LEFT JOIN review_sessions rs ON rs.session_id = prl.session_id
			WHERE prl.topic_id = ?
			GROUP BY prl.session_id
			ORDER BY ts DESC
			LIMIT ? OFFSET ?`
		args = []interface{}{topicFilter, limit, offset}
	} else {
		query = `SELECT prl.session_id, prl.topic_id,
				COALESCE((SELECT name FROM topics WHERE id = prl.topic_id), prl.topic_id) as topic_name,
				MIN(prl.timestamp) as ts,
				COUNT(*) as entry_count,
				SUM(CASE WHEN prl.recall_type = 'unprompted' THEN 1 ELSE 0 END) as unprompted,
				SUM(CASE WHEN prl.recall_type = 'nudged' THEN 1 ELSE 0 END) as nudged,
				SUM(CASE WHEN prl.recall_type = 'missed' THEN 1 ELSE 0 END) as missed,
				SUM(CASE WHEN prl.rating >= 3 THEN 1 ELSE 0 END) as good,
				SUM(CASE WHEN prl.rating <= 2 THEN 1 ELSE 0 END) as weak,
				COALESCE(rs.overall_quality, '') as overall_quality,
				COALESCE(rs.ai_summary, '') as ai_summary
			FROM point_review_log prl
			LEFT JOIN review_sessions rs ON rs.session_id = prl.session_id
			GROUP BY prl.session_id
			ORDER BY ts DESC
			LIMIT ? OFFSET ?`
		args = []interface{}{limit, offset}
	}

	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, total, err
	}
	defer rows.Close()

	var sessions []ReviewSession
	for rows.Next() {
		var s ReviewSession
		rows.Scan(&s.SessionID, &s.TopicID, &s.TopicName, &s.Timestamp,
			&s.EntryCount, &s.Unprompted, &s.Nudged, &s.Missed, &s.Good, &s.Weak,
			&s.OverallQuality, &s.AISummary)
		sessions = append(sessions, s)
	}

	// Fetch entries for each session
	for i := range sessions {
		eRows, err := db.conn.Query(`
			SELECT prl.id, prl.learning_point_id, prl.topic_id, COALESCE(t.name, prl.topic_id),
				   prl.session_id, prl.recall_type, prl.rating, prl.ai_feedback, prl.timestamp,
				   COALESCE(lp.content, '')
			FROM point_review_log prl
			LEFT JOIN topics t ON prl.topic_id = t.id
			LEFT JOIN learning_points lp ON prl.learning_point_id = lp.id
			WHERE prl.session_id = ?
			ORDER BY prl.timestamp ASC`, sessions[i].SessionID)
		if err != nil {
			continue
		}
		for eRows.Next() {
			var e PointReviewLogEntry
			eRows.Scan(&e.ID, &e.LearningPointID, &e.TopicID, &e.TopicName,
				&e.SessionID, &e.RecallType, &e.Rating, &e.AIFeedback, &e.Timestamp,
				&e.PointContent)
			sessions[i].Entries = append(sessions[i].Entries, e)
		}
		eRows.Close()
	}

	return sessions, total, nil
}
