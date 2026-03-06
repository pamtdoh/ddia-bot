package main

import (
	"bufio"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	loadEnv(".env")

	token := os.Getenv("TELEGRAM_BOT_TOKEN")
	if token == "" {
		log.Fatal("TELEGRAM_BOT_TOKEN is required")
	}

	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = "ddia.db"
	}
	dbPath, _ = filepath.Abs(dbPath)

	topicsPath := os.Getenv("TOPICS_PATH")
	if topicsPath == "" {
		topicsPath = "topics.yaml"
	}

	docsPath := os.Getenv("DOCS_PATH")
	if docsPath == "" {
		docsPath = "docs/ddia"
	}

	cardHour := 9
	if h := os.Getenv("CARD_HOUR"); h != "" {
		if parsed, err := strconv.Atoi(h); err == nil && parsed >= 0 && parsed <= 23 {
			cardHour = parsed
		}
	}

	tzName := os.Getenv("TIMEZONE")
	if tzName == "" {
		tzName = "UTC"
	}
	tz, err := time.LoadLocation(tzName)
	if err != nil {
		log.Fatalf("invalid timezone %s: %v", tzName, err)
	}

	webBaseURL := os.Getenv("WEB_BASE_URL")
	if webBaseURL != "" && !strings.HasSuffix(webBaseURL, "/") {
		webBaseURL += "/"
	}
	webPort := os.Getenv("WEB_PORT")
	if webPort == "" {
		webPort = "8081"
	}

	// Build dbhelper if needed
	helperPath := filepath.Join(filepath.Dir(dbPath), "dbhelper")
	helperPath, _ = filepath.Abs(helperPath)
	if _, err := os.Stat(helperPath); os.IsNotExist(err) {
		log.Println("building dbhelper binary...")
		cmd := exec.Command("go", "build", "-o", helperPath, "./cmd/dbhelper")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			log.Fatalf("failed to build dbhelper: %v", err)
		}
		log.Println("dbhelper built successfully")
	}

	// Initialize database
	db, err := NewDB(dbPath)
	if err != nil {
		log.Fatalf("failed to initialize database: %v", err)
	}
	defer db.Close()
	log.Printf("database initialized at %s", dbPath)

	// Load and sync topics
	topics := LoadTopics(topicsPath)
	SyncTopics(db, topics)

	// Parse allowed chat ID for authorization
	var allowedChatID int64
	if acid := os.Getenv("ALLOWED_CHAT_ID"); acid != "" {
		if parsed, err := strconv.ParseInt(acid, 10, 64); err == nil {
			allowedChatID = parsed
			log.Printf("chat authorization enabled for chat ID %d", allowedChatID)
		} else {
			log.Fatalf("invalid ALLOWED_CHAT_ID: %s", acid)
		}
	}

	// Create bot
	bot, err := NewBot(token, db, dbPath, helperPath, docsPath, webBaseURL, allowedChatID)
	if err != nil {
		log.Fatalf("failed to create bot: %v", err)
	}

	// Start web dashboard
	StartWeb(db, webPort)

	// Start cron scheduler
	cronScheduler := StartCron(bot, cardHour, tz)
	defer cronScheduler.Stop()

	// Start bot (blocking)
	log.Println("starting telegram bot...")
	bot.Start()
}

func loadEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return // .env is optional
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		// Remove surrounding quotes
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') ||
			(value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		if os.Getenv(key) == "" {
			os.Setenv(key, value)
		}
	}
}

