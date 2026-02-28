package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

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
	case "log-interaction":
		cmdLogInteraction(db, args)
	case "save-card":
		cmdSaveCard(db, args)
	case "set-note":
		cmdSetNote(db, args)
	case "delete-note":
		cmdDeleteNote(db, args)
	case "update-streak":
		cmdUpdateStreak(db)
	case "save-quiz-log":
		cmdSaveQuizLog(db, args)
	default:
		fatal(fmt.Sprintf("unknown command: %s", command))
		os.Exit(1)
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

	recalcSRWeight(db, topicID)

	var weight float64
	var timesSeen int
	db.QueryRow("SELECT sr_weight, times_seen FROM topic_state WHERE topic_id = ?", topicID).Scan(&weight, &timesSeen)

	printJSON(map[string]any{
		"ok":         true,
		"topic_id":   topicID,
		"name":       name,
		"times_seen": timesSeen,
		"sr_weight":  weight,
	})
}

func cmdRecordQuiz(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: record-quiz <topic_id> <correct|incorrect>")
	}
	topicID := args[0]
	correct := args[1] == "correct"

	var name string
	err := db.QueryRow("SELECT name FROM topics WHERE id = ?", topicID).Scan(&name)
	if err != nil {
		fatal(fmt.Sprintf("topic not found: %s", topicID))
	}

	correctInt := 0
	if correct {
		correctInt = 1
	}
	_, err = db.Exec(`
		UPDATE topic_state SET
			last_quiz = CURRENT_TIMESTAMP,
			quiz_correct = quiz_correct + ?,
			quiz_total = quiz_total + 1
		WHERE topic_id = ?`, correctInt, topicID)
	if err != nil {
		fatal(fmt.Sprintf("failed to update: %v", err))
	}

	recalcSRWeight(db, topicID)

	var weight float64
	var quizCorrect, quizTotal int
	db.QueryRow("SELECT sr_weight, quiz_correct, quiz_total FROM topic_state WHERE topic_id = ?", topicID).Scan(&weight, &quizCorrect, &quizTotal)

	printJSON(map[string]any{
		"ok":           true,
		"topic_id":     topicID,
		"name":         name,
		"correct":      correct,
		"quiz_correct": quizCorrect,
		"quiz_total":   quizTotal,
		"sr_weight":    weight,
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
		recalcSRWeight(db, id)
	}

	printJSON(map[string]any{
		"ok":        true,
		"topic_ids": topicIDs,
		"summary":   summary,
	})
}

func cmdSaveCard(db *sql.DB, args []string) {
	if len(args) < 2 {
		fatal("usage: save-card <topic_id> <card_content>")
	}
	topicID := args[0]
	content := args[1]

	_, err := db.Exec(`INSERT INTO daily_cards (topic_id, card_content) VALUES (?, ?)`, topicID, content)
	if err != nil {
		fatal(fmt.Sprintf("failed to save card: %v", err))
	}

	// Also mark topic as seen
	db.Exec(`UPDATE topic_state SET
		last_seen = CURRENT_TIMESTAMP,
		times_seen = times_seen + 1
		WHERE topic_id = ?`, topicID)
	recalcSRWeight(db, topicID)

	printJSON(map[string]any{
		"ok":       true,
		"topic_id": topicID,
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

	_, err := db.Exec(`INSERT INTO quiz_log (topic_id, question, user_answer, correct, ai_feedback)
		VALUES (?, ?, ?, ?, ?)`, topicID, question, userAnswer, correctInt, aiFeedback)
	if err != nil {
		fatal(fmt.Sprintf("failed to save quiz log: %v", err))
	}

	printJSON(map[string]any{
		"ok":       true,
		"topic_id": topicID,
		"correct":  correct,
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
			SELECT sent_at FROM daily_cards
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

func recalcSRWeight(db *sql.DB, topicID string) {
	var timesSeen int
	var lastSeen *string
	var quizCorrect, quizTotal int
	err := db.QueryRow(`
		SELECT times_seen, last_seen, quiz_correct, quiz_total
		FROM topic_state WHERE topic_id = ?`, topicID).Scan(&timesSeen, &lastSeen, &quizCorrect, &quizTotal)
	if err != nil {
		return
	}

	if timesSeen == 0 {
		db.Exec("UPDATE topic_state SET sr_weight = 5.0 WHERE topic_id = ?", topicID)
		return
	}

	staleness := 1.0
	if lastSeen != nil {
		t, err := time.Parse("2006-01-02 15:04:05", *lastSeen)
		if err == nil {
			days := time.Since(t).Hours() / 24.0
			staleness = math.Max(0.1, math.Min(days/7.0, 3.0))
		}
	}

	accuracy := 0.5
	if quizTotal > 0 {
		accuracy = float64(quizCorrect) / float64(quizTotal)
	}

	weight := staleness * (1.0 + (1.0-accuracy)*2.0)
	db.Exec("UPDATE topic_state SET sr_weight = ? WHERE topic_id = ?", weight, topicID)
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
