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
	case "list-due-points":
		cmdListDuePoints(db, args)
	case "record-point-review":
		cmdRecordPointReview(db, args)
	case "save-point-review-log":
		cmdSavePointReviewLog(db, args)
	case "undo-point-review":
		cmdUndoPointReview(db, args)
	case "override-point-rating":
		cmdOverridePointRating(db, args)
	case "postpone-point":
		cmdPostponePoint(db, args)
	case "postpone":
		cmdPostpone(db, args)
	case "set-note":
		cmdSetNote(db, args)
	case "delete-note":
		cmdDeleteNote(db, args)
	case "save-review-session":
		cmdSaveReviewSession(db, args)
	case "update-streak":
		cmdUpdateStreak(db)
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

func getPointFSRSCard(db *sql.DB, pointID int) (fsrs.Card, error) {
	var cardState int
	var stability, difficulty float64
	var due sql.NullString
	var reps, lapses, elapsedDays, scheduledDays int

	err := db.QueryRow(`
		SELECT card_state, stability, difficulty, due, reps, lapses, elapsed_days, scheduled_days
		FROM learning_points WHERE id = ?`, pointID).Scan(
		&cardState, &stability, &difficulty, &due,
		&reps, &lapses, &elapsedDays, &scheduledDays)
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

	return card, nil
}

func updatePointFSRSState(db *sql.DB, pointID int, card fsrs.Card, rating int) {
	dueStr := card.Due.Format("2006-01-02 15:04:05")

	db.Exec(`UPDATE learning_points SET
		card_state = ?, stability = ?, difficulty = ?, due = ?,
		reps = ?, lapses = ?, last_rating = ?,
		elapsed_days = ?, scheduled_days = ?
		WHERE id = ?`,
		int(card.State), card.Stability, card.Difficulty, dueStr,
		int(card.Reps), int(card.Lapses), rating,
		int(card.ElapsedDays), int(card.ScheduledDays),
		pointID)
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

func cmdMarkSeen(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: mark-seen <topic_id>")
	}
	topicID := args[0]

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

	var timesSeen int
	db.QueryRow("SELECT times_seen FROM topic_state WHERE topic_id = ?", topicID).Scan(&timesSeen)

	printJSON(map[string]any{
		"ok":         true,
		"topic_id":   topicID,
		"name":       name,
		"times_seen": timesSeen,
	})
}

// cmdRecordPointReview records an FSRS review for a single learning point.
func cmdRecordPointReview(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: record-point-review <point_id> <1|2|3|4|again|hard|good|easy>")
	}
	pointID, err := strconv.Atoi(args[0])
	if err != nil {
		fatal(fmt.Sprintf("invalid point_id: %s", args[0]))
	}
	ratingStr := strings.ToLower(args[1])
	rating := parseRating(ratingStr)
	if rating == 0 {
		fatal(fmt.Sprintf("invalid rating: %s (use 1-4 or again/hard/good/easy)", ratingStr))
	}

	card, err := getPointFSRSCard(db, pointID)
	if err != nil {
		fatal(fmt.Sprintf("point not found: %d", pointID))
	}

	scheduler := newFSRSScheduler()
	now := time.Now()

	if card.State == fsrs.New && card.Stability == 0 {
		card = fsrs.NewCard()
		card.Due = now
	}

	info := scheduler.Next(card, now, fsrs.Rating(rating))
	newCard := info.Card

	updatePointFSRSState(db, pointID, newCard, rating)

	// Also update topic_state last_review and times_seen
	var topicID string
	db.QueryRow("SELECT topic_id FROM learning_points WHERE id = ?", pointID).Scan(&topicID)
	if topicID != "" {
		db.Exec(`UPDATE topic_state SET last_review = CURRENT_TIMESTAMP, last_seen = CURRENT_TIMESTAMP WHERE topic_id = ?`, topicID)
	}

	ratingLabels := map[int]string{1: "Again", 2: "Hard", 3: "Good", 4: "Easy"}
	printJSON(map[string]any{
		"ok":             true,
		"point_id":       pointID,
		"topic_id":       topicID,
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

// cmdSavePointReviewLog saves a per-point review log entry.
func cmdSavePointReviewLog(db *sql.DB, args []string) {
	if len(args) < 6 {
		fatal("usage: save-point-review-log <point_id> <topic_id> <session_id> <recall_type> <rating> <ai_feedback>")
	}
	pointID, err := strconv.Atoi(args[0])
	if err != nil {
		fatal(fmt.Sprintf("invalid point_id: %s", args[0]))
	}
	topicID := args[1]
	sessionID := args[2]
	recallType := args[3]
	ratingStr := strings.ToLower(args[4])
	aiFeedback := args[5]

	rating := parseRating(ratingStr)
	if rating == 0 {
		fatal(fmt.Sprintf("invalid rating: %s", ratingStr))
	}

	_, err = db.Exec(`INSERT INTO point_review_log (learning_point_id, topic_id, session_id, recall_type, rating, ai_feedback)
		VALUES (?, ?, ?, ?, ?, ?)`, pointID, topicID, sessionID, recallType, rating, aiFeedback)
	if err != nil {
		fatal(fmt.Sprintf("failed to save point review log: %v", err))
	}

	ratingLabels := map[int]string{1: "Again", 2: "Hard", 3: "Good", 4: "Easy"}
	printJSON(map[string]any{
		"ok":           true,
		"point_id":     pointID,
		"topic_id":     topicID,
		"session_id":   sessionID,
		"recall_type":  recallType,
		"rating":       rating,
		"rating_label": ratingLabels[rating],
	})
}

// cmdUndoPointReview undoes the last review for a point and rebuilds FSRS state.
func cmdUndoPointReview(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: undo-point-review <point_id>")
	}
	pointID, err := strconv.Atoi(args[0])
	if err != nil {
		fatal(fmt.Sprintf("invalid point_id: %s", args[0]))
	}

	// Delete the most recent log entry
	var lastID int
	err = db.QueryRow(`SELECT id FROM point_review_log WHERE learning_point_id = ? ORDER BY timestamp DESC LIMIT 1`, pointID).Scan(&lastID)
	if err != nil {
		fatal("no review to undo for this point")
	}
	db.Exec(`DELETE FROM point_review_log WHERE id = ?`, lastID)

	// Rebuild FSRS state
	rows, err := db.Query(`SELECT rating, timestamp FROM point_review_log WHERE learning_point_id = ? ORDER BY timestamp ASC`, pointID)
	if err != nil {
		fatal(fmt.Sprintf("failed to query review log: %v", err))
	}
	defer rows.Close()

	scheduler := newFSRSScheduler()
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
		db.Exec(`UPDATE learning_points SET
			card_state = 0, stability = 0, difficulty = 0, due = NULL,
			reps = 0, lapses = 0, last_rating = 0, elapsed_days = 0, scheduled_days = 0
			WHERE id = ?`, pointID)
		printJSON(map[string]any{
			"ok":       true,
			"point_id": pointID,
			"state":    "reset to new",
		})
		return
	}

	updatePointFSRSState(db, pointID, card, lastRating)
	printJSON(map[string]any{
		"ok":        true,
		"point_id":  pointID,
		"stability": card.Stability,
		"due":       card.Due.Format("2006-01-02 15:04:05"),
		"state":     "review undone",
	})
}

// cmdOverridePointRating changes the last review rating for a point.
func cmdOverridePointRating(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: override-point-rating <point_id> <1|2|3|4|again|hard|good|easy>")
	}
	pointID, err := strconv.Atoi(args[0])
	if err != nil {
		fatal(fmt.Sprintf("invalid point_id: %s", args[0]))
	}
	ratingStr := strings.ToLower(args[1])
	newRating := parseRating(ratingStr)
	if newRating == 0 {
		fatal(fmt.Sprintf("invalid rating: %s", ratingStr))
	}

	// Update the most recent log entry
	var lastID int
	err = db.QueryRow(`SELECT id FROM point_review_log WHERE learning_point_id = ? ORDER BY timestamp DESC LIMIT 1`, pointID).Scan(&lastID)
	if err != nil {
		fatal("no review to override for this point")
	}
	db.Exec(`UPDATE point_review_log SET rating = ? WHERE id = ?`, newRating, lastID)

	// Rebuild FSRS state from all log entries
	rows, err := db.Query(`SELECT rating, timestamp FROM point_review_log WHERE learning_point_id = ? ORDER BY timestamp ASC`, pointID)
	if err != nil {
		fatal(fmt.Sprintf("failed to query review log: %v", err))
	}
	defer rows.Close()

	scheduler := newFSRSScheduler()
	card := fsrs.NewCard()
	card.Due = time.Now()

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
	}

	updatePointFSRSState(db, pointID, card, newRating)

	ratingLabels := map[int]string{1: "Again", 2: "Hard", 3: "Good", 4: "Easy"}
	printJSON(map[string]any{
		"ok":           true,
		"point_id":     pointID,
		"new_rating":   newRating,
		"rating_label": ratingLabels[newRating],
		"stability":    card.Stability,
		"due":          card.Due.Format("2006-01-02 15:04:05"),
		"strength":     strengthLabel(card.Stability, int(card.State)),
	})
}

// cmdPostponePoint reschedules a single learning point.
func cmdPostponePoint(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: postpone-point <point_id> [days]")
	}
	pointID, err := strconv.Atoi(args[0])
	if err != nil {
		fatal(fmt.Sprintf("invalid point_id: %s", args[0]))
	}
	days := 1
	if len(args) >= 2 {
		if d, err := strconv.Atoi(args[1]); err == nil && d > 0 {
			days = d
		}
	}

	newDue := time.Now().Add(time.Duration(days) * 24 * time.Hour).Format("2006-01-02 15:04:05")
	_, err = db.Exec(`UPDATE learning_points SET due = ? WHERE id = ?`, newDue, pointID)
	if err != nil {
		fatal(fmt.Sprintf("failed to postpone: %v", err))
	}

	printJSON(map[string]any{
		"ok":       true,
		"point_id": pointID,
		"new_due":  newDue,
		"days":     days,
	})
}

// cmdPostpone reschedules all learning points for a topic.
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
	result, err := db.Exec(`UPDATE learning_points SET due = ? WHERE topic_id = ?`, newDue, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to postpone: %v", err))
	}
	affected, _ := result.RowsAffected()

	printJSON(map[string]any{
		"ok":             true,
		"topic_id":       topicID,
		"name":           name,
		"new_due":        newDue,
		"days":           days,
		"points_updated": affected,
	})
}

// cmdListDuePoints lists due learning points for a topic with FSRS state.
func cmdListDuePoints(db *sql.DB, args []string) {
	if len(args) < 1 {
		fatal("usage: list-due-points <topic_id>")
	}
	topicID := args[0]

	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	rows, err := db.Query(`
		SELECT id, content, source, card_state, stability, difficulty, due, reps, lapses, last_rating
		FROM learning_points
		WHERE topic_id = ? AND due IS NOT NULL AND due <= datetime('now')
		ORDER BY stability ASC`, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to query: %v", err))
	}
	defer rows.Close()

	var points []map[string]any
	for rows.Next() {
		var id, cardState, reps, lapses, lastRating int
		var content, source string
		var stability, difficulty float64
		var due sql.NullString
		rows.Scan(&id, &content, &source, &cardState, &stability, &difficulty, &due, &reps, &lapses, &lastRating)
		dueStr := ""
		if due.Valid {
			dueStr = due.String
		}
		points = append(points, map[string]any{
			"id":          id,
			"content":     content,
			"source":      source,
			"card_state":  cardState,
			"stability":   stability,
			"difficulty":  difficulty,
			"due":         dueStr,
			"reps":        reps,
			"lapses":      lapses,
			"last_rating": lastRating,
			"strength":    strengthLabel(stability, cardState),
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

	// New points get due=now so they're reviewed quickly
	now := time.Now().Format("2006-01-02 15:04:05")
	result, err := db.Exec(`INSERT INTO learning_points (topic_id, content, source, due) VALUES (?, ?, ?, ?)`, topicID, content, source, now)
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

	// Move any review logs from removed point to kept point
	tx.Exec(`UPDATE point_review_log SET learning_point_id = ? WHERE learning_point_id = ?`, keepID, removeID)
	tx.Exec(`DELETE FROM learning_points WHERE id = ?`, removeID)
	if err := tx.Commit(); err != nil {
		fatal(fmt.Sprintf("failed to commit merge: %v", err))
	}

	printJSON(map[string]any{
		"ok":         true,
		"kept_id":    keepID,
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

	// Delete associated review logs first
	db.Exec(`DELETE FROM point_review_log WHERE learning_point_id = ?`, id)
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

	rows, err := db.Query(`
		SELECT id, content, source, created_at, updated_at,
		       card_state, stability, difficulty, due, reps, lapses, last_rating
		FROM learning_points WHERE topic_id = ? ORDER BY id`, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to query learning points: %v", err))
	}
	defer rows.Close()

	var points []map[string]any
	for rows.Next() {
		var id, cardState, reps, lapses, lastRating int
		var content, source, createdAt, updatedAt string
		var stability, difficulty float64
		var due sql.NullString
		rows.Scan(&id, &content, &source, &createdAt, &updatedAt,
			&cardState, &stability, &difficulty, &due, &reps, &lapses, &lastRating)
		dueStr := ""
		if due.Valid {
			dueStr = due.String
		}
		points = append(points, map[string]any{
			"id":          id,
			"content":     content,
			"source":      source,
			"created_at":  createdAt,
			"updated_at":  updatedAt,
			"card_state":  cardState,
			"stability":   stability,
			"difficulty":  difficulty,
			"due":         dueStr,
			"reps":        reps,
			"lapses":      lapses,
			"last_rating": lastRating,
			"strength":    strengthLabel(stability, cardState),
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

func cmdSaveReviewSession(db *sql.DB, args []string) {
	if len(args) < 3 {
		fatal("usage: save-review-session <session_id> <overall_quality> \"<ai_summary>\"")
	}
	sessionID := args[0]
	quality := strings.ToLower(args[1])
	summary := args[2]

	if quality != "strong" && quality != "mixed" && quality != "weak" {
		fatal(fmt.Sprintf("invalid quality: %s (use strong/mixed/weak)", quality))
	}

	_, err := db.Exec(`INSERT INTO review_sessions (session_id, overall_quality, ai_summary)
		VALUES (?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET overall_quality = excluded.overall_quality, ai_summary = excluded.ai_summary`,
		sessionID, quality, summary)
	if err != nil {
		fatal(fmt.Sprintf("failed to save review session: %v", err))
	}

	printJSON(map[string]any{
		"ok":              true,
		"session_id":      sessionID,
		"overall_quality": quality,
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
			SELECT timestamp FROM point_review_log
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
