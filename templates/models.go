package templates

// Re-export types used by templates from the main package.
// Templates need their own type definitions since they're in a sub-package.

type TotalStats struct {
	TotalTopics  int
	TopicsSeen   int
	QuizAccuracy float64
	Streak       int
	TotalQuizzes int
	TotalCards   int
}

type ChapterProgress struct {
	Chapter   int
	Name      string
	Total     int
	Seen      int
	AvgWeight float64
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
	TopicID     string
	LastSeen    *string
	TimesSeen   int
	LastQuiz    *string
	QuizCorrect int
	QuizTotal   int
	SRWeight    float64
	StatusLabel string
}

type QuizLogEntry struct {
	ID         int
	TopicID    string
	Question   string
	UserAnswer string
	Correct    bool
	AIFeedback string
	Timestamp  string
	TopicName  string
}

type DailyCard struct {
	ID          int
	TopicID     string
	CardContent string
	SentAt      string
	TopicName   string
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

// View models

type DashboardSummary struct {
	Stats       TotalStats
	Chapters    []ChapterProgress
	Activity    []ActivityDay
	Cards       []DailyCard
	WeeklyQuiz  WeeklyQuizSummary
}

type TopicsPageView struct {
	Topics        []TopicWithState
	ChapterFilter string
	StatusFilter  string
}

type TopicDetailView struct {
	Topic   TopicWithState
	Quizzes []QuizLogEntry
	Cards   []DailyCard
	Related []TopicWithState
}

type ReviewsPageView struct {
	Entries      []QuizLogEntry
	Page         int
	TotalPages   int
	Total        int
	TopicFilter  string
	ResultFilter string
	AllTopics    []TopicWithState
}
