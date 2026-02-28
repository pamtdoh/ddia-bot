package main

import (
	"encoding/csv"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

const telegramMaxLen = 4096

type Bot struct {
	api        *tgbotapi.BotAPI
	db         *DB
	dbPath     string
	helperPath string
	docsPath   string
	webBaseURL string
	chatID     int64
}

func NewBot(token string, db *DB, dbPath, helperPath, docsPath, webBaseURL string) (*Bot, error) {
	api, err := tgbotapi.NewBotAPI(token)
	if err != nil {
		return nil, fmt.Errorf("create bot: %w", err)
	}
	log.Printf("authorized on account %s", api.Self.UserName)

	b := &Bot{
		api:        api,
		db:         db,
		dbPath:     dbPath,
		helperPath: helperPath,
		docsPath:   docsPath,
		webBaseURL: webBaseURL,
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
	case text == "/card":
		b.handleCard(msg.Chat.ID)
	case strings.HasPrefix(text, "/review"):
		b.handleReview(msg.Chat.ID, text)
	case text == "/stop":
		b.handleStop(msg.Chat.ID)
	case text == "/backup":
		b.handleBackup(msg.Chat.ID)
	case text == "/export" || strings.EqualFold(text, "export"):
		b.handleExport(msg.Chat.ID)
	default:
		b.handleConversation(msg.Chat.ID, text)
	}
}

func (b *Bot) helpText() string {
	help := `*DDIA Study Companion*

I help you study Designing Data-Intensive Applications through concept cards, quizzes, and interactive discussion.

*Commands:*
/card — Get a concept card on a topic now
/review — Start an interactive quiz session
/stop — End current quiz session
/export — Export study data as CSV
/backup — Get a database backup file
/help — Show this help message

*Just talk to me:*
• Ask about any DDIA topic and I'll explain it using the book
• Say "quiz me on replication" to start a targeted quiz
• Discuss trade-offs between approaches
• Ask me to compare concepts across chapters

*Automated:*
• Daily concept card at your configured hour
• Weekly quiz every Sunday`

	if b.webBaseURL != "" {
		help += fmt.Sprintf("\n\n*Dashboard:* %s", b.webBaseURL)
	}
	return help
}

func (b *Bot) handleCard(chatID int64) {
	thinkingID := b.sendMessageReturningID(chatID, "Picking a topic and generating a concept card...")

	topic, err := PickTopicForCard(b.db)
	if err != nil || topic == nil {
		b.deleteMessage(chatID, thinkingID)
		b.sendMessage(chatID, "No topics available. Check topics.yaml.")
		return
	}

	task := fmt.Sprintf(`Generate a concept card for the DDIA topic: "%s" (id: %s, Chapter %d).
Read the chapter %d content first, then write a 3-5 paragraph concept card.
After generating, save it with: %s %s save-card %s "<card_content>"
Also mark the topic as seen: %s %s mark-seen %s`,
		topic.Name, topic.ID, topic.Chapter,
		topic.Chapter,
		b.helperPath, b.dbPath, topic.ID,
		b.helperPath, b.dbPath, topic.ID)

	response, err := InvokeClaudeCron(b.dbPath, b.helperPath, b.docsPath, b.webBaseURL, b.formatNotes(), task)
	if err != nil {
		log.Printf("card generation failed: %v", err)
		response = fmt.Sprintf("Here's today's topic: *%s* (Chapter %d)\n\nI wasn't able to generate the full card right now, but try asking me about this topic!", topic.Name, topic.Chapter)
	}

	b.deleteMessage(chatID, thinkingID)
	b.sendMessage(chatID, response)
}

func (b *Bot) handleReview(chatID int64, text string) {
	b.handleConversation(chatID, "Start a quiz session. Pick topics that need the most review based on SR weights. Ask me one question at a time and wait for my answer before proceeding.")
}

func (b *Bot) handleStop(chatID int64) {
	b.sendMessage(chatID, "Quiz session ended. Great study session!")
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
	w.Write([]string{"Topic ID", "Name", "Chapter", "Times Seen", "Quiz Correct", "Quiz Total", "Accuracy", "SR Weight", "Status", "Last Seen"})
	for _, t := range topics {
		accuracy := ""
		if t.QuizTotal > 0 {
			accuracy = fmt.Sprintf("%.0f%%", float64(t.QuizCorrect)/float64(t.QuizTotal)*100)
		}
		lastSeen := ""
		if t.LastSeen != nil {
			lastSeen = *t.LastSeen
		}
		w.Write([]string{
			t.ID, t.Name, fmt.Sprintf("%d", t.Chapter),
			fmt.Sprintf("%d", t.TimesSeen),
			fmt.Sprintf("%d", t.QuizCorrect), fmt.Sprintf("%d", t.QuizTotal),
			accuracy, fmt.Sprintf("%.2f", t.SRWeight),
			t.StatusLabel, lastSeen,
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

func (b *Bot) handleConversation(chatID int64, text string) {
	thinkingID := b.sendMessageReturningID(chatID, "Thinking...")

	if err := b.db.SaveChatMessage("user", text); err != nil {
		log.Printf("save user message: %v", err)
	}

	currentSession, prevSummary, err := b.db.GetSessionChat(100)
	if err != nil {
		log.Printf("get session chat: %v", err)
	}
	contextSummary, err := b.db.GetContextSummary()
	if err != nil {
		log.Printf("get context summary: %v", err)
	}
	notesContent := b.formatNotes()

	response, err := InvokeClaudeWithDB(PromptContext{
		DBPath:             b.dbPath,
		HelperPath:         b.helperPath,
		DocsPath:           b.docsPath,
		WebBaseURL:         b.webBaseURL,
		CurrentSession:     currentSession,
		PrevSessionSummary: prevSummary,
		ContextSummary:     contextSummary,
		NotesContent:       notesContent,
		UserMessage:        text,
	})
	if err != nil {
		log.Printf("claude error: %v", err)
		if strings.Contains(err.Error(), "auth failed") {
			response = "Claude authentication failed. Please check your API key or run `claude login` on the server."
		} else {
			response = "Sorry, I encountered an error. Please try again."
		}
	}

	if err := b.db.SaveChatMessage("assistant", response); err != nil {
		log.Printf("save assistant message: %v", err)
	}
	b.deleteMessage(chatID, thinkingID)
	b.sendMessage(chatID, response)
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
