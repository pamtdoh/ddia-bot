package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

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
		sr_weight REAL DEFAULT 1.0
	);

	CREATE TABLE IF NOT EXISTS quiz_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		topic_id TEXT REFERENCES topics(id),
		question TEXT NOT NULL,
		user_answer TEXT,
		correct INTEGER DEFAULT 0,
		ai_feedback TEXT,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS interaction_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		topic_ids TEXT DEFAULT '[]',
		summary TEXT,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS daily_cards (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		topic_id TEXT REFERENCES topics(id),
		card_content TEXT NOT NULL,
		sent_at DATETIME DEFAULT CURRENT_TIMESTAMP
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
		INSERT OR IGNORE INTO topic_state (topic_id, sr_weight) VALUES (?, 5.0)`, topicID)
	return err
}

func (db *DB) GetAllTopicsWithState() ([]TopicWithState, error) {
	rows, err := db.conn.Query(`
		SELECT t.id, t.name, t.chapter, t.section_start, t.section_end, t.related_topics, t.sort_order,
			   COALESCE(ts.last_seen, ''), ts.times_seen, COALESCE(ts.last_quiz, ''),
			   ts.quiz_correct, ts.quiz_total, ts.sr_weight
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
		var lastSeen, lastQuiz string
		err := rows.Scan(&tw.ID, &tw.Name, &tw.Chapter, &tw.SectionStart, &tw.SectionEnd,
			&tw.RelatedTopics, &tw.SortOrder,
			&lastSeen, &tw.TimesSeen, &lastQuiz,
			&tw.QuizCorrect, &tw.QuizTotal, &tw.SRWeight)
		if err != nil {
			return nil, err
		}
		if lastSeen != "" {
			tw.TopicState.LastSeen = &lastSeen
		}
		if lastQuiz != "" {
			tw.TopicState.LastQuiz = &lastQuiz
		}
		tw.TopicState.TopicID = tw.Topic.ID
		tw.StatusLabel = topicStatus(tw)
		results = append(results, tw)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func (db *DB) GetTopicWithState(topicID string) (*TopicWithState, error) {
	var tw TopicWithState
	var lastSeen, lastQuiz string
	err := db.conn.QueryRow(`
		SELECT t.id, t.name, t.chapter, t.section_start, t.section_end, t.related_topics, t.sort_order,
			   COALESCE(ts.last_seen, ''), ts.times_seen, COALESCE(ts.last_quiz, ''),
			   ts.quiz_correct, ts.quiz_total, ts.sr_weight
		FROM topics t
		LEFT JOIN topic_state ts ON t.id = ts.topic_id
		WHERE t.id = ?`, topicID).Scan(
		&tw.ID, &tw.Name, &tw.Chapter, &tw.SectionStart, &tw.SectionEnd,
		&tw.RelatedTopics, &tw.SortOrder,
		&lastSeen, &tw.TimesSeen, &lastQuiz,
		&tw.QuizCorrect, &tw.QuizTotal, &tw.SRWeight)
	if err != nil {
		return nil, err
	}
	if lastSeen != "" {
		tw.TopicState.LastSeen = &lastSeen
	}
	if lastQuiz != "" {
		tw.TopicState.LastQuiz = &lastQuiz
	}
	tw.TopicState.TopicID = tw.Topic.ID
	tw.StatusLabel = topicStatus(tw)
	return &tw, nil
}

func topicStatus(tw TopicWithState) string {
	if tw.TimesSeen == 0 {
		return "unseen"
	}
	if tw.SRWeight >= 3.0 {
		return "needs-review"
	}
	if tw.SRWeight >= 1.5 {
		return "learning"
	}
	return "solid"
}

// Topic State Updates

func (db *DB) MarkTopicSeen(topicID string) error {
	_, err := db.conn.Exec(`
		UPDATE topic_state SET
			last_seen = CURRENT_TIMESTAMP,
			times_seen = times_seen + 1
		WHERE topic_id = ?`, topicID)
	if err != nil {
		return err
	}
	return db.RecalcSRWeight(topicID)
}

func (db *DB) RecordQuiz(topicID string, correct bool) error {
	correctInt := 0
	if correct {
		correctInt = 1
	}
	_, err := db.conn.Exec(`
		UPDATE topic_state SET
			last_quiz = CURRENT_TIMESTAMP,
			quiz_correct = quiz_correct + ?,
			quiz_total = quiz_total + 1
		WHERE topic_id = ?`, correctInt, topicID)
	if err != nil {
		return err
	}
	return db.RecalcSRWeight(topicID)
}

func (db *DB) RecalcSRWeight(topicID string) error {
	var timesSeen int
	var lastSeen *string
	var quizCorrect, quizTotal int
	err := db.conn.QueryRow(`
		SELECT times_seen, last_seen, quiz_correct, quiz_total
		FROM topic_state WHERE topic_id = ?`, topicID).Scan(&timesSeen, &lastSeen, &quizCorrect, &quizTotal)
	if err != nil {
		return err
	}

	if timesSeen == 0 {
		_, err = db.conn.Exec(`UPDATE topic_state SET sr_weight = 5.0 WHERE topic_id = ?`, topicID)
		return err
	}

	// staleness = clamp(days_since_last_seen / 7.0, 0.1, 3.0)
	staleness := 1.0
	if lastSeen != nil {
		t, parseErr := time.Parse("2006-01-02 15:04:05", *lastSeen)
		if parseErr == nil {
			days := time.Since(t).Hours() / 24.0
			staleness = math.Max(0.1, math.Min(days/7.0, 3.0))
		}
	}

	// accuracy = quiz_correct / quiz_total (or 0.5 if no quizzes)
	accuracy := 0.5
	if quizTotal > 0 {
		accuracy = float64(quizCorrect) / float64(quizTotal)
	}

	// sr_weight = staleness * (1.0 + (1.0 - accuracy) * 2.0)
	weight := staleness * (1.0 + (1.0-accuracy)*2.0)
	_, err = db.conn.Exec(`UPDATE topic_state SET sr_weight = ? WHERE topic_id = ?`, weight, topicID)
	return err
}

// Quiz Log

func (db *DB) SaveQuizLog(topicID, question, userAnswer string, correct bool, aiFeedback string) error {
	correctInt := 0
	if correct {
		correctInt = 1
	}
	_, err := db.conn.Exec(`
		INSERT INTO quiz_log (topic_id, question, user_answer, correct, ai_feedback)
		VALUES (?, ?, ?, ?, ?)`, topicID, question, userAnswer, correctInt, aiFeedback)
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
	}

	var total int
	countArgs := make([]interface{}, len(args))
	copy(countArgs, args)
	db.conn.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM quiz_log ql WHERE %s", where), countArgs...).Scan(&total)

	args = append(args, limit, offset)
	rows, err := db.conn.Query(fmt.Sprintf(`
		SELECT ql.id, ql.topic_id, ql.question, ql.user_answer, ql.correct, ql.ai_feedback, ql.timestamp,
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
		err := rows.Scan(&e.ID, &e.TopicID, &e.Question, &e.UserAnswer, &correct, &e.AIFeedback, &e.Timestamp, &e.TopicName)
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
		SELECT id, topic_id, question, user_answer, correct, ai_feedback, timestamp
		FROM quiz_log WHERE topic_id = ? ORDER BY timestamp DESC`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []QuizLogEntry
	for rows.Next() {
		var e QuizLogEntry
		var correct int
		err := rows.Scan(&e.ID, &e.TopicID, &e.Question, &e.UserAnswer, &correct, &e.AIFeedback, &e.Timestamp)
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

// Daily Cards

func (db *DB) SaveDailyCard(topicID, content string) error {
	_, err := db.conn.Exec(`
		INSERT INTO daily_cards (topic_id, card_content) VALUES (?, ?)`, topicID, content)
	return err
}

func (db *DB) GetRecentCards(limit int) ([]DailyCard, error) {
	rows, err := db.conn.Query(`
		SELECT dc.id, dc.topic_id, dc.card_content, dc.sent_at, COALESCE(t.name, dc.topic_id)
		FROM daily_cards dc
		LEFT JOIN topics t ON dc.topic_id = t.id
		ORDER BY dc.sent_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var cards []DailyCard
	for rows.Next() {
		var c DailyCard
		err := rows.Scan(&c.ID, &c.TopicID, &c.CardContent, &c.SentAt, &c.TopicName)
		if err != nil {
			return nil, err
		}
		cards = append(cards, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cards, nil
}

func (db *DB) GetCardsForTopic(topicID string) ([]DailyCard, error) {
	rows, err := db.conn.Query(`
		SELECT id, topic_id, card_content, sent_at
		FROM daily_cards WHERE topic_id = ? ORDER BY sent_at DESC`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var cards []DailyCard
	for rows.Next() {
		var c DailyCard
		err := rows.Scan(&c.ID, &c.TopicID, &c.CardContent, &c.SentAt)
		if err != nil {
			return nil, err
		}
		cards = append(cards, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cards, nil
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
	db.conn.QueryRow("SELECT COUNT(*) FROM daily_cards").Scan(&s.TotalCards)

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
			SELECT sent_at FROM daily_cards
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
			SELECT sent_at FROM daily_cards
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

	var needsReview int
	db.conn.QueryRow("SELECT COUNT(*) FROM topic_state WHERE sr_weight >= 3.0 AND times_seen > 0").Scan(&needsReview)

	var unseenCount int
	db.conn.QueryRow("SELECT COUNT(*) FROM topic_state WHERE times_seen = 0").Scan(&unseenCount)

	var recentQuizCorrect, recentQuizTotal int
	db.conn.QueryRow(`SELECT COALESCE(SUM(correct), 0), COUNT(*)
		FROM quiz_log WHERE timestamp >= date('now', '-7 days')`).Scan(&recentQuizCorrect, &recentQuizTotal)

	summary := fmt.Sprintf(`## Current Coverage
- Topics: %d/%d seen (%d unseen)
- Needs review (SR weight >= 3.0): %d topics
- Recent quiz accuracy (7 days): %d/%d`, seenTopics, totalTopics, unseenCount, needsReview, recentQuizCorrect, recentQuizTotal)

	return summary, nil
}

// Burnout detection

type BurnoutIndicators struct {
	QuizzesLast7d   int
	AccuracyLast7d  float64
	MissedDays      int
	CardsLast7d     int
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

	// Cards in last 7 days
	db.conn.QueryRow(`SELECT COUNT(*) FROM daily_cards WHERE sent_at >= date('now', '-7 days')`).Scan(&b.CardsLast7d)

	// Missed days in last 7 (days with zero activity)
	var activeDays int
	db.conn.QueryRow(`
		SELECT COUNT(DISTINCT date(timestamp)) FROM (
			SELECT timestamp FROM quiz_log WHERE timestamp >= date('now', '-7 days')
			UNION ALL
			SELECT sent_at FROM daily_cards WHERE sent_at >= date('now', '-7 days')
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
