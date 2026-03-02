package main

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"github.com/open-spaced-repetition/go-fsrs/v3"
)

// StringList is a JSON-encoded string array for SQLite storage.
type StringList []string

func (s *StringList) Scan(src interface{}) error {
	if src == nil {
		*s = nil
		return nil
	}
	var b []byte
	switch v := src.(type) {
	case string:
		b = []byte(v)
	case []byte:
		b = v
	default:
		return fmt.Errorf("unsupported type for StringList: %T", src)
	}
	return json.Unmarshal(b, s)
}

func (s StringList) Value() (driver.Value, error) {
	if s == nil {
		return "[]", nil
	}
	b, err := json.Marshal(s)
	return string(b), err
}

// Topic represents a DDIA topic from the registry.
type Topic struct {
	ID            string     `yaml:"id"`
	Name          string     `yaml:"name"`
	Chapter       int        `yaml:"chapter"`
	SectionStart  string     `yaml:"section_start"`
	SectionEnd    string     `yaml:"section_end"`
	RelatedTopics StringList `yaml:"related_topics"`
	SortOrder     int        `yaml:"-"`
}

// TopicState tracks per-topic learning progress using FSRS.
type TopicState struct {
	TopicID       string
	LastSeen      *string
	TimesSeen     int
	LastQuiz      *string
	QuizCorrect   int
	QuizTotal     int
	SRWeight      float64 // kept for migration compatibility, derived from stability
	CardState     int     // fsrs.State: 0=New, 1=Learning, 2=Review, 3=Relearning
	Stability     float64 // FSRS stability (days until recall drops to target retention)
	Difficulty    float64 // FSRS difficulty (how hard to increase stability)
	Due           *string // next review datetime
	Reps          int     // total successful reviews
	Lapses        int     // total times forgotten (rated Again)
	LastRating    int     // last FSRS rating (1-4)
	ElapsedDays   int     // days since last review
	ScheduledDays int     // days until next scheduled review
}

// TopicWithState combines topic metadata with learning state.
type TopicWithState struct {
	Topic
	TopicState
	StatusLabel   string
	StrengthLabel string // Critical/Weak/Moderate/Strong based on FSRS stability
}

// QuizLogEntry records a single quiz question/answer.
type QuizLogEntry struct {
	ID           int
	TopicID      string
	Question     string
	UserAnswer   string // renamed from user_answer, stores full recall description
	Correct      bool   // kept for backward compat
	Rating       int    // FSRS rating 1-4 (Again/Hard/Good/Easy)
	AIFeedback   string
	Timestamp    string
	TopicName    string
}

// RatingLabel returns a human-readable label for the rating.
func RatingLabel(rating int) string {
	switch rating {
	case int(fsrs.Again):
		return "Again"
	case int(fsrs.Hard):
		return "Hard"
	case int(fsrs.Good):
		return "Good"
	case int(fsrs.Easy):
		return "Easy"
	default:
		return "Unknown"
	}
}

// InteractionLog records on-demand conversations.
type InteractionLog struct {
	ID        int
	TopicIDs  StringList
	Summary   string
	Timestamp string
}

// LearningPoint represents a distinct fact or angle about a topic.
type LearningPoint struct {
	ID        int
	TopicID   string
	Content   string
	Source    string // "book", "conversation", "research"
	CreatedAt string
	UpdatedAt string
	// Joined
	TopicName string
}

// ChatMessage stores conversation history.
type ChatMessage struct {
	ID        int
	Role      string
	Content   string
	Timestamp string
}

// UserNote stores persistent user notes.
type UserNote struct {
	Key       string
	Value     string
	UpdatedAt string
}

// ChapterNames maps chapter numbers to titles.
var ChapterNames = map[int]string{
	1:  "Reliable, Scalable, and Maintainable Applications",
	2:  "Data Models and Query Languages",
	3:  "Storage and Retrieval",
	4:  "Encoding and Evolution",
	5:  "Replication",
	6:  "Partitioning",
	7:  "Transactions",
	8:  "The Trouble with Distributed Systems",
	9:  "Consistency and Consensus",
	10: "Batch Processing",
	11: "Stream Processing",
	12: "The Future of Data Systems",
}

// Stats structures for the web dashboard.

type TotalStats struct {
	TotalTopics  int
	TopicsSeen   int
	QuizAccuracy float64
	Streak       int
	TotalQuizzes int
	TotalLearningPoints int
}

type ChapterProgress struct {
	Chapter    int
	Name       string
	Total      int
	Seen       int
	AvgWeight  float64
	Topics     []TopicWithState
}

type ActivityDay struct {
	Date  string
	Count int
}

// StrengthClassification returns strength label based on FSRS stability (in days).
func StrengthClassification(stability float64, cardState int) string {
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

// StrengthDistribution counts topics by strength classification.
type StrengthDistribution struct {
	New      int
	Critical int
	Weak     int
	Moderate int
	Strong   int
}

// MasteryScore represents the composite DDIA mastery metric.
type MasteryScore struct {
	Overall     float64 // 0-100 composite
	Coverage    float64 // topics seen / total
	Strength    float64 // avg stability score
	Retention   float64 // 30-day success rate
	Recency     float64 // % reviewed within due window
	ColorClass  string  // "red", "yellow", "green"
}

// ReviewForecastDay represents one day in the 30-day forecast.
type ReviewForecastDay struct {
	Date       string
	Count      int
	ColorClass string // "green", "yellow", "red"
}

// DueTopicSummary is a topic that's due for review today.
type DueTopicSummary struct {
	TopicID       string
	TopicName     string
	Chapter       int
	SectionStart  string
	StrengthLabel string
	Stability     float64
}

// NewFSRSParams creates FSRS parameters with sensible defaults.
func NewFSRSParams() fsrs.Parameters {
	p := fsrs.DefaultParam()
	p.RequestRetention = 0.9
	p.EnableFuzz = true
	p.EnableShortTerm = true
	return p
}

// NewFSRSScheduler creates a new FSRS scheduler instance.
func NewFSRSScheduler() *fsrs.FSRS {
	return fsrs.NewFSRS(NewFSRSParams())
}

// TopicStateToFSRSCard converts a TopicState to an FSRS Card for scheduling.
func TopicStateToFSRSCard(ts TopicState) fsrs.Card {
	card := fsrs.Card{
		State:         fsrs.State(ts.CardState),
		Stability:     ts.Stability,
		Difficulty:    ts.Difficulty,
		Reps:          uint64(ts.Reps),
		Lapses:        uint64(ts.Lapses),
		ElapsedDays:   uint64(ts.ElapsedDays),
		ScheduledDays: uint64(ts.ScheduledDays),
	}
	if ts.Due != nil {
		if t, err := time.Parse("2006-01-02 15:04:05", *ts.Due); err == nil {
			card.Due = t
		}
	}
	if ts.LastQuiz != nil {
		if t, err := time.Parse("2006-01-02 15:04:05", *ts.LastQuiz); err == nil {
			card.LastReview = t
		}
	}
	return card
}

// FSRSCardToTopicStateFields extracts FSRS card fields back to topic state update values.
func FSRSCardToTopicStateFields(card fsrs.Card) (cardState int, stability, difficulty float64, due string, reps, lapses, elapsedDays, scheduledDays int) {
	cardState = int(card.State)
	stability = card.Stability
	difficulty = card.Difficulty
	due = card.Due.Format("2006-01-02 15:04:05")
	reps = int(card.Reps)
	lapses = int(card.Lapses)
	elapsedDays = int(card.ElapsedDays)
	scheduledDays = int(card.ScheduledDays)
	return
}
