package main

import (
	"encoding/csv"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

const telegramMaxLen = 4096
const sessionTimeout = 2 * time.Hour

type Bot struct {
	api           *tgbotapi.BotAPI
	db            *DB
	dbPath        string
	helperPath    string
	docsPath      string
	webBaseURL    string
	chatID        int64
	allowedChatID int64

	mu              sync.Mutex
	claudeSessionID string
	lastMessageTime time.Time
}

func NewBot(token string, db *DB, dbPath, helperPath, docsPath, webBaseURL string, allowedChatID int64) (*Bot, error) {
	api, err := tgbotapi.NewBotAPI(token)
	if err != nil {
		return nil, fmt.Errorf("create bot: %w", err)
	}
	log.Printf("authorized on account %s", api.Self.UserName)

	b := &Bot{
		api:           api,
		db:            db,
		dbPath:        dbPath,
		helperPath:    helperPath,
		docsPath:      docsPath,
		webBaseURL:    webBaseURL,
		allowedChatID: allowedChatID,
	}

	// Load persisted chat ID
	if cidStr := db.GetConfig("chat_id"); cidStr != "" {
		fmt.Sscanf(cidStr, "%d", &b.chatID)
	}

	return b, nil
}

func (b *Bot) Start() {
	u := tgbotapi.NewUpdate(0)
	u.Timeout = 60
	updates := b.api.GetUpdatesChan(u)

	log.Println("bot started, listening for messages...")
	for update := range updates {
		if update.Message == nil {
			continue
		}
		// Reject messages from unauthorized chats
		if b.allowedChatID != 0 && update.Message.Chat.ID != b.allowedChatID {
			log.Printf("ignoring message from unauthorized chat %d", update.Message.Chat.ID)
			continue
		}
		// Persist chat ID on first message
		if b.chatID == 0 {
			b.chatID = update.Message.Chat.ID
			b.db.SetConfig("chat_id", fmt.Sprintf("%d", b.chatID))
		}
		go b.handleMessage(update.Message)
	}
}

func (b *Bot) handleMessage(msg *tgbotapi.Message) {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}

	switch {
	case text == "/start" || text == "/help":
		b.sendMessage(msg.Chat.ID, b.helpText())
	case strings.HasPrefix(text, "/learn"):
		b.handleLearn(msg.Chat.ID, text)
	case strings.HasPrefix(text, "/review"):
		b.handleReview(msg.Chat.ID, text)
	case text == "/stop" || text == "/done":
		b.handleStop(msg.Chat.ID)
	case text == "/backup":
		b.handleBackup(msg.Chat.ID)
	case text == "/export" || strings.EqualFold(text, "export"):
		b.handleExport(msg.Chat.ID)
	case text == "/status":
		b.handleStatus(msg.Chat.ID)
	default:
		b.handleConversation(msg.Chat.ID, text)
	}
}

func (b *Bot) helpText() string {
	help := `*DDIA Study Companion*

I help you study Designing Data-Intensive Applications through learning points, conversational reviews, and interactive discussion.

*Commands:*
/learn — Show learning points for a topic (seeds if none exist)
/learn replication — Show learning points for a specific topic
/review — Start a review session (conversational recall against learning points)
/review 5 — Limit to 5 topics
/review ch7 — Focus on Chapter 7
/stop — End current session with summary
/status — See your FSRS study metrics
/export — Export study data as CSV
/backup — Get a database backup file
/help — Show this help message

*During a review session:*
• Describe what you remember in your own words
• I'll guide you through each topic's learning points conversationally
• Say "hint" for progressive hints (caps max rating)
• Say "skip" to move to next topic without recording
• Say "postpone" to reschedule a topic to tomorrow
• Say "undo" to reverse the last review rating
• Say "actually that was easy/hard/good/again" to override
• Say "challenge me" for a speed round
• Say "done" or "stop" to end with a summary

*Just talk to me:*
• Ask about any DDIA topic and I'll explain it using the book
• Discuss trade-offs between approaches
• Ask me to compare concepts across chapters`

	if b.webBaseURL != "" {
		help += fmt.Sprintf("\n\n*Dashboard:* %s", b.webBaseURL)
	}
	return help
}

func (b *Bot) handleLearn(chatID int64, text string) {
	// Parse optional topic argument: /learn [topic_keyword]
	parts := strings.Fields(text)
	topicKeyword := ""
	if len(parts) > 1 {
		topicKeyword = strings.Join(parts[1:], " ")
	}

	var task string
	if topicKeyword != "" {
		task = fmt.Sprintf(`The user wants to see learning points for a topic matching: "%s"

1. Find the best matching topic by querying: sqlite3 %s "SELECT id, name, chapter FROM topics WHERE name LIKE '%%%s%%' OR id LIKE '%%%s%%' LIMIT 5"
2. If found, list its learning points: %s %s list-learning-points <topic_id>
3. If the topic has 0 learning points, seed it: read the relevant chapter from docs, then generate 5-10 foundational points using add-learning-point
4. Display the learning points as a numbered list with source badges
5. Format for Telegram with *bold* topic name header`,
			topicKeyword,
			b.dbPath, topicKeyword, topicKeyword,
			b.helperPath, b.dbPath)
	} else {
		task = fmt.Sprintf(`The user wants to browse learning points. Show a summary:

1. Query: sqlite3 %s "SELECT t.id, t.name, COUNT(lp.id) as point_count FROM topics t LEFT JOIN learning_points lp ON t.id = lp.topic_id JOIN topic_state ts ON t.id = ts.topic_id WHERE ts.times_seen > 0 GROUP BY t.id ORDER BY point_count DESC LIMIT 10"
2. Show the top topics with their learning point counts
3. Suggest the user try /learn <topic_name> for details
4. Format for Telegram`, b.dbPath)
	}

	b.handleConversation(chatID, task)
}

func (b *Bot) handleReview(chatID int64, text string) {
	// Parse optional arguments: /review [N] [chN]
	parts := strings.Fields(text)
	limitStr := ""
	chapterStr := ""
	for _, p := range parts[1:] {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			limitStr = fmt.Sprintf(" Limit to %d topics.", n)
		} else if strings.HasPrefix(strings.ToLower(p), "ch") {
			chNum := strings.TrimPrefix(strings.ToLower(p), "ch")
			if _, err := strconv.Atoi(chNum); err == nil {
				chapterStr = fmt.Sprintf(" Focus only on Chapter %s topics.", chNum)
			}
		}
	}

	// Generate session ID
	sessionID := fmt.Sprintf("rev-%d", time.Now().Unix())

	// Build per-point review instruction
	dueTopics, _ := PickDueTopicsWithPoints(b.db)
	dueTopicCount := len(dueTopics)
	var totalDuePoints, criticalCount int
	for _, t := range dueTopics {
		totalDuePoints += t.DuePointCount
		if t.StrengthLabel == "critical" {
			criticalCount++
		}
	}

	instruction := fmt.Sprintf(`Start a conversational review session. Session ID: %s%s%s

FSRS Context (per-point scheduling):
- %d topics have due points (%d total due points)
- %d topics are Critical (weakest point stability < 3 days)

IMPORTANT: Only review DUE points within each topic. Strong points are skipped.

For each topic:
1. Fetch ONLY due points: list-due-points <topic_id>
2. Present the topic. Only review the due points, not the full set.
3. Open with a broad prompt focused on the due points' concepts.
4. Multi-turn conversation to draw out recall of due points only.
5. Per-point tracking: as each due point is covered, classify recall:
   - unprompted: user recalled it without help
   - nudged: user needed a hint to get there
   - missed: user couldn't recall even with nudges
6. Per-point rating:
   - unprompted with depth → Easy (4)
   - unprompted → Good (3)
   - nudged, got it with light hint → Good (3)
   - nudged, needed significant help → Hard (2)
   - missed entirely → Again (1)
7. Record per-point: for each covered point, run:
   save-point-review-log <point_id> <topic_id> %s <recall_type> <rating> "<feedback>"
   record-point-review <point_id> <rating>
8. Summary shows per-point breakdown, not one overall rating
9. Explain impact per-point: "3 points strengthened, 2 need more work"`, sessionID, limitStr, chapterStr, dueTopicCount, totalDuePoints, criticalCount, sessionID)

	b.handleConversation(chatID, instruction)
}

func (b *Bot) handleStop(chatID int64) {
	b.handleConversation(chatID, `The user wants to end the review session. Generate a session summary including:
- Number of points reviewed across how many topics
- Rating breakdown (how many Again/Hard/Good/Easy per point)
- Recall type breakdown (unprompted/nudged/missed)
- Stability changes for reviewed points
- A brief encouraging note about their progress

After generating the summary, save the session record:
1. Calculate overall_quality: "strong" if >=75% Good/Easy, "weak" if >=50% Again/Hard, "mixed" otherwise
2. Run: save-review-session <session_id> <quality> "<your 2-3 sentence summary>"`)
}

func (b *Bot) handleStatus(chatID int64) {
	mastery := b.db.GetMasteryScore()
	dist := b.db.GetStrengthDistribution()
	retention, reviewCount := b.db.GetRetentionRate()
	dueTopics := b.db.GetDueTopics()
	stats := b.db.GetTotalStats()

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("*DDIA Mastery Score: %.0f/100*\n", mastery.Overall))
	sb.WriteString(fmt.Sprintf("Coverage: %.0f%% | Strength: %.0f%% | Retention: %.0f%% | Recency: %.0f%%\n\n", mastery.Coverage, mastery.Strength, mastery.Retention, mastery.Recency))

	sb.WriteString("*Strength Distribution (points):*\n")
	sb.WriteString(fmt.Sprintf("• Critical: %d | Weak: %d | Moderate: %d | Strong: %d | New: %d\n\n", dist.Critical, dist.Weak, dist.Moderate, dist.Strong, dist.New))

	if reviewCount > 0 {
		sb.WriteString(fmt.Sprintf("*30-Day Retention:* %.0f%% (target: 90%%, %d point reviews)\n\n", retention, reviewCount))
	}

	sb.WriteString(fmt.Sprintf("*Streak:* %d days | *Topics seen:* %d/%d | *Due points:* %d\n\n", stats.Streak, stats.TopicsSeen, stats.TotalTopics, stats.DuePoints))

	if len(dueTopics) > 0 {
		var totalDuePoints int
		for _, t := range dueTopics {
			totalDuePoints += t.DuePointCount
		}
		sb.WriteString(fmt.Sprintf("*Due Now:* %d topics with %d due points\n", len(dueTopics), totalDuePoints))
		for i, t := range dueTopics {
			if i >= 5 {
				sb.WriteString(fmt.Sprintf("  ...and %d more\n", len(dueTopics)-5))
				break
			}
			sb.WriteString(fmt.Sprintf("  • %s (Ch%d, %s, %.0fd stability, %d pts due)\n", t.TopicName, t.Chapter, t.StrengthLabel, t.Stability, t.DuePointCount))
		}
	} else {
		sb.WriteString("*No topics due right now.* Great job staying on top of reviews!")
	}

	b.sendMessage(chatID, sb.String())
}

func (b *Bot) handleBackup(chatID int64) {
	doc := tgbotapi.NewDocument(chatID, tgbotapi.FilePath(b.dbPath))
	doc.Caption = fmt.Sprintf("DDIA Bot database backup — %s", time.Now().Format("2006-01-02"))
	if _, err := b.api.Send(doc); err != nil {
		log.Printf("backup send failed: %v", err)
		b.sendMessage(chatID, "Failed to send backup file.")
	}
}

func (b *Bot) handleExport(chatID int64) {
	topics, err := b.db.GetAllTopicsWithState()
	if err != nil {
		b.sendMessage(chatID, "Failed to export data.")
		return
	}

	// Write CSV to temp file
	tmpFile, err := os.CreateTemp("", "ddia-export-*.csv")
	if err != nil {
		b.sendMessage(chatID, "Failed to create export file.")
		return
	}
	defer os.Remove(tmpFile.Name())

	w := csv.NewWriter(tmpFile)
	w.Write([]string{"Topic ID", "Name", "Chapter", "Times Seen", "Review Correct", "Review Total", "Accuracy", "Stability", "Difficulty", "Strength", "Card State", "Due", "Status", "Last Seen", "Total Points", "Due Points"})
	for _, t := range topics {
		accuracy := ""
		if t.ReviewTotal > 0 {
			accuracy = fmt.Sprintf("%.0f%%", float64(t.ReviewCorrect)/float64(t.ReviewTotal)*100)
		}
		lastSeen := ""
		if t.LastSeen != nil {
			lastSeen = *t.LastSeen
		}
		dueStr := ""
		if t.Due != nil {
			dueStr = *t.Due
		}
		stateLabels := []string{"New", "Learning", "Review", "Relearning"}
		stateLabel := "New"
		if t.CardState >= 0 && t.CardState < len(stateLabels) {
			stateLabel = stateLabels[t.CardState]
		}
		w.Write([]string{
			t.ID, t.Name, fmt.Sprintf("%d", t.Chapter),
			fmt.Sprintf("%d", t.TimesSeen),
			fmt.Sprintf("%d", t.ReviewCorrect), fmt.Sprintf("%d", t.ReviewTotal),
			accuracy, fmt.Sprintf("%.1f", t.Stability),
			fmt.Sprintf("%.2f", t.Difficulty),
			t.StrengthLabel, stateLabel, dueStr,
			t.StatusLabel, lastSeen,
			fmt.Sprintf("%d", t.TotalPoints), fmt.Sprintf("%d", t.DuePointCount),
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		b.sendMessage(chatID, "Failed to write export data.")
		return
	}
	tmpFile.Close()

	doc := tgbotapi.NewDocument(chatID, tgbotapi.FilePath(tmpFile.Name()))
	doc.Caption = fmt.Sprintf("DDIA Study Data Export — %s", time.Now().Format("2006-01-02"))
	if _, err := b.api.Send(doc); err != nil {
		log.Printf("export send failed: %v", err)
		b.sendMessage(chatID, "Failed to send export file.")
	}
}

// getOrResetSession returns the current Claude CLI session ID or generates a new one.
// Must be called with b.mu held.
func (b *Bot) getOrResetSession() (sessionID string, isNew bool) {
	if b.claudeSessionID == "" || time.Since(b.lastMessageTime) > sessionTimeout {
		b.claudeSessionID = uuid.New().String()
		return b.claudeSessionID, true
	}
	return b.claudeSessionID, false
}

// resetClaudeSession clears the session so the next message starts fresh.
// Must be called with b.mu held.
func (b *Bot) resetClaudeSession() {
	b.claudeSessionID = ""
}

func (b *Bot) handleConversation(chatID int64, text string) {
	thinkingID := b.sendMessageReturningID(chatID, "🤔")

	b.mu.Lock()
	sessionID, isNew := b.getOrResetSession()
	b.lastMessageTime = time.Now()
	b.mu.Unlock()

	var response string
	var err error

	if isNew {
		log.Printf("claude session: new %s", sessionID)
		response, err = b.invokeNewSession(text, sessionID)
	} else {
		log.Printf("claude session: resume %s", sessionID)
		response, err = InvokeClaudeResume(text, sessionID)
		if err != nil {
			// Fallback: reset and retry with full context
			log.Printf("claude resume failed, retrying as new session: %v", err)
			b.mu.Lock()
			b.resetClaudeSession()
			sessionID, _ = b.getOrResetSession()
			b.lastMessageTime = time.Now()
			b.mu.Unlock()
			log.Printf("claude session: fallback new %s", sessionID)
			response, err = b.invokeNewSession(text, sessionID)
		}
	}

	if err != nil {
		log.Printf("claude error: %v", err)
		b.mu.Lock()
		b.resetClaudeSession()
		b.mu.Unlock()
		if strings.Contains(err.Error(), "auth failed") {
			response = "Claude authentication failed. Please check your API key or run `claude login` on the server."
		} else {
			response = "Sorry, I encountered an error. Please try again."
		}
	}

	if err := b.db.SaveChatMessage("user", text); err != nil {
		log.Printf("save user message: %v", err)
	}
	if err := b.db.SaveChatMessage("assistant", response); err != nil {
		log.Printf("save assistant message: %v", err)
	}
	b.deleteMessage(chatID, thinkingID)
	b.sendMessage(chatID, response)
}

func (b *Bot) invokeNewSession(text string, sessionID string) (string, error) {
	currentSession, prevSummary, err := b.db.GetSessionChat(100)
	if err != nil {
		log.Printf("get session chat: %v", err)
	}
	contextSummary, err := b.db.GetContextSummary()
	if err != nil {
		log.Printf("get context summary: %v", err)
	}
	notesContent := b.formatNotes()

	return InvokeClaudeWithDB(PromptContext{
		DBPath:             b.dbPath,
		HelperPath:         b.helperPath,
		DocsPath:           b.docsPath,
		WebBaseURL:         b.webBaseURL,
		CurrentSession:     currentSession,
		PrevSessionSummary: prevSummary,
		ContextSummary:     contextSummary,
		NotesContent:       notesContent,
		UserMessage:        text,
	}, sessionID)
}

func (b *Bot) formatNotes() string {
	notes, err := b.db.GetNotes()
	if err != nil || len(notes) == 0 {
		return "No user notes yet."
	}
	var sb strings.Builder
	for _, n := range notes {
		sb.WriteString(fmt.Sprintf("- %s: %s\n", n.Key, n.Value))
	}
	return sb.String()
}

// sendMessage sends a message, splitting if it exceeds Telegram's limit.
// Tries Markdown first, falls back to plain text on parse errors.
func (b *Bot) sendMessage(chatID int64, text string) {
	chunks := splitMessage(text, telegramMaxLen)
	for _, chunk := range chunks {
		msg := tgbotapi.NewMessage(chatID, chunk)
		msg.ParseMode = tgbotapi.ModeMarkdown
		if _, err := b.api.Send(msg); err != nil {
			// Retry without markdown on parse failure
			msg.ParseMode = ""
			if _, err2 := b.api.Send(msg); err2 != nil {
				log.Printf("send message failed: %v (markdown err: %v)", err2, err)
			}
		}
	}
}

func (b *Bot) sendMessageReturningID(chatID int64, text string) int {
	msg := tgbotapi.NewMessage(chatID, text)
	sent, err := b.api.Send(msg)
	if err != nil {
		log.Printf("send message failed: %v", err)
		return 0
	}
	return sent.MessageID
}

func (b *Bot) deleteMessage(chatID int64, messageID int) {
	if messageID == 0 {
		return
	}
	del := tgbotapi.NewDeleteMessage(chatID, messageID)
	b.api.Request(del)
}

func (b *Bot) sendCronMessage(text string) {
	if b.chatID == 0 {
		cidStr := b.db.GetConfig("chat_id")
		if cidStr != "" {
			fmt.Sscanf(cidStr, "%d", &b.chatID)
		}
	}
	if b.chatID == 0 {
		log.Println("no chat ID configured, skipping cron message")
		return
	}
	b.sendMessage(b.chatID, text)

	// Save cron messages to chat history so Claude has context when user replies
	if err := b.db.SaveChatMessage("assistant", text); err != nil {
		log.Printf("save cron message: %v", err)
	}
}

// splitMessage breaks text into chunks that fit Telegram's message limit.
// Splits on newline boundaries when possible.
func splitMessage(text string, maxLen int) []string {
	if len(text) <= maxLen {
		return []string{text}
	}

	var chunks []string
	for len(text) > 0 {
		if len(text) <= maxLen {
			chunks = append(chunks, text)
			break
		}

		// Find last newline before maxLen
		cutAt := maxLen
		if idx := strings.LastIndex(text[:maxLen], "\n"); idx > 0 {
			cutAt = idx + 1
		}

		chunks = append(chunks, text[:cutAt])
		text = text[cutAt:]
	}
	return chunks
}
