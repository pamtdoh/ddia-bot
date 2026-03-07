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
		view := buildTopicDetailView(db, id, r)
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
		wq := db.GetWeeklyReviewSummary()
		templates.StatsCards(stats, wq.ReviewsThisWeek).Render(r.Context(), w)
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

	mux.HandleFunc("GET /partials/weekly-review", func(w http.ResponseWriter, r *http.Request) {
		wq := convertWeeklyReview(db.GetWeeklyReviewSummary())
		templates.WeeklyReviewCard(wq).Render(r.Context(), w)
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
		TotalTopics:    s.TotalTopics,
		TopicsSeen:     s.TopicsSeen,
		ReviewAccuracy: s.ReviewAccuracy,
		Streak:         s.Streak,
		TotalReviews:   s.TotalReviews,
		DuePoints:      s.DuePoints,
	}
}

func convertTopic(t TopicWithState) templates.TopicWithState {
	return templates.TopicWithState{
		ID:             t.ID,
		Name:           t.Name,
		Chapter:        t.Chapter,
		SectionStart:   t.SectionStart,
		SectionEnd:     t.SectionEnd,
		RelatedTopics:  []string(t.RelatedTopics),
		SortOrder:      t.SortOrder,
		TopicID:        t.TopicState.TopicID,
		LastSeen:       t.TopicState.LastSeen,
		TimesSeen:      t.TimesSeen,
		LastReview:     t.TopicState.LastReview,
		ReviewCorrect:  t.ReviewCorrect,
		ReviewTotal:    t.ReviewTotal,
		StatusLabel:    t.StatusLabel,
		CardState:      t.CardState,
		Stability:      t.Stability,
		Difficulty:     t.Difficulty,
		Due:            t.TopicState.Due,
		Reps:           t.Reps,
		Lapses:         t.Lapses,
		LastRating:     t.LastRating,
		ElapsedDays:    t.ElapsedDays,
		ScheduledDays:  t.ScheduledDays,
		StrengthLabel:  t.StrengthLabel,
		DuePointCount:  t.DuePointCount,
		TotalPoints:    t.TotalPoints,
		ReviewedPoints: t.ReviewedPoints,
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

func convertWeeklyReview(wq WeeklyReviewSummary) templates.WeeklyReviewSummary {
	return templates.WeeklyReviewSummary{
		ReviewsThisWeek: wq.ReviewsThisWeek,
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

func convertRecentReviewSessions(sessions []RecentReviewSession) []templates.RecentReviewSession {
	result := make([]templates.RecentReviewSession, len(sessions))
	for i, s := range sessions {
		result[i] = templates.RecentReviewSession{
			SessionID:      s.SessionID,
			TopicID:        s.TopicID,
			TopicName:      s.TopicName,
			Timestamp:      s.Timestamp,
			PointCount:     s.PointCount,
			Good:           s.Good,
			Weak:           s.Weak,
			OverallQuality: s.OverallQuality,
		}
	}
	return result
}

func convertReviewSession(s ReviewSession) templates.ReviewSession {
	return templates.ReviewSession{
		SessionID:      s.SessionID,
		TopicID:        s.TopicID,
		TopicName:      s.TopicName,
		Timestamp:      s.Timestamp,
		EntryCount:     s.EntryCount,
		Unprompted:     s.Unprompted,
		Nudged:         s.Nudged,
		Missed:         s.Missed,
		Good:           s.Good,
		Weak:           s.Weak,
		OverallQuality: s.OverallQuality,
		AISummary:      s.AISummary,
		Entries:        convertPointReviewLogs(s.Entries),
	}
}

func convertReviewSessions(sessions []ReviewSession) []templates.ReviewSession {
	result := make([]templates.ReviewSession, len(sessions))
	for i, s := range sessions {
		result[i] = convertReviewSession(s)
	}
	return result
}

// View builders

func buildDashboardSummary(db *DB) templates.DashboardSummary {
	retentionPct, reviewCount := db.GetRetentionRate()

	return templates.DashboardSummary{
		Stats:         convertStats(db.GetTotalStats()),
		Activity:      convertActivity(db.GetActivityHeatmap(90)),
		RecentReviews: convertRecentReviewSessions(db.GetRecentReviewSessions(5)),
		WeeklyReview:  convertWeeklyReview(db.GetWeeklyReviewSummary()),
		Mastery:       convertMastery(db.GetMasteryScore()),
		Strength:      convertStrengthDist(db.GetStrengthDistribution()),
		Forecast:      convertForecast(db.GetReviewForecast()),
		DueTopics:     convertDueTopics(db.GetDueTopics()),
		RetentionPct:  retentionPct,
		ReviewCount:   reviewCount,
	}
}

func buildTopicsPageView(db *DB, chapterFilter, statusFilter string) templates.TopicsPageView {
	topics, _ := db.GetAllTopicsWithState()

	var chapterNum int
	if chapterFilter != "" {
		chapterNum, _ = strconv.Atoi(chapterFilter)
	}

	filtered := make([]TopicWithState, 0, len(topics))
	for _, t := range topics {
		if chapterFilter != "" && t.Chapter != chapterNum {
			continue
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

func buildTopicDetailView(db *DB, topicID string, r *http.Request) *templates.TopicDetailView {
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

	var ratingCounts [5]int
	for _, e := range reviewLog {
		if e.Rating >= 1 && e.Rating <= 4 {
			ratingCounts[e.Rating]++
		}
	}

	viewMode := r.URL.Query().Get("review_view")

	var sessions []ReviewSession
	if viewMode == "sessions" {
		sessions, _, _ = db.GetReviewSessions(100, 0, topicID)
	}

	return &templates.TopicDetailView{
		Topic:             convertTopic(*topic),
		PointReviewLog:    convertPointReviewLogs(reviewLog),
		LearningPoints:    convertLearningPointsWithState(points),
		Related:           convertTopics(related),
		RatingCounts:      ratingCounts,
		TotalPointReviews: len(reviewLog),
		Sessions:          convertReviewSessions(sessions),
		ReviewViewMode:    viewMode,
	}
}

func buildReviewsPageView(db *DB, r *http.Request) templates.ReviewsPageView {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	topicFilter := r.URL.Query().Get("topic")
	resultFilter := r.URL.Query().Get("result")
	recallTypeFilter := r.URL.Query().Get("recall_type")
	viewMode := r.URL.Query().Get("view")

	allTopics, _ := db.GetAllTopicsWithState()

	if viewMode == "sessions" {
		perPage := 10
		sessions, total, _ := db.GetReviewSessions(perPage, (page-1)*perPage, topicFilter)
		totalPages := (total + perPage - 1) / perPage
		if totalPages < 1 {
			totalPages = 1
		}
		return templates.ReviewsPageView{
			Page:         page,
			TotalPages:   totalPages,
			Total:        total,
			TopicFilter:  topicFilter,
			AllTopics:    convertTopics(allTopics),
			ViewMode:     "sessions",
			Sessions:     convertReviewSessions(sessions),
		}
	}

	perPage := 20
	entries, total, _ := db.GetPointReviewLog(perPage, (page-1)*perPage, topicFilter, resultFilter, recallTypeFilter)
	totalPages := (total + perPage - 1) / perPage
	if totalPages < 1 {
		totalPages = 1
	}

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
