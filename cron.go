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

	// Daily concept card
	dailySpec := fmt.Sprintf("0 %d * * *", cardHour)
	c.AddFunc(dailySpec, func() {
		go runDailyCard(bot)
	})

	// Weekly quiz on Sundays
	weeklySpec := fmt.Sprintf("0 %d * * 0", cardHour)
	c.AddFunc(weeklySpec, func() {
		go runWeeklyQuiz(bot)
	})

	c.Start()
	log.Printf("cron started: daily card at %d:00, weekly quiz Sundays at %d:00 (%s)", cardHour, cardHour, tz)
	return c
}

func runDailyCard(bot *Bot) {
	topic, err := PickTopicForCard(bot.db)
	if err != nil || topic == nil {
		log.Printf("daily card: no topic available: %v", err)
		return
	}

	// Check burnout indicators for adaptive messaging
	burnout := bot.db.GetBurnoutIndicators()

	var task string
	if burnout.MissedDays >= 4 {
		// Gentle recovery mode — keep it short and warm
		task = fmt.Sprintf(`Generate a very brief, warm daily concept card for: "%s" (id: %s, Chapter %d).

The user has been away for a few days. Keep the tone gentle and welcoming — no pressure.
Write just 2-3 short paragraphs with the key idea. Make it interesting, not overwhelming.

After generating:
1. Save: %s %s save-card %s "<card_content>"
2. Mark seen: %s %s mark-seen %s

Format for Telegram with *bold* header. Add a warm greeting like "Welcome back!" at the start.`,
			topic.Name, topic.ID, topic.Chapter,
			bot.helperPath, bot.dbPath, topic.ID,
			bot.helperPath, bot.dbPath, topic.ID)
	} else {
		// Normal mode — full concept card
		task = fmt.Sprintf(`Generate a daily concept card for: "%s" (id: %s, Chapter %d).

Instructions:
1. Read the chapter %d content from the docs directory
2. Write a 3-5 paragraph concept card covering:
   - Core concept and why it matters
   - How it works (mechanism/algorithm)
   - Trade-offs and comparisons
   - Real-world examples
   - Connection to related topics: %s
3. Save the card: %s %s save-card %s "<card_content>"
4. Mark seen: %s %s mark-seen %s
5. Output only the concept card text to send to the user.

Format the output as a Telegram message with the topic name as a *bold* header.`,
			topic.Name, topic.ID, topic.Chapter,
			topic.Chapter,
			formatRelated(topic.RelatedTopics),
			bot.helperPath, bot.dbPath, topic.ID,
			bot.helperPath, bot.dbPath, topic.ID)
	}

	response, err := InvokeClaudeCron(bot.dbPath, bot.helperPath, bot.docsPath, bot.webBaseURL, cronNotesContent(bot), task)
	if err != nil {
		log.Printf("daily card generation failed: %v", err)
		// Fallback with a useful static card
		response = fmt.Sprintf("*Today's Topic: %s*\n(Chapter %d)\n\nI couldn't generate the full card today, but try asking me about this topic! You can say:\n\n• \"Tell me about %s\"\n• \"Quiz me on %s\"",
			topic.Name, topic.Chapter, topic.Name, topic.Name)
	}

	bot.sendCronMessage(response)
	log.Printf("daily card sent for topic: %s", topic.ID)
}

func runWeeklyQuiz(bot *Bot) {
	topics, err := PickWeeklyQuizTopics(bot.db, 5)
	if err != nil || len(topics) == 0 {
		log.Printf("weekly quiz: no topics available: %v", err)
		return
	}

	// Build topic list with context
	var topicList []string
	for _, t := range topics {
		status := ""
		if t.QuizTotal > 0 {
			accuracy := float64(t.QuizCorrect) / float64(t.QuizTotal) * 100
			status = fmt.Sprintf(" — %.0f%% accuracy", accuracy)
		}
		topicList = append(topicList, fmt.Sprintf("• %s (Ch%d%s)", t.Name, t.Chapter, status))
	}

	// Get weekly summary for context
	summary := bot.db.GetWeeklyQuizSummary()

	task := fmt.Sprintf(`It's Sunday — time for the weekly quiz!

This week's study stats: %d quizzes taken, %d correct, %d topics covered.

Topics selected for this week's quiz (based on SR weights):
%s

Instructions:
1. Send a message to the user introducing the weekly quiz
2. Include a brief note about their week (if they had quizzes, mention their accuracy)
3. List the topics that will be covered
4. Tell them to reply when they're ready to start
5. The actual quiz will happen interactively through the normal conversation flow

Do NOT ask quiz questions yet — just send the introduction message.
Format for Telegram with *bold* headers.`,
		summary.QuizzesThisWeek, summary.CorrectThisWeek, summary.TopicsCovered,
		strings.Join(topicList, "\n"))

	response, err := InvokeClaudeCron(bot.dbPath, bot.helperPath, bot.docsPath, bot.webBaseURL, cronNotesContent(bot), task)
	if err != nil {
		log.Printf("weekly quiz initiation failed: %v", err)
		// Rich fallback
		response = fmt.Sprintf("*Weekly Quiz Time!*\n\nThis week we'll cover:\n%s\n\nReply when you're ready to start!", strings.Join(topicList, "\n"))
	}

	bot.sendCronMessage(response)
	log.Printf("weekly quiz initiated with %d topics", len(topics))
}

func cronNotesContent(bot *Bot) string {
	return bot.formatNotes()
}

func formatRelated(topics StringList) string {
	if len(topics) == 0 {
		return "none"
	}
	return strings.Join(topics, ", ")
}
