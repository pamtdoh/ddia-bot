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

	// Reviews (point review log)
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
		TotalTopics:         s.TotalTopics,
		TopicsSeen:          s.TopicsSeen,
		QuizAccuracy:        s.QuizAccuracy,
		Streak:              s.Streak,
		TotalQuizzes:        s.TotalQuizzes,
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
		StatusLabel:   t.StatusLabel,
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
		DuePointCount: t.DuePointCount,
		TotalPoints:   t.TotalPoints,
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

func convertLearningPointWithState(p LearningPointWithState) templates.LearningPointWithState {
	return templates.LearningPointWithState{
		LearningPoint: convertLearningPoint(p.LearningPoint),
		CardState:     p.CardState,
		Stability:     p.Stability,
		Difficulty:    p.Difficulty,
		Due:           p.Due,
		Reps:          p.Reps,
		Lapses:        p.Lapses,
		LastRating:    p.LastRating,
		ElapsedDays:   p.ElapsedDays,
		ScheduledDays: p.ScheduledDays,
		StrengthLabel: p.StrengthLabel,
	}
}

func convertLearningPointsWithState(points []LearningPointWithState) []templates.LearningPointWithState {
	result := make([]templates.LearningPointWithState, len(points))
	for i, p := range points {
		result[i] = convertLearningPointWithState(p)
	}
	return result
}

func convertPointReviewLog(e PointReviewLogEntry) templates.PointReviewLogEntry {
	return templates.PointReviewLogEntry{
		ID:              e.ID,
		LearningPointID: e.LearningPointID,
		TopicID:         e.TopicID,
		TopicName:       e.TopicName,
		SessionID:       e.SessionID,
		RecallType:      e.RecallType,
		Rating:          e.Rating,
		AIFeedback:      e.AIFeedback,
		Timestamp:       e.Timestamp,
		PointContent:    e.PointContent,
	}
}

func convertPointReviewLogs(entries []PointReviewLogEntry) []templates.PointReviewLogEntry {
	result := make([]templates.PointReviewLogEntry, len(entries))
	for i, e := range entries {
		result[i] = convertPointReviewLog(e)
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
			DuePointCount: t.DuePointCount,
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

	reviewLog, _ := db.GetPointReviewLogForTopic(topicID)
	points, _ := db.GetLearningPointsWithState(topicID)

	var related []TopicWithState
	for _, relID := range topic.RelatedTopics {
		if rel, err := db.GetTopicWithState(relID); err == nil {
			related = append(related, *rel)
		}
	}

	return &templates.TopicDetailView{
		Topic:          convertTopic(*topic),
		PointReviewLog: convertPointReviewLogs(reviewLog),
		LearningPoints: convertLearningPointsWithState(points),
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
	recallTypeFilter := r.URL.Query().Get("recall_type")

	entries, total, _ := db.GetPointReviewLog(perPage, (page-1)*perPage, topicFilter, resultFilter, recallTypeFilter)

	totalPages := (total + perPage - 1) / perPage
	if totalPages < 1 {
		totalPages = 1
	}

	allTopics, _ := db.GetAllTopicsWithState()

	return templates.ReviewsPageView{
		Entries:          convertPointReviewLogs(entries),
		Page:             page,
		TotalPages:       totalPages,
		Total:            total,
		TopicFilter:      topicFilter,
		ResultFilter:     resultFilter,
		RecallTypeFilter: recallTypeFilter,
		AllTopics:        convertTopics(allTopics),
	}
}
