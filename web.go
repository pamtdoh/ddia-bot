package main

import (
	"fmt"
	"log"
	"net/http"
	"strconv"

	"github.com/a-h/templ"

	"ddia-bot/templates"
)

func StartWeb(db *DB, port string) {
	mux := http.NewServeMux()

	// Dashboard
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		summary := buildDashboardSummary(db)
		templ.Handler(templates.Dashboard(summary)).ServeHTTP(w, r)
	})

	// Topics list
	mux.HandleFunc("GET /topics", func(w http.ResponseWriter, r *http.Request) {
		chapter := r.URL.Query().Get("chapter")
		status := r.URL.Query().Get("status")
		view := buildTopicsPageView(db, chapter, status)
		templ.Handler(templates.TopicsPage(view)).ServeHTTP(w, r)
	})

	// Topic detail
	mux.HandleFunc("GET /topics/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		view := buildTopicDetailView(db, id)
		if view == nil {
			http.NotFound(w, r)
			return
		}
		templ.Handler(templates.TopicDetailPage(*view)).ServeHTTP(w, r)
	})

	// Chapters
	mux.HandleFunc("GET /chapters", func(w http.ResponseWriter, r *http.Request) {
		chapters := convertChapters(db.GetChapterProgress())
		templ.Handler(templates.ChaptersPage(chapters)).ServeHTTP(w, r)
	})

	// Reviews (quiz log)
	mux.HandleFunc("GET /reviews", func(w http.ResponseWriter, r *http.Request) {
		view := buildReviewsPageView(db, r)
		templ.Handler(templates.ReviewsPage(view)).ServeHTTP(w, r)
	})

	// HTMX partials
	mux.HandleFunc("GET /partials/stats", func(w http.ResponseWriter, r *http.Request) {
		stats := convertStats(db.GetTotalStats())
		templates.StatsCards(stats).Render(r.Context(), w)
	})

	mux.HandleFunc("GET /partials/chapters", func(w http.ResponseWriter, r *http.Request) {
		chapters := convertChapters(db.GetChapterProgress())
		templates.ChapterBars(chapters).Render(r.Context(), w)
	})

	mux.HandleFunc("GET /partials/heatmap", func(w http.ResponseWriter, r *http.Request) {
		activity := convertActivity(db.GetActivityHeatmap(90))
		stats := db.GetTotalStats()
		templates.Heatmap(activity, stats.Streak).Render(r.Context(), w)
	})

	mux.HandleFunc("GET /partials/recent-learning-points", func(w http.ResponseWriter, r *http.Request) {
		points, _ := db.GetRecentLearningPointChanges(10)
		templates.RecentLearningPoints(convertLearningPoints(points)).Render(r.Context(), w)
	})

	mux.HandleFunc("GET /partials/weekly-quiz", func(w http.ResponseWriter, r *http.Request) {
		wq := convertWeeklyQuiz(db.GetWeeklyQuizSummary())
		templates.WeeklyQuizCard(wq).Render(r.Context(), w)
	})

	mux.HandleFunc("GET /partials/topics", func(w http.ResponseWriter, r *http.Request) {
		chapter := r.URL.Query().Get("chapter")
		status := r.URL.Query().Get("status")
		view := buildTopicsPageView(db, chapter, status)
		templates.TopicsTable(view.Topics).Render(r.Context(), w)
	})

	// Serve docs (DDIA book at /docs/ddia/)
	mux.Handle("GET /docs/", http.StripPrefix("/docs/", http.FileServer(http.Dir("docs"))))

	addr := fmt.Sprintf(":%s", port)
	log.Printf("web dashboard starting on http://localhost%s", addr)
	go func() {
		if err := http.ListenAndServe(addr, mux); err != nil {
			log.Printf("web server error: %v", err)
		}
	}()
}

// Type converters from main package types to templates package types

func convertStats(s TotalStats) templates.TotalStats {
	return templates.TotalStats{
		TotalTopics:  s.TotalTopics,
		TopicsSeen:   s.TopicsSeen,
		QuizAccuracy: s.QuizAccuracy,
		Streak:       s.Streak,
		TotalQuizzes: s.TotalQuizzes,
		TotalLearningPoints: s.TotalLearningPoints,
	}
}

func convertTopic(t TopicWithState) templates.TopicWithState {
	return templates.TopicWithState{
		ID:            t.ID,
		Name:          t.Name,
		Chapter:       t.Chapter,
		SectionStart:  t.SectionStart,
		SectionEnd:    t.SectionEnd,
		RelatedTopics: []string(t.RelatedTopics),
		SortOrder:     t.SortOrder,
		TopicID:       t.TopicState.TopicID,
		LastSeen:      t.TopicState.LastSeen,
		TimesSeen:     t.TimesSeen,
		LastQuiz:      t.TopicState.LastQuiz,
		QuizCorrect:   t.QuizCorrect,
		QuizTotal:     t.QuizTotal,
		SRWeight:      t.SRWeight,
		StatusLabel:   t.StatusLabel,
		// FSRS fields
		CardState:     t.CardState,
		Stability:     t.Stability,
		Difficulty:    t.Difficulty,
		Due:           t.TopicState.Due,
		Reps:          t.Reps,
		Lapses:        t.Lapses,
		LastRating:    t.LastRating,
		ElapsedDays:   t.ElapsedDays,
		ScheduledDays: t.ScheduledDays,
		StrengthLabel: t.StrengthLabel,
	}
}

func convertTopics(topics []TopicWithState) []templates.TopicWithState {
	result := make([]templates.TopicWithState, len(topics))
	for i, t := range topics {
		result[i] = convertTopic(t)
	}
	return result
}

func convertChapter(ch ChapterProgress) templates.ChapterProgress {
	return templates.ChapterProgress{
		Chapter:   ch.Chapter,
		Name:      ch.Name,
		Total:     ch.Total,
		Seen:      ch.Seen,
		AvgWeight: ch.AvgWeight,
		Topics:    convertTopics(ch.Topics),
	}
}

func convertChapters(chapters []ChapterProgress) []templates.ChapterProgress {
	result := make([]templates.ChapterProgress, len(chapters))
	for i, ch := range chapters {
		result[i] = convertChapter(ch)
	}
	return result
}

func convertLearningPoint(p LearningPoint) templates.LearningPoint {
	return templates.LearningPoint{
		ID:        p.ID,
		TopicID:   p.TopicID,
		Content:   p.Content,
		Source:    p.Source,
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
		TopicName: p.TopicName,
	}
}

func convertLearningPoints(points []LearningPoint) []templates.LearningPoint {
	result := make([]templates.LearningPoint, len(points))
	for i, p := range points {
		result[i] = convertLearningPoint(p)
	}
	return result
}

func convertQuiz(q QuizLogEntry) templates.QuizLogEntry {
	return templates.QuizLogEntry{
		ID:         q.ID,
		TopicID:    q.TopicID,
		Question:   q.Question,
		UserAnswer: q.UserAnswer,
		Correct:    q.Correct,
		Rating:     q.Rating,
		AIFeedback: q.AIFeedback,
		Timestamp:  q.Timestamp,
		TopicName:  q.TopicName,
	}
}

func convertQuizzes(quizzes []QuizLogEntry) []templates.QuizLogEntry {
	result := make([]templates.QuizLogEntry, len(quizzes))
	for i, q := range quizzes {
		result[i] = convertQuiz(q)
	}
	return result
}

func convertWeeklyQuiz(wq WeeklyQuizSummary) templates.WeeklyQuizSummary {
	return templates.WeeklyQuizSummary{
		QuizzesThisWeek: wq.QuizzesThisWeek,
		CorrectThisWeek: wq.CorrectThisWeek,
		TopicsCovered:   wq.TopicsCovered,
	}
}

func convertActivity(activity []ActivityDay) []templates.ActivityDay {
	result := make([]templates.ActivityDay, len(activity))
	for i, a := range activity {
		result[i] = templates.ActivityDay{Date: a.Date, Count: a.Count}
	}
	return result
}

func convertMastery(m MasteryScore) templates.MasteryScore {
	return templates.MasteryScore{
		Overall:    m.Overall,
		Coverage:   m.Coverage,
		Strength:   m.Strength,
		Retention:  m.Retention,
		Recency:    m.Recency,
		ColorClass: m.ColorClass,
	}
}

func convertStrengthDist(d StrengthDistribution) templates.StrengthDistribution {
	return templates.StrengthDistribution{
		New:      d.New,
		Critical: d.Critical,
		Weak:     d.Weak,
		Moderate: d.Moderate,
		Strong:   d.Strong,
	}
}

func convertForecast(forecast []ReviewForecastDay) []templates.ReviewForecastDay {
	result := make([]templates.ReviewForecastDay, len(forecast))
	for i, d := range forecast {
		result[i] = templates.ReviewForecastDay{
			Date:       d.Date,
			Count:      d.Count,
			ColorClass: d.ColorClass,
		}
	}
	return result
}

func convertDueTopics(topics []DueTopicSummary) []templates.DueTopicSummary {
	result := make([]templates.DueTopicSummary, len(topics))
	for i, t := range topics {
		result[i] = templates.DueTopicSummary{
			TopicID:       t.TopicID,
			TopicName:     t.TopicName,
			Chapter:       t.Chapter,
			SectionStart:  t.SectionStart,
			StrengthLabel: t.StrengthLabel,
			Stability:     t.Stability,
		}
	}
	return result
}

// View builders

func buildDashboardSummary(db *DB) templates.DashboardSummary {
	points, _ := db.GetRecentLearningPointChanges(10)
	retentionPct, reviewCount := db.GetRetentionRate()

	return templates.DashboardSummary{
		Stats:          convertStats(db.GetTotalStats()),
		Chapters:       convertChapters(db.GetChapterProgress()),
		Activity:       convertActivity(db.GetActivityHeatmap(90)),
		LearningPoints: convertLearningPoints(points),
		WeeklyQuiz:     convertWeeklyQuiz(db.GetWeeklyQuizSummary()),
		Mastery:        convertMastery(db.GetMasteryScore()),
		Strength:       convertStrengthDist(db.GetStrengthDistribution()),
		Forecast:       convertForecast(db.GetReviewForecast()),
		DueTopics:      convertDueTopics(db.GetDueTopics()),
		RetentionPct:   retentionPct,
		ReviewCount:    reviewCount,
	}
}

func buildTopicsPageView(db *DB, chapterFilter, statusFilter string) templates.TopicsPageView {
	topics, _ := db.GetAllTopicsWithState()

	var filtered []TopicWithState
	for _, t := range topics {
		if chapterFilter != "" {
			ch, _ := strconv.Atoi(chapterFilter)
			if t.Chapter != ch {
				continue
			}
		}
		if statusFilter != "" && t.StatusLabel != statusFilter {
			continue
		}
		filtered = append(filtered, t)
	}

	return templates.TopicsPageView{
		Topics:        convertTopics(filtered),
		ChapterFilter: chapterFilter,
		StatusFilter:  statusFilter,
	}
}

func buildTopicDetailView(db *DB, topicID string) *templates.TopicDetailView {
	topic, err := db.GetTopicWithState(topicID)
	if err != nil {
		return nil
	}

	quizzes, _ := db.GetQuizLogForTopic(topicID)
	points, _ := db.GetLearningPointsForTopic(topicID)

	var related []TopicWithState
	for _, relID := range topic.RelatedTopics {
		if rel, err := db.GetTopicWithState(relID); err == nil {
			related = append(related, *rel)
		}
	}

	return &templates.TopicDetailView{
		Topic:          convertTopic(*topic),
		Quizzes:        convertQuizzes(quizzes),
		LearningPoints: convertLearningPoints(points),
		Related:        convertTopics(related),
	}
}

func buildReviewsPageView(db *DB, r *http.Request) templates.ReviewsPageView {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	perPage := 20
	topicFilter := r.URL.Query().Get("topic")
	resultFilter := r.URL.Query().Get("result")

	entries, total, _ := db.GetQuizLog(perPage, (page-1)*perPage, topicFilter, resultFilter)

	totalPages := (total + perPage - 1) / perPage
	if totalPages < 1 {
		totalPages = 1
	}

	allTopics, _ := db.GetAllTopicsWithState()

	return templates.ReviewsPageView{
		Entries:      convertQuizzes(entries),
		Page:         page,
		TotalPages:   totalPages,
		Total:        total,
		TopicFilter:  topicFilter,
		ResultFilter: resultFilter,
		AllTopics:    convertTopics(allTopics),
	}
}
