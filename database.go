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
		last_quiz DATETIME,
		quiz_correct INTEGER DEFAULT 0,
		quiz_total INTEGER DEFAULT 0,
		sr_weight REAL DEFAULT 1.0,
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

	CREATE TABLE IF NOT EXISTS quiz_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		topic_id TEXT REFERENCES topics(id),
		question TEXT NOT NULL,
		user_answer TEXT,
		correct INTEGER DEFAULT 0,
		rating INTEGER DEFAULT 0,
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
		SELECT topic_id, times_seen, quiz_correct, quiz_total, last_seen
		FROM topic_state WHERE times_seen > 0 AND stability = 0`)
	if err != nil {
		return
	}
	defer rows.Close()

	scheduler := NewFSRSScheduler()
	now := time.Now()

	for rows.Next() {
		var topicID string
		var timesSeen, quizCorrect, quizTotal int
		var lastSeen *string
		rows.Scan(&topicID, &timesSeen, &quizCorrect, &quizTotal, &lastSeen)

		card := fsrs.NewCard()
		card.Due = now

		// Simulate review history to seed reasonable FSRS state
		accuracy := 0.5
		if quizTotal > 0 {
			accuracy = float64(quizCorrect) / float64(quizTotal)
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
		cardState, stability, difficulty, due, reps, lapses, elapsedDays, scheduledDays := FSRSCardToTopicStateFields(card)
		db.conn.Exec(`UPDATE topic_state SET
			card_state = ?, stability = ?, difficulty = ?, due = ?,
			reps = ?, lapses = ?, elapsed_days = ?, scheduled_days = ?,
			sr_weight = ?
			WHERE topic_id = ?`,
			cardState, stability, difficulty, due, reps, lapses, elapsedDays, scheduledDays,
			stabilityToWeight(stability), topicID)
	}
}

// stabilityToWeight converts FSRS stability to a backwards-compatible sr_weight.
// Higher stability = lower weight (less urgency).
func stabilityToWeight(stability float64) float64 {
	if stability <= 0 {
		return 5.0
	}
	if stability < 1 {
		return 4.0
	}
	if stability < 3 {
		return 3.0
	}
	if stability < 14 {
		return 2.0
	}
	if stability < 60 {
		return 1.0
	}
	return 0.5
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
		INSERT OR IGNORE INTO topic_state (topic_id, sr_weight, card_state, stability, difficulty)
		VALUES (?, 5.0, 0, 0, 0)`, topicID)
	return err
}

func (db *DB) GetAllTopicsWithState() ([]TopicWithState, error) {
	rows, err := db.conn.Query(`
		SELECT t.id, t.name, t.chapter, t.section_start, t.section_end, t.related_topics, t.sort_order,
			   COALESCE(ts.last_seen, ''), ts.times_seen, COALESCE(ts.last_quiz, ''),
			   ts.quiz_correct, ts.quiz_total, ts.sr_weight,
			   ts.card_state, ts.stability, ts.difficulty, COALESCE(ts.due, ''),
			   ts.reps, ts.lapses, ts.last_rating, ts.elapsed_days, ts.scheduled_days
		FROM topics t
		LEFT JOIN topic_state ts ON t.id = ts.topic_id
		ORDER BY t.sort_order`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []TopicWithState
	for rows.Next() {
		var tw TopicWithState
		var lastSeen, lastQuiz, due string
		err := rows.Scan(&tw.ID, &tw.Name, &tw.Chapter, &tw.SectionStart, &tw.SectionEnd,
			&tw.RelatedTopics, &tw.SortOrder,
			&lastSeen, &tw.TimesSeen, &lastQuiz,
			&tw.QuizCorrect, &tw.QuizTotal, &tw.SRWeight,
			&tw.CardState, &tw.Stability, &tw.Difficulty, &due,
			&tw.Reps, &tw.Lapses, &tw.LastRating, &tw.ElapsedDays, &tw.ScheduledDays)
		if err != nil {
			return nil, err
		}
		if lastSeen != "" {
			tw.TopicState.LastSeen = &lastSeen
		}
		if lastQuiz != "" {
			tw.TopicState.LastQuiz = &lastQuiz
		}
		if due != "" {
			tw.TopicState.Due = &due
		}
		tw.TopicState.TopicID = tw.Topic.ID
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
	var lastSeen, lastQuiz, due string
	err := db.conn.QueryRow(`
		SELECT t.id, t.name, t.chapter, t.section_start, t.section_end, t.related_topics, t.sort_order,
			   COALESCE(ts.last_seen, ''), ts.times_seen, COALESCE(ts.last_quiz, ''),
			   ts.quiz_correct, ts.quiz_total, ts.sr_weight,
			   ts.card_state, ts.stability, ts.difficulty, COALESCE(ts.due, ''),
			   ts.reps, ts.lapses, ts.last_rating, ts.elapsed_days, ts.scheduled_days
		FROM topics t
		LEFT JOIN topic_state ts ON t.id = ts.topic_id
		WHERE t.id = ?`, topicID).Scan(
		&tw.ID, &tw.Name, &tw.Chapter, &tw.SectionStart, &tw.SectionEnd,
		&tw.RelatedTopics, &tw.SortOrder,
		&lastSeen, &tw.TimesSeen, &lastQuiz,
		&tw.QuizCorrect, &tw.QuizTotal, &tw.SRWeight,
		&tw.CardState, &tw.Stability, &tw.Difficulty, &due,
		&tw.Reps, &tw.Lapses, &tw.LastRating, &tw.ElapsedDays, &tw.ScheduledDays)
	if err != nil {
		return nil, err
	}
	if lastSeen != "" {
		tw.TopicState.LastSeen = &lastSeen
	}
	if lastQuiz != "" {
		tw.TopicState.LastQuiz = &lastQuiz
	}
	if due != "" {
		tw.TopicState.Due = &due
	}
	tw.TopicState.TopicID = tw.Topic.ID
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

// RecordReview records a review with an FSRS rating and updates the card state.
func (db *DB) RecordReview(topicID string, rating int) error {
	// Get current FSRS card state
	ts, err := db.getTopicState(topicID)
	if err != nil {
		return err
	}

	card := TopicStateToFSRSCard(*ts)
	scheduler := NewFSRSScheduler()
	now := time.Now()

	// If this is a brand new card, set up initial state
	if card.State == fsrs.New {
		card = fsrs.NewCard()
		card.Due = now
	}

	info := scheduler.Next(card, now, fsrs.Rating(rating))
	newCard := info.Card

	cardState, stability, difficulty, due, reps, lapses, elapsedDays, scheduledDays := FSRSCardToTopicStateFields(newCard)

	// Update quiz stats
	quizCorrect := 0
	if rating >= int(fsrs.Good) {
		quizCorrect = 1
	}

	_, err = db.conn.Exec(`
		UPDATE topic_state SET
			last_quiz = CURRENT_TIMESTAMP,
			last_seen = CURRENT_TIMESTAMP,
			times_seen = times_seen + 1,
			quiz_correct = quiz_correct + ?,
			quiz_total = quiz_total + 1,
			card_state = ?, stability = ?, difficulty = ?, due = ?,
			reps = ?, lapses = ?, last_rating = ?,
			elapsed_days = ?, scheduled_days = ?,
			sr_weight = ?
		WHERE topic_id = ?`,
		quizCorrect,
		cardState, stability, difficulty, due,
		reps, lapses, rating,
		elapsedDays, scheduledDays,
		stabilityToWeight(stability),
		topicID)
	return err
}

// PostponeReview reschedules a topic to tomorrow.
func (db *DB) PostponeReview(topicID string) error {
	tomorrow := time.Now().Add(24 * time.Hour).Format("2006-01-02 15:04:05")
	_, err := db.conn.Exec(`UPDATE topic_state SET due = ? WHERE topic_id = ?`, tomorrow, topicID)
	return err
}

// UndoLastReview reverts the last review for a topic (restores previous FSRS state).
// This is a simplified undo that re-derives state from the quiz log.
func (db *DB) UndoLastReview(topicID string) error {
	// Delete the most recent quiz log entry
	var lastID int
	err := db.conn.QueryRow(`SELECT id FROM quiz_log WHERE topic_id = ? ORDER BY timestamp DESC LIMIT 1`, topicID).Scan(&lastID)
	if err != nil {
		return fmt.Errorf("no review to undo")
	}
	db.conn.Exec(`DELETE FROM quiz_log WHERE id = ?`, lastID)

	// Rebuild FSRS state from remaining quiz log entries
	rows, err := db.conn.Query(`SELECT rating, timestamp FROM quiz_log WHERE topic_id = ? ORDER BY timestamp ASC`, topicID)
	if err != nil {
		return err
	}
	defer rows.Close()

	scheduler := NewFSRSScheduler()
	card := fsrs.NewCard()
	card.Due = time.Now()

	quizCorrect := 0
	quizTotal := 0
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
		quizTotal++
		if r >= int(fsrs.Good) {
			quizCorrect++
		}
		lastRating = r
	}

	if quizTotal == 0 {
		// No reviews left, reset to new state
		_, err = db.conn.Exec(`UPDATE topic_state SET
			quiz_correct = 0, quiz_total = 0,
			card_state = 0, stability = 0, difficulty = 0, due = NULL,
			reps = 0, lapses = 0, last_rating = 0, elapsed_days = 0, scheduled_days = 0,
			sr_weight = 5.0
			WHERE topic_id = ?`, topicID)
		return err
	}

	cardState, stability, difficulty, due, reps, lapses, elapsedDays, scheduledDays := FSRSCardToTopicStateFields(card)
	_, err = db.conn.Exec(`UPDATE topic_state SET
		quiz_correct = ?, quiz_total = ?,
		card_state = ?, stability = ?, difficulty = ?, due = ?,
		reps = ?, lapses = ?, last_rating = ?, elapsed_days = ?, scheduled_days = ?,
		sr_weight = ?
		WHERE topic_id = ?`,
		quizCorrect, quizTotal,
		cardState, stability, difficulty, due,
		reps, lapses, lastRating, elapsedDays, scheduledDays,
		stabilityToWeight(stability),
		topicID)
	return err
}

func (db *DB) getTopicState(topicID string) (*TopicState, error) {
	var ts TopicState
	var lastSeen, lastQuiz, due sql.NullString
	err := db.conn.QueryRow(`
		SELECT topic_id, last_seen, times_seen, last_quiz, quiz_correct, quiz_total, sr_weight,
			   card_state, stability, difficulty, due, reps, lapses, last_rating, elapsed_days, scheduled_days
		FROM topic_state WHERE topic_id = ?`, topicID).Scan(
		&ts.TopicID, &lastSeen, &ts.TimesSeen, &lastQuiz, &ts.QuizCorrect, &ts.QuizTotal, &ts.SRWeight,
		&ts.CardState, &ts.Stability, &ts.Difficulty, &due, &ts.Reps, &ts.Lapses, &ts.LastRating,
		&ts.ElapsedDays, &ts.ScheduledDays)
	if err != nil {
		return nil, err
	}
	if lastSeen.Valid {
		ts.LastSeen = &lastSeen.String
	}
	if lastQuiz.Valid {
		ts.LastQuiz = &lastQuiz.String
	}
	if due.Valid {
		ts.Due = &due.String
	}
	return &ts, nil
}

// RecordQuiz is kept for backward compatibility but now also uses FSRS rating.
func (db *DB) RecordQuiz(topicID string, correct bool) error {
	rating := int(fsrs.Good)
	if !correct {
		rating = int(fsrs.Again)
	}
	return db.RecordReview(topicID, rating)
}

// Quiz Log

func (db *DB) SaveQuizLog(topicID, question, userAnswer string, correct bool, aiFeedback string) error {
	correctInt := 0
	if correct {
		correctInt = 1
	}
	rating := int(fsrs.Good)
	if !correct {
		rating = int(fsrs.Again)
	}
	_, err := db.conn.Exec(`
		INSERT INTO quiz_log (topic_id, question, user_answer, correct, rating, ai_feedback)
		VALUES (?, ?, ?, ?, ?, ?)`, topicID, question, userAnswer, correctInt, rating, aiFeedback)
	return err
}

// SaveQuizLogWithRating saves a quiz log entry with an explicit FSRS rating.
func (db *DB) SaveQuizLogWithRating(topicID, question, recalledText string, rating int, aiFeedback string) error {
	correct := 0
	if rating >= int(fsrs.Good) {
		correct = 1
	}
	_, err := db.conn.Exec(`
		INSERT INTO quiz_log (topic_id, question, user_answer, correct, rating, ai_feedback)
		VALUES (?, ?, ?, ?, ?, ?)`, topicID, question, recalledText, correct, rating, aiFeedback)
	return err
}

func (db *DB) GetQuizLog(limit, offset int, topicFilter string, resultFilter string) ([]QuizLogEntry, int, error) {
	where := "1=1"
	args := []interface{}{}
	if topicFilter != "" {
		where += " AND ql.topic_id = ?"
		args = append(args, topicFilter)
	}
	if resultFilter == "correct" {
		where += " AND ql.correct = 1"
	} else if resultFilter == "incorrect" {
		where += " AND ql.correct = 0"
	} else if resultFilter == "again" {
		where += " AND ql.rating = 1"
	} else if resultFilter == "hard" {
		where += " AND ql.rating = 2"
	} else if resultFilter == "good" {
		where += " AND ql.rating = 3"
	} else if resultFilter == "easy" {
		where += " AND ql.rating = 4"
	}

	var total int
	countArgs := make([]interface{}, len(args))
	copy(countArgs, args)
	db.conn.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM quiz_log ql WHERE %s", where), countArgs...).Scan(&total)

	args = append(args, limit, offset)
	rows, err := db.conn.Query(fmt.Sprintf(`
		SELECT ql.id, ql.topic_id, ql.question, ql.user_answer, ql.correct, ql.rating, ql.ai_feedback, ql.timestamp,
			   COALESCE(t.name, ql.topic_id)
		FROM quiz_log ql
		LEFT JOIN topics t ON ql.topic_id = t.id
		WHERE %s
		ORDER BY ql.timestamp DESC
		LIMIT ? OFFSET ?`, where), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var entries []QuizLogEntry
	for rows.Next() {
		var e QuizLogEntry
		var correct int
		err := rows.Scan(&e.ID, &e.TopicID, &e.Question, &e.UserAnswer, &correct, &e.Rating, &e.AIFeedback, &e.Timestamp, &e.TopicName)
		if err != nil {
			return nil, 0, err
		}
		e.Correct = correct == 1
		entries = append(entries, e)
	}
	return entries, total, nil
}

func (db *DB) GetQuizLogForTopic(topicID string) ([]QuizLogEntry, error) {
	rows, err := db.conn.Query(`
		SELECT id, topic_id, question, user_answer, correct, rating, ai_feedback, timestamp
		FROM quiz_log WHERE topic_id = ? ORDER BY timestamp DESC`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []QuizLogEntry
	for rows.Next() {
		var e QuizLogEntry
		var correct int
		err := rows.Scan(&e.ID, &e.TopicID, &e.Question, &e.UserAnswer, &correct, &e.Rating, &e.AIFeedback, &e.Timestamp)
		if err != nil {
			return nil, err
		}
		e.Correct = correct == 1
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
	db.conn.QueryRow("SELECT COUNT(*) FROM quiz_log").Scan(&s.TotalQuizzes)
	db.conn.QueryRow("SELECT COUNT(*) FROM learning_points").Scan(&s.TotalLearningPoints)

	var correct, total int
	db.conn.QueryRow("SELECT COALESCE(SUM(quiz_correct), 0), COALESCE(SUM(quiz_total), 0) FROM topic_state").Scan(&correct, &total)
	if total > 0 {
		s.QuizAccuracy = float64(correct) / float64(total)
	}

	// Calculate streak
	s.Streak = db.calcStreak()
	return s
}

func (db *DB) calcStreak() int {
	rows, err := db.conn.Query(`
		SELECT DISTINCT date(timestamp) as d FROM (
			SELECT timestamp FROM quiz_log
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
		cp.AvgWeight += t.SRWeight
		cp.Topics = append(cp.Topics, t)
	}

	var result []ChapterProgress
	for ch := 1; ch <= 12; ch++ {
		if cp, ok := chapterMap[ch]; ok {
			if cp.Total > 0 {
				cp.AvgWeight /= float64(cp.Total)
			}
			result = append(result, *cp)
		}
	}
	return result
}

func (db *DB) GetActivityHeatmap(days int) []ActivityDay {
	rows, err := db.conn.Query(`
		SELECT date(timestamp) as d, COUNT(*) as c FROM (
			SELECT timestamp FROM quiz_log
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

	var criticalCount, weakCount, dueCount int
	db.conn.QueryRow("SELECT COUNT(*) FROM topic_state WHERE stability > 0 AND stability < 3").Scan(&criticalCount)
	db.conn.QueryRow("SELECT COUNT(*) FROM topic_state WHERE stability >= 3 AND stability < 14").Scan(&weakCount)
	db.conn.QueryRow("SELECT COUNT(*) FROM topic_state WHERE due IS NOT NULL AND due <= datetime('now')").Scan(&dueCount)

	var recentCorrect, recentTotal int
	db.conn.QueryRow(`SELECT COALESCE(SUM(correct), 0), COUNT(*)
		FROM quiz_log WHERE timestamp >= date('now', '-30 days')`).Scan(&recentCorrect, &recentTotal)

	retentionStr := "N/A"
	if recentTotal > 0 {
		retentionStr = fmt.Sprintf("%.0f%%", float64(recentCorrect)/float64(recentTotal)*100)
	}

	summary := fmt.Sprintf(`## Current Coverage
- Topics: %d/%d seen
- Due for review now: %d topics
- Critical (stability < 3 days): %d topics
- Weak (stability 3-14 days): %d topics
- 30-day retention rate: %s (target: 90%%)`, seenTopics, totalTopics, dueCount, criticalCount, weakCount, retentionStr)

	return summary, nil
}

// FSRS-specific queries

// GetStrengthDistribution returns counts of topics by strength classification.
func (db *DB) GetStrengthDistribution() StrengthDistribution {
	topics, _ := db.GetAllTopicsWithState()
	var dist StrengthDistribution
	for _, t := range topics {
		switch t.StrengthLabel {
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

// GetMasteryScore calculates the composite DDIA mastery metric.
func (db *DB) GetMasteryScore() MasteryScore {
	topics, _ := db.GetAllTopicsWithState()
	totalTopics := len(topics)
	if totalTopics == 0 {
		return MasteryScore{}
	}

	// Coverage (30%): topics seen / total
	seenCount := 0
	for _, t := range topics {
		if t.TimesSeen > 0 {
			seenCount++
		}
	}
	coverage := float64(seenCount) / float64(totalTopics)

	// Strength (25%): normalized average stability
	totalStability := 0.0
	stableCount := 0
	for _, t := range topics {
		if t.TimesSeen > 0 {
			totalStability += t.Stability
			stableCount++
		}
	}
	strength := 0.0
	if stableCount > 0 {
		avgStability := totalStability / float64(stableCount)
		// Normalize: 0 days = 0%, 60+ days = 100%
		strength = min(avgStability/60.0, 1.0)
	}

	// Retention (25%): 30-day quiz success rate
	var recentCorrect, recentTotal int
	db.conn.QueryRow(`SELECT COALESCE(SUM(correct), 0), COUNT(*)
		FROM quiz_log WHERE timestamp >= date('now', '-30 days')`).Scan(&recentCorrect, &recentTotal)
	retention := 0.0
	if recentTotal > 0 {
		retention = float64(recentCorrect) / float64(recentTotal)
	}

	// Recency (20%): % of seen topics reviewed within their due window
	now := time.Now()
	withinDue := 0
	for _, t := range topics {
		if t.TimesSeen == 0 {
			continue
		}
		if t.Due == nil {
			withinDue++ // no due date = not overdue
			continue
		}
		dueTime, err := time.Parse("2006-01-02 15:04:05", *t.Due)
		if err != nil {
			continue
		}
		if now.Before(dueTime) || now.Sub(dueTime).Hours() < 24 {
			withinDue++
		}
	}
	recency := 0.0
	if seenCount > 0 {
		recency = float64(withinDue) / float64(seenCount)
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

// GetDueTopics returns topics that are currently due for review, ordered by urgency.
func (db *DB) GetDueTopics() []DueTopicSummary {
	rows, err := db.conn.Query(`
		SELECT t.id, t.name, t.chapter, t.section_start, ts.stability, ts.card_state
		FROM topics t
		JOIN topic_state ts ON t.id = ts.topic_id
		WHERE ts.due IS NOT NULL AND ts.due <= datetime('now')
		ORDER BY ts.stability ASC, ts.due ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var results []DueTopicSummary
	for rows.Next() {
		var d DueTopicSummary
		var cardState int
		rows.Scan(&d.TopicID, &d.TopicName, &d.Chapter, &d.SectionStart, &d.Stability, &cardState)
		d.StrengthLabel = StrengthClassification(d.Stability, cardState)
		results = append(results, d)
	}
	return results
}

// GetReviewForecast returns a 30-day forecast of expected daily review counts.
func (db *DB) GetReviewForecast() []ReviewForecastDay {
	now := time.Now().Truncate(24 * time.Hour)
	var forecast []ReviewForecastDay

	for i := 0; i < 30; i++ {
		day := now.AddDate(0, 0, i)
		dayStart := day.Format("2006-01-02 00:00:00")
		dayEnd := day.AddDate(0, 0, 1).Format("2006-01-02 00:00:00")

		var count int
		db.conn.QueryRow(`
			SELECT COUNT(*) FROM topic_state
			WHERE due IS NOT NULL AND due >= ? AND due < ?`, dayStart, dayEnd).Scan(&count)

		// Also count overdue topics on day 0
		if i == 0 {
			var overdue int
			db.conn.QueryRow(`
				SELECT COUNT(*) FROM topic_state
				WHERE due IS NOT NULL AND due < ?`, dayStart).Scan(&overdue)
			count += overdue
		}

		colorClass := "green"
		if count > 8 {
			colorClass = "red"
		} else if count > 3 {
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
	db.conn.QueryRow(`SELECT COALESCE(SUM(correct), 0), COUNT(*)
		FROM quiz_log WHERE timestamp >= date('now', '-30 days')`).Scan(&correct, &total)
	if total == 0 {
		return 0, 0
	}
	return float64(correct) / float64(total) * 100, total
}

// Burnout detection

type BurnoutIndicators struct {
	QuizzesLast7d         int
	AccuracyLast7d        float64
	MissedDays            int
	LearningPointsLast7d  int
}

func (db *DB) GetBurnoutIndicators() BurnoutIndicators {
	var b BurnoutIndicators

	// Quizzes and accuracy in last 7 days
	var correct int
	db.conn.QueryRow(`SELECT COUNT(*), COALESCE(SUM(correct), 0)
		FROM quiz_log WHERE timestamp >= date('now', '-7 days')`).Scan(&b.QuizzesLast7d, &correct)
	if b.QuizzesLast7d > 0 {
		b.AccuracyLast7d = float64(correct) / float64(b.QuizzesLast7d)
	}

	// Learning point changes in last 7 days
	db.conn.QueryRow(`SELECT COUNT(*) FROM learning_points WHERE updated_at >= date('now', '-7 days')`).Scan(&b.LearningPointsLast7d)

	// Missed days in last 7 (days with zero activity)
	var activeDays int
	db.conn.QueryRow(`
		SELECT COUNT(DISTINCT date(timestamp)) FROM (
			SELECT timestamp FROM quiz_log WHERE timestamp >= date('now', '-7 days')
			UNION ALL
			SELECT updated_at AS timestamp FROM learning_points WHERE updated_at >= date('now', '-7 days')
			UNION ALL
			SELECT timestamp FROM interaction_log WHERE timestamp >= date('now', '-7 days')
		)`).Scan(&activeDays)
	b.MissedDays = 7 - activeDays

	return b
}

// Weekly quiz summary for dashboard

type WeeklyQuizSummary struct {
	QuizzesThisWeek int
	CorrectThisWeek int
	TopicsCovered   int
}

func (db *DB) GetWeeklyQuizSummary() WeeklyQuizSummary {
	var s WeeklyQuizSummary
	db.conn.QueryRow(`SELECT COUNT(*), COALESCE(SUM(correct), 0)
		FROM quiz_log WHERE timestamp >= date('now', 'weekday 0', '-7 days')`).Scan(&s.QuizzesThisWeek, &s.CorrectThisWeek)
	db.conn.QueryRow(`SELECT COUNT(DISTINCT topic_id)
		FROM quiz_log WHERE timestamp >= date('now', 'weekday 0', '-7 days')`).Scan(&s.TopicsCovered)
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
