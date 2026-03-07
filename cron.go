package main

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

func StartCron(bot *Bot, cardHour int, tz *time.Location) *cron.Cron {
	c := cron.New(cron.WithLocation(tz))

	// Daily learning point refinement
	dailySpec := fmt.Sprintf("0 %d * * *", cardHour)
	c.AddFunc(dailySpec, func() {
		go runDailyRefinement(bot)
	})

	// Weekly review on Sundays
	weeklySpec := fmt.Sprintf("0 %d * * 0", cardHour)
	c.AddFunc(weeklySpec, func() {
		go runWeeklyReview(bot)
	})

	c.Start()
	log.Printf("cron started: daily refinement at %d:00, weekly review Sundays at %d:00 (%s)", cardHour, cardHour, tz)
	return c
}

func runDailyRefinement(bot *Bot) {
	topics, err := PickTopicsForRefinement(bot.db)
	if err != nil || len(topics) == 0 {
		log.Printf("daily refinement: no topics available: %v", err)
		return
	}

	// Build refinement tasks for each topic
	var taskParts []string
	for _, topic := range topics {
		count := bot.db.CountLearningPointsForTopic(topic.ID)
		if count == 0 {
			taskParts = append(taskParts, fmt.Sprintf(
				`**Seed topic "%s" (id: %s, Chapter %d):** This topic has 0 learning points. Read chapter %d from the docs directory, then generate 5-10 foundational learning points following the seeding instructions. Add each with: %s %s add-learning-point %s "<content>" book`,
				topic.Name, topic.ID, topic.Chapter, topic.Chapter,
				bot.helperPath, bot.dbPath, topic.ID))
		} else {
			taskParts = append(taskParts, fmt.Sprintf(
				`**Refine topic "%s" (id: %s, Chapter %d, %d existing points):** List current points with: %s %s list-learning-points %s — then follow the refinement instructions to add gaps, merge overlaps, update weak points, or delete redundant ones. Check recent reviews: sqlite3 %s "SELECT lp.content, prl.rating, prl.recall_type, prl.ai_feedback FROM point_review_log prl JOIN learning_points lp ON prl.learning_point_id = lp.id WHERE prl.topic_id = '%s' ORDER BY prl.timestamp DESC LIMIT 10"`,
				topic.Name, topic.ID, topic.Chapter, count,
				bot.helperPath, bot.dbPath, topic.ID,
				bot.dbPath, topic.ID))
		}
	}

	task := fmt.Sprintf(`Daily learning point refinement. Process these topics:

%s

For each topic, execute the dbhelper commands to add/update/merge/delete learning points as needed.

After processing all topics, output a brief Telegram summary of what changed. Format:
*Daily Refinement Complete*
• [Topic Name]: [what changed, e.g. "Added 3 new points", "Merged 2 overlapping points", "Updated 1 weak point"]

Keep the summary concise. Format for Telegram with *bold* headers.`, strings.Join(taskParts, "\n\n"))

	response, err := InvokeClaudeDailyCron(bot.dbPath, bot.helperPath, bot.docsPath, bot.webBaseURL, cronNotesContent(bot), task)
	if err != nil {
		log.Printf("daily refinement failed: %v", err)
		var names []string
		for _, t := range topics {
			names = append(names, t.Name)
		}
		response = fmt.Sprintf("*Daily Refinement*\n\nI tried to refine learning points for %s but ran into an issue. I'll try again tomorrow!", strings.Join(names, ", "))
	}

	bot.sendCronMessage(response)
	log.Printf("daily refinement completed for %d topics", len(topics))
}

func runWeeklyReview(bot *Bot) {
	topics, err := PickWeeklyReviewTopics(bot.db, 5)
	if err != nil || len(topics) == 0 {
		log.Printf("weekly review: no topics available: %v", err)
		return
	}

	// Build topic list with FSRS context
	var topicList []string
	for _, t := range topics {
		status := fmt.Sprintf("stability: %.0fd, %s", t.Stability, t.StrengthLabel)
		if t.ReviewTotal > 0 {
			accuracy := float64(t.ReviewCorrect) / float64(t.ReviewTotal) * 100
			status += fmt.Sprintf(", %.0f%% accuracy", accuracy)
		}
		topicList = append(topicList, fmt.Sprintf("• %s (Ch%d — %s)", t.Name, t.Chapter, status))
	}

	// Get weekly summary for context
	summary := bot.db.GetWeeklyReviewSummary()
	mastery := bot.db.GetMasteryScore()
	dist := bot.db.GetStrengthDistribution()

	// Get stability growth info
	var stabilityContext string
	allTopics, _ := bot.db.GetAllTopicsWithState()
	var improvedCount int
	for _, t := range allTopics {
		if t.Stability >= 14 && t.TimesSeen > 0 {
			improvedCount++
		}
	}
	if improvedCount > 0 {
		stabilityContext = fmt.Sprintf("\n%d topics have reached Moderate or Strong stability (14+ days).", improvedCount)
	}

	task := fmt.Sprintf(`It's Sunday — time for the weekly summary and review!

This week's study stats: %d reviews completed, %d correct, %d topics covered.
Mastery Score: %.0f/100 (Coverage: %.0f%%, Strength: %.0f%%, Retention: %.0f%%)
Strength distribution: %d Critical, %d Weak, %d Moderate, %d Strong%s

Topics selected for this week's review (based on FSRS — most critical/weak first):
%s

Instructions:
1. Send a message to the user with the weekly summary
2. Show their mastery progress and any stability improvements
3. Mention the SR loop: "Study → Review → Strengthen → Longer intervals → Fewer reviews"
4. List the topics that will be covered with their strength labels
5. Tell them to reply when they're ready to start
6. The actual review will happen interactively through the normal conversation flow

Do NOT ask review questions yet — just send the introduction message.
Format for Telegram with *bold* headers.`,
		summary.ReviewsThisWeek, summary.CorrectThisWeek, summary.TopicsCovered,
		mastery.Overall, mastery.Coverage, mastery.Strength, mastery.Retention,
		dist.Critical, dist.Weak, dist.Moderate, dist.Strong,
		stabilityContext,
		strings.Join(topicList, "\n"))

	response, err := InvokeClaudeWeeklyCron(bot.dbPath, bot.helperPath, bot.docsPath, bot.webBaseURL, cronNotesContent(bot), task)
	if err != nil {
		log.Printf("weekly review initiation failed: %v", err)
		// Rich fallback
		response = fmt.Sprintf("*Weekly Review Time!*\n\nThis week we'll cover:\n%s\n\nReply when you're ready to start!", strings.Join(topicList, "\n"))
	}

	bot.sendCronMessage(response)
	log.Printf("weekly review initiated with %d topics", len(topics))
}

func cronNotesContent(bot *Bot) string {
	return bot.formatNotes()
}
