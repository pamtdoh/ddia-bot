package templates

// Re-export types used by templates from the main package.
// Templates need their own type definitions since they're in a sub-package.

type TotalStats struct {
	TotalTopics         int
	TopicsSeen          int
	QuizAccuracy        float64
	Streak              int
	TotalQuizzes        int
	TotalLearningPoints int
}

type ChapterProgress struct {
	Chapter   int
	Name      string
	Total     int
	Seen      int
	Topics    []TopicWithState
}

type TopicWithState struct {
	ID            string
	Name          string
	Chapter       int
	SectionStart  string
	SectionEnd    string
	RelatedTopics []string
	SortOrder     int
	// State
	TopicID       string
	LastSeen      *string
	TimesSeen     int
	LastQuiz      *string
	QuizCorrect   int
	QuizTotal     int
	StatusLabel   string
	// FSRS fields (derived from point aggregates)
	CardState     int     // 0=New, 1=Learning, 2=Review, 3=Relearning
	Stability     float64 // min stability across points
	Difficulty    float64 // avg difficulty across points
	Due           *string // earliest due across points
	Reps          int
	Lapses        int
	LastRating    int // 1-4: Again/Hard/Good/Easy
	ElapsedDays   int
	ScheduledDays int
	StrengthLabel string // new/critical/weak/moderate/strong
	DuePointCount int    // number of due learning points
	TotalPoints   int    // total learning points
}

type LearningPoint struct {
	ID        int
	TopicID   string
	Content   string
	Source    string // "book", "conversation", "research"
	CreatedAt string
	UpdatedAt string
	TopicName string
}

type LearningPointWithState struct {
	LearningPoint
	CardState     int
	Stability     float64
	Difficulty    float64
	Due           *string
	Reps          int
	Lapses        int
	LastRating    int
	ElapsedDays   int
	ScheduledDays int
	StrengthLabel string
}

type PointReviewLogEntry struct {
	ID              int
	LearningPointID int
	TopicID         string
	TopicName       string
	SessionID       string
	RecallType      string // "unprompted", "nudged", "missed"
	Rating          int
	AIFeedback      string
	Timestamp       string
	PointContent    string
}

type ActivityDay struct {
	Date  string
	Count int
}

type WeeklyQuizSummary struct {
	QuizzesThisWeek int
	CorrectThisWeek int
	TopicsCovered   int
}

// FSRS-specific view models

type MasteryScore struct {
	Overall    float64 // 0-100 composite
	Coverage   float64 // %
	Strength   float64 // %
	Retention  float64 // %
	Recency    float64 // %
	ColorClass string  // "red", "yellow", "green"
}

type StrengthDistribution struct {
	New      int
	Critical int
	Weak     int
	Moderate int
	Strong   int
}

type ReviewForecastDay struct {
	Date       string
	Count      int
	ColorClass string // "green", "yellow", "red"
}

type DueTopicSummary struct {
	TopicID       string
	TopicName     string
	Chapter       int
	SectionStart  string
	StrengthLabel string
	Stability     float64
	DuePointCount int
}

// View models

type DashboardSummary struct {
	Stats          TotalStats
	Chapters       []ChapterProgress
	Activity       []ActivityDay
	LearningPoints []LearningPoint
	WeeklyQuiz     WeeklyQuizSummary
	Mastery        MasteryScore
	Strength       StrengthDistribution
	Forecast       []ReviewForecastDay
	DueTopics      []DueTopicSummary
	RetentionPct   float64
	ReviewCount    int
}

type TopicsPageView struct {
	Topics        []TopicWithState
	ChapterFilter string
	StatusFilter  string
}

type TopicDetailView struct {
	Topic          TopicWithState
	PointReviewLog []PointReviewLogEntry
	LearningPoints []LearningPointWithState
	Related        []TopicWithState
}

type ReviewsPageView struct {
	Entries          []PointReviewLogEntry
	Page             int
	TotalPages       int
	Total            int
	TopicFilter      string
	ResultFilter     string
	RecallTypeFilter string
	AllTopics        []TopicWithState
}
