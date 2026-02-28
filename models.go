package main

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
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

// TopicState tracks per-topic learning progress.
type TopicState struct {
	TopicID      string
	LastSeen     *string
	TimesSeen    int
	LastQuiz     *string
	QuizCorrect  int
	QuizTotal    int
	SRWeight     float64
}

// TopicWithState combines topic metadata with learning state.
type TopicWithState struct {
	Topic
	TopicState
	StatusLabel string
}

// QuizLogEntry records a single quiz question/answer.
type QuizLogEntry struct {
	ID         int
	TopicID    string
	Question   string
	UserAnswer string
	Correct    bool
	AIFeedback string
	Timestamp  string
	// Joined
	TopicName string
}

// InteractionLog records on-demand conversations.
type InteractionLog struct {
	ID        int
	TopicIDs  StringList
	Summary   string
	Timestamp string
}

// DailyCard records a sent concept card.
type DailyCard struct {
	ID          int
	TopicID     string
	CardContent string
	SentAt      string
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
	TotalCards   int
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
