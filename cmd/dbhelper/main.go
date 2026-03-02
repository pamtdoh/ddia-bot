package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/open-spaced-repetition/go-fsrs/v3"
	_ "modernc.org/sqlite"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "usage: dbhelper <db_path> <command> [args...]\n")
		os.Exit(1)
	}

	dbPath := os.Args[1]
	command := os.Args[2]
	args := os.Args[3:]

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		fatal(fmt.Sprintf("failed to open database: %v", err))
		os.Exit(1)
	}
	defer db.Close()
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA foreign_keys=ON")

	switch command {
	case "mark-seen":
		cmdMarkSeen(db, args)
	case "record-quiz":
		cmdRecordQuiz(db, args)
	case "record-review":
		cmdRecordReview(db, args)
	case "log-interaction":
		cmdLogInteraction(db, args)
	case "add-learning-point":
		cmdAddLearningPoint(db, args)
	case "update-learning-point":
		cmdUpdateLearningPoint(db, args)
	case "merge-learning-points":
		cmdMergeLearningPoints(db, args)
	case "delete-learning-point":
		cmdDeleteLearningPoint(db, args)
	case "list-learning-points":
		cmdListLearningPoints(db, args)
	case "set-note":
		cmdSetNote(db, args)
	case "delete-note":
		cmdDeleteNote(db, args)
	case "update-streak":
		cmdUpdateStreak(db)
	case "save-quiz-log":
		cmdSaveQuizLog(db, args)
	case "save-review-log":
		cmdSaveReviewLog(db, args)
	case "postpone":
		cmdPostpone(db, args)
	case "undo-review":
		cmdUndoReview(db, args)
	case "override-rating":
		cmdOverrideRating(db, args)
	default:
		fatal(fmt.Sprintf("unknown command: %s", command))
		os.Exit(1)
	}
}

func newFSRSScheduler() *fsrs.FSRS {
	p := fsrs.DefaultParam()
	p.RequestRetention = 0.9
	p.EnableFuzz = true
	p.EnableShortTerm = true
	return fsrs.NewFSRS(p)
}

func getTopicFSRSCard(db *sql.DB, topicID string) (fsrs.Card, error) {
	var cardState int
	var stability, difficulty float64
	var due, lastQuiz sql.NullString
	var reps, lapses, elapsedDays, scheduledDays int

	err := db.QueryRow(`
		SELECT card_state, stability, difficulty, due, reps, lapses,
			   elapsed_days, scheduled_days, last_quiz
		FROM topic_state WHERE topic_id = ?`, topicID).Scan(
		&cardState, &stability, &difficulty, &due,
		&reps, &lapses, &elapsedDays, &scheduledDays, &lastQuiz)
	if err != nil {
		return fsrs.Card{}, err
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

	if due.Valid {
		if t, err := time.Parse("2006-01-02 15:04:05", due.String); err == nil {
			card.Due = t
		}
	}
	if lastQuiz.Valid {
		if t, err := time.Parse("2006-01-02 15:04:05", lastQuiz.String); err == nil {
			card.LastReview = t
		}
	}

	return card, nil
}

func updateFSRSState(db *sql.DB, topicID string, card fsrs.Card, rating int) {
	dueStr := card.Due.Format("2006-01-02 15:04:05")
	srWeight := stabilityToWeight(card.Stability)

	db.Exec(`UPDATE topic_state SET
		card_state = ?, stability = ?, difficulty = ?, due = ?,
		reps = ?, lapses = ?, last_rating = ?,
		elapsed_days = ?, scheduled_days = ?,
		sr_weight = ?
		WHERE topic_id = ?`,
		int(card.State), card.Stability, card.Difficulty, dueStr,
		int(card.Reps), int(card.Lapses), rating,
		int(card.ElapsedDays), int(card.ScheduledDays),
		srWeight,
		topicID)
}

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

func strengthLabel(stability float64, cardState int) string {
	if cardState == int(fsrs.New) || stability == 0 {
		return "new"
	}
	switch {
	case stability < 3:
		return "critical"
	case stability < 14:
		return "weak"
	case stability < 60:
		return "moderate"
	default:
		return "strong"
	}
}

func cmdMarkSeen(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: mark-seen <topic_id>")
	}
	topicID := args[0]

	// Verify topic exists
	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	_, err = db.Exec(`
		UPDATE topic_state SET
			last_seen = CURRENT_TIMESTAMP,
			times_seen = times_seen + 1
		WHERE topic_id = ?`, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to update: %v", err))
	}

	var weight float64
	var timesSeen int
	var stability float64
	db.QueryRow("SELECT sr_weight, times_seen, stability FROM topic_state WHERE topic_id = ?", topicID).Scan(&weight, &timesSeen, &stability)

	printJSON(map[string]any{
		"ok":         true,
		"topic_id":   topicID,
		"name":       name,
		"times_seen": timesSeen,
		"sr_weight":  weight,
		"stability":  stability,
	})
}

// cmdRecordQuiz is kept for backward compatibility (maps correct/incorrect to FSRS ratings).
func cmdRecordQuiz(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: record-quiz <topic_id> <correct|incorrect>")
	}
	topicID := args[0]
	correct := args[1] == "correct"

	rating := int(fsrs.Good)
	if !correct {
		rating = int(fsrs.Again)
	}

	// Delegate to record-review
	cmdRecordReviewImpl(db, topicID, rating)
}

// cmdRecordReview records a review with an explicit FSRS rating (1-4).
func cmdRecordReview(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: record-review <topic_id> <1|2|3|4|again|hard|good|easy>")
	}
	topicID := args[0]
	ratingStr := strings.ToLower(args[1])

	rating := parseRating(ratingStr)
	if rating == 0 {
		fatal(fmt.Sprintf("invalid rating: %s (use 1-4 or again/hard/good/easy)", ratingStr))
	}

	cmdRecordReviewImpl(db, topicID, rating)
}

func parseRating(s string) int {
	switch s {
	case "1", "again":
		return int(fsrs.Again)
	case "2", "hard":
		return int(fsrs.Hard)
	case "3", "good":
		return int(fsrs.Good)
	case "4", "easy":
		return int(fsrs.Easy)
	default:
		return 0
	}
}

func cmdRecordReviewImpl(db *sql.DB, topicID string, rating int) {
	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	// Get current FSRS card state
	card, err := getTopicFSRSCard(db, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to get topic state: %v", err))
	}

	scheduler := newFSRSScheduler()
	now := time.Now()

	// If new card, initialize
	if card.State == fsrs.New && card.Stability == 0 {
		card = fsrs.NewCard()
		card.Due = now
	}

	info := scheduler.Next(card, now, fsrs.Rating(rating))
	newCard := info.Card

	// Update quiz stats
	quizCorrectInc := 0
	if rating >= int(fsrs.Good) {
		quizCorrectInc = 1
	}

	db.Exec(`UPDATE topic_state SET
		last_quiz = CURRENT_TIMESTAMP,
		last_seen = CURRENT_TIMESTAMP,
		times_seen = times_seen + 1,
		quiz_correct = quiz_correct + ?,
		quiz_total = quiz_total + 1
		WHERE topic_id = ?`, quizCorrectInc, topicID)

	updateFSRSState(db, topicID, newCard, rating)

	ratingLabels := map[int]string{1: "Again", 2: "Hard", 3: "Good", 4: "Easy"}

	printJSON(map[string]any{
		"ok":             true,
		"topic_id":       topicID,
		"name":           name,
		"rating":         rating,
		"rating_label":   ratingLabels[rating],
		"stability":      newCard.Stability,
		"difficulty":     newCard.Difficulty,
		"due":            newCard.Due.Format("2006-01-02 15:04:05"),
		"scheduled_days": int(newCard.ScheduledDays),
		"state":          int(newCard.State),
		"strength":       strengthLabel(newCard.Stability, int(newCard.State)),
	})
}

func cmdLogInteraction(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: log-interaction <topic_ids_csv> <summary>")
	}
	topicIDsCSV := args[0]
	summary := args[1]

	topicIDs := strings.Split(topicIDsCSV, ",")
	topicsJSON, _ := json.Marshal(topicIDs)

	_, err := db.Exec(`INSERT INTO interaction_log (topic_ids, summary) VALUES (?, ?)`,
		string(topicsJSON), summary)
	if err != nil {
		fatal(fmt.Sprintf("failed to log interaction: %v", err))
	}

	// Mark all topics as seen
	for _, id := range topicIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		db.Exec(`UPDATE topic_state SET
			last_seen = CURRENT_TIMESTAMP,
			times_seen = times_seen + 1
			WHERE topic_id = ?`, id)
	}

	printJSON(map[string]any{
		"ok":        true,
		"topic_ids": topicIDs,
		"summary":   summary,
	})
}

func cmdAddLearningPoint(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: add-learning-point <topic_id> <content> [source]")
	}
	topicID := args[0]
	content := args[1]
	source := "book"
	if len(args) >= 3 {
		source = args[2]
	}

	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	result, err := db.Exec(`INSERT INTO learning_points (topic_id, content, source) VALUES (?, ?, ?)`, topicID, content, source)
	if err != nil {
		fatal(fmt.Sprintf("failed to add learning point: %v", err))
	}
	id, _ := result.LastInsertId()

	printJSON(map[string]any{
		"ok":       true,
		"id":       id,
		"topic_id": topicID,
		"name":     name,
		"source":   source,
	})
}

func cmdUpdateLearningPoint(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: update-learning-point <id> <content>")
	}
	id, err := strconv.Atoi(args[0])
	if err != nil {
		fatal(fmt.Sprintf("invalid id: %s", args[0]))
	}
	content := args[1]

	result, err := db.Exec(`UPDATE learning_points SET content = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, content, id)
	if err != nil {
		fatal(fmt.Sprintf("failed to update learning point: %v", err))
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		fatal(fmt.Sprintf("learning point not found: %d", id))
	}

	printJSON(map[string]any{
		"ok": true,
		"id": id,
	})
}

func cmdMergeLearningPoints(db *sql.DB, args []string) {
	if len(args) < 3 {
		fatal("usage: merge-learning-points <keep_id> <remove_id> <merged_content>")
	}
	keepID, err := strconv.Atoi(args[0])
	if err != nil {
		fatal(fmt.Sprintf("invalid keep_id: %s", args[0]))
	}
	removeID, err := strconv.Atoi(args[1])
	if err != nil {
		fatal(fmt.Sprintf("invalid remove_id: %s", args[1]))
	}
	mergedContent := args[2]

	tx, err := db.Begin()
	if err != nil {
		fatal(fmt.Sprintf("failed to begin transaction: %v", err))
	}
	defer tx.Rollback()

	result, err := tx.Exec(`UPDATE learning_points SET content = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, mergedContent, keepID)
	if err != nil {
		fatal(fmt.Sprintf("failed to update kept point: %v", err))
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		fatal(fmt.Sprintf("learning point not found: %d", keepID))
	}

	tx.Exec(`DELETE FROM learning_points WHERE id = ?`, removeID)
	if err := tx.Commit(); err != nil {
		fatal(fmt.Sprintf("failed to commit merge: %v", err))
	}

	printJSON(map[string]any{
		"ok":        true,
		"kept_id":   keepID,
		"removed_id": removeID,
	})
}

func cmdDeleteLearningPoint(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: delete-learning-point <id>")
	}
	id, err := strconv.Atoi(args[0])
	if err != nil {
		fatal(fmt.Sprintf("invalid id: %s", args[0]))
	}

	result, err := db.Exec(`DELETE FROM learning_points WHERE id = ?`, id)
	if err != nil {
		fatal(fmt.Sprintf("failed to delete learning point: %v", err))
	}
	affected, _ := result.RowsAffected()

	printJSON(map[string]any{
		"ok":      affected > 0,
		"id":      id,
		"deleted": affected > 0,
	})
}

func cmdListLearningPoints(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: list-learning-points <topic_id>")
	}
	topicID := args[0]

	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	rows, err := db.Query(`SELECT id, content, source, created_at, updated_at FROM learning_points WHERE topic_id = ? ORDER BY id`, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to query learning points: %v", err))
	}
	defer rows.Close()

	var points []map[string]any
	for rows.Next() {
		var id int
		var content, source, createdAt, updatedAt string
		rows.Scan(&id, &content, &source, &createdAt, &updatedAt)
		points = append(points, map[string]any{
			"id":         id,
			"content":    content,
			"source":     source,
			"created_at": createdAt,
			"updated_at": updatedAt,
		})
	}

	printJSON(map[string]any{
		"ok":       true,
		"topic_id": topicID,
		"name":     name,
		"count":    len(points),
		"points":   points,
	})
}

func cmdSaveQuizLog(db *sql.DB, args []string) {
	if len(args) < 5 {
		fatal("usage: save-quiz-log <topic_id> <question> <user_answer> <correct|incorrect> <ai_feedback>")
	}
	topicID := args[0]
	question := args[1]
	userAnswer := args[2]
	correct := args[3] == "correct"
	aiFeedback := args[4]

	correctInt := 0
	if correct {
		correctInt = 1
	}

	// Map correct/incorrect to FSRS rating
	rating := int(fsrs.Good)
	if !correct {
		rating = int(fsrs.Again)
	}

	_, err := db.Exec(`INSERT INTO quiz_log (topic_id, question, user_answer, correct, rating, ai_feedback)
		VALUES (?, ?, ?, ?, ?, ?)`, topicID, question, userAnswer, correctInt, rating, aiFeedback)
	if err != nil {
		fatal(fmt.Sprintf("failed to save quiz log: %v", err))
	}

	printJSON(map[string]any{
		"ok":       true,
		"topic_id": topicID,
		"correct":  correct,
		"rating":   rating,
	})
}

// cmdSaveReviewLog saves a review log entry with an explicit FSRS rating (1-4).
func cmdSaveReviewLog(db *sql.DB, args []string) {
	if len(args) < 5 {
		fatal("usage: save-review-log <topic_id> <question> <recalled_text> <1|2|3|4|again|hard|good|easy> <ai_feedback>")
	}
	topicID := args[0]
	question := args[1]
	recalledText := args[2]
	ratingStr := strings.ToLower(args[3])
	aiFeedback := args[4]

	rating := parseRating(ratingStr)
	if rating == 0 {
		fatal(fmt.Sprintf("invalid rating: %s", ratingStr))
	}

	correct := 0
	if rating >= int(fsrs.Good) {
		correct = 1
	}

	_, err := db.Exec(`INSERT INTO quiz_log (topic_id, question, user_answer, correct, rating, ai_feedback)
		VALUES (?, ?, ?, ?, ?, ?)`, topicID, question, recalledText, correct, rating, aiFeedback)
	if err != nil {
		fatal(fmt.Sprintf("failed to save review log: %v", err))
	}

	ratingLabels := map[int]string{1: "Again", 2: "Hard", 3: "Good", 4: "Easy"}
	printJSON(map[string]any{
		"ok":           true,
		"topic_id":     topicID,
		"rating":       rating,
		"rating_label": ratingLabels[rating],
	})
}

func cmdPostpone(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: postpone <topic_id> [days]")
	}
	topicID := args[0]
	days := 1
	if len(args) >= 2 {
		if d, err := strconv.Atoi(args[1]); err == nil && d > 0 {
			days = d
		}
	}

	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	newDue := time.Now().Add(time.Duration(days) * 24 * time.Hour).Format("2006-01-02 15:04:05")
	_, err = db.Exec(`UPDATE topic_state SET due = ? WHERE topic_id = ?`, newDue, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to postpone: %v", err))
	}

	printJSON(map[string]any{
		"ok":       true,
		"topic_id": topicID,
		"name":     name,
		"new_due":  newDue,
		"days":     days,
	})
}

func cmdUndoReview(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: undo-review <topic_id>")
	}
	topicID := args[0]

	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	// Delete the most recent quiz log entry
	var lastID int
	err = db.QueryRow(`SELECT id FROM quiz_log WHERE topic_id = ? ORDER BY timestamp DESC LIMIT 1`, topicID).Scan(&lastID)
	if err != nil {
		fatal("no review to undo for this topic")
	}
	db.Exec(`DELETE FROM quiz_log WHERE id = ?`, lastID)

	// Rebuild FSRS state from remaining quiz log entries
	rows, err := db.Query(`SELECT rating, timestamp FROM quiz_log WHERE topic_id = ? ORDER BY timestamp ASC`, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to query quiz log: %v", err))
	}
	defer rows.Close()

	scheduler := newFSRSScheduler()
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
		// Reset to new state
		db.Exec(`UPDATE topic_state SET
			quiz_correct = 0, quiz_total = 0,
			card_state = 0, stability = 0, difficulty = 0, due = NULL,
			reps = 0, lapses = 0, last_rating = 0, elapsed_days = 0, scheduled_days = 0,
			sr_weight = 5.0
			WHERE topic_id = ?`, topicID)
		printJSON(map[string]any{
			"ok":       true,
			"topic_id": topicID,
			"name":     name,
			"state":    "reset to new",
		})
		return
	}

	updateFSRSState(db, topicID, card, lastRating)
	db.Exec(`UPDATE topic_state SET quiz_correct = ?, quiz_total = ? WHERE topic_id = ?`, quizCorrect, quizTotal, topicID)

	printJSON(map[string]any{
		"ok":         true,
		"topic_id":   topicID,
		"name":       name,
		"stability":  card.Stability,
		"due":        card.Due.Format("2006-01-02 15:04:05"),
		"state":      "review undone",
	})
}

func cmdOverrideRating(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: override-rating <topic_id> <1|2|3|4|again|hard|good|easy>")
	}
	topicID := args[0]
	ratingStr := strings.ToLower(args[1])

	newRating := parseRating(ratingStr)
	if newRating == 0 {
		fatal(fmt.Sprintf("invalid rating: %s", ratingStr))
	}

	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	// Update the most recent quiz log entry's rating
	var lastID int
	err = db.QueryRow(`SELECT id FROM quiz_log WHERE topic_id = ? ORDER BY timestamp DESC LIMIT 1`, topicID).Scan(&lastID)
	if err != nil {
		fatal("no review to override for this topic")
	}

	correct := 0
	if newRating >= int(fsrs.Good) {
		correct = 1
	}
	db.Exec(`UPDATE quiz_log SET rating = ?, correct = ? WHERE id = ?`, newRating, correct, lastID)

	// Rebuild FSRS state from all quiz log entries
	rows, err := db.Query(`SELECT rating, timestamp FROM quiz_log WHERE topic_id = ? ORDER BY timestamp ASC`, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to query quiz log: %v", err))
	}
	defer rows.Close()

	scheduler := newFSRSScheduler()
	card := fsrs.NewCard()
	card.Due = time.Now()

	quizCorrect := 0
	quizTotal := 0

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
	}

	updateFSRSState(db, topicID, card, newRating)
	db.Exec(`UPDATE topic_state SET quiz_correct = ?, quiz_total = ? WHERE topic_id = ?`, quizCorrect, quizTotal, topicID)

	ratingLabels := map[int]string{1: "Again", 2: "Hard", 3: "Good", 4: "Easy"}
	printJSON(map[string]any{
		"ok":           true,
		"topic_id":     topicID,
		"name":         name,
		"new_rating":   newRating,
		"rating_label": ratingLabels[newRating],
		"stability":    card.Stability,
		"due":          card.Due.Format("2006-01-02 15:04:05"),
		"strength":     strengthLabel(card.Stability, int(card.State)),
	})
}

func cmdSetNote(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: set-note <key> <value>")
	}
	key := args[0]
	value := args[1]

	_, err := db.Exec(`INSERT INTO user_notes (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, key, value)
	if err != nil {
		fatal(fmt.Sprintf("failed to set note: %v", err))
	}

	printJSON(map[string]any{
		"ok":  true,
		"key": key,
	})
}

func cmdDeleteNote(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: delete-note <key>")
	}
	key := args[0]

	result, err := db.Exec("DELETE FROM user_notes WHERE key = ?", key)
	if err != nil {
		fatal(fmt.Sprintf("failed to delete note: %v", err))
	}
	affected, _ := result.RowsAffected()

	printJSON(map[string]any{
		"ok":      affected > 0,
		"key":     key,
		"deleted": affected > 0,
	})
}

func cmdUpdateStreak(db *sql.DB) {
	rows, err := db.Query(`
		SELECT DISTINCT date(timestamp) as d FROM (
			SELECT timestamp FROM quiz_log
			UNION ALL
			SELECT updated_at AS timestamp FROM learning_points
			UNION ALL
			SELECT timestamp FROM interaction_log
		) ORDER BY d DESC`)
	if err != nil {
		fatal(fmt.Sprintf("failed to query: %v", err))
	}
	defer rows.Close()

	streak := 0
	expected := time.Now().Truncate(24 * time.Hour)
	for rows.Next() {
		var d string
		rows.Scan(&d)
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

	db.Exec(`INSERT INTO config (key, value) VALUES ('current_streak', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, fmt.Sprintf("%d", streak))

	printJSON(map[string]any{
		"ok":     true,
		"streak": streak,
	})
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func fatal(msg string) {
	enc := json.NewEncoder(os.Stderr)
	enc.Encode(map[string]any{
		"ok":    false,
		"error": msg,
	})
	os.Exit(1)
}
