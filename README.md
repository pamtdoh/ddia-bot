# DDIA Study Bot

An AI-powered spaced repetition study companion for [Designing Data-Intensive Applications](https://dataintensive.net/) by Martin Kleppmann. Combines a Telegram bot for interactive conversational reviews with a web dashboard for tracking progress.

## How it works

The bot uses [FSRS](https://github.com/open-spaced-repetition/go-fsrs) (Free Spaced Repetition Scheduler) to optimally schedule reviews across 42 topics spanning all 12 chapters of DDIA. Instead of rigid flashcard Q&A, Claude conducts multi-turn conversations — asking what you recall, nudging you toward gaps, then rating your recall and scheduling the next review.

**Learning points** are atomic knowledge units (1-2 sentences each) extracted from the book, your conversations, and real-world context. Claude uses these to evaluate your recall and identify what you missed. A daily cron job refines them based on your recent performance.

## Features

- **Conversational reviews** — Claude guides you through free-recall sessions, not multiple choice
- **FSRS scheduling** — Topics are scheduled based on stability, difficulty, and a 90% retention target
- **Learning points** — Atomic facts seeded from book chapters and refined over time
- **Daily refinement** — Cron job seeds new topics and updates existing learning points
- **Weekly quiz** — Automated weekly review of your weakest topics
- **Web dashboard** — Progress stats, heatmaps, chapter breakdowns, topic details
- **Data export** — CSV export and database backup via Telegram commands

## Telegram commands

| Command | Description |
|---------|-------------|
| `/learn [topic]` | Show learning points for a topic |
| `/review [N] [chN]` | Start a review session (optionally limit count or chapter) |
| `/status` | Show mastery score and strength distribution |
| `/export` | Export study data as CSV |
| `/backup` | Download database backup |

During a review session: `hint`, `skip`, `postpone`, `undo`, `/stop`

## Web dashboard

The dashboard provides a read-only view of your study progress:

- Mastery score breakdown (coverage, strength, retention, recency)
- Topic strength distribution (new/critical/weak/moderate/strong)
- Review activity heatmap
- Per-chapter progress
- Topic detail pages with FSRS state, learning points, and review history
- Light/dark mode with OS preference detection

## Tech stack

- **Go** with [templ](https://templ.guide/) for type-safe HTML templates
- **SQLite** (via [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite)) for all persistent state
- **FSRS** for spaced repetition scheduling
- **Claude CLI** (`claude`) for LLM-powered conversations and learning point management
- **HTMX** + **Chart.js** for the web dashboard
- **Telegram Bot API** for the chat interface

## Setup

### Prerequisites

- Go 1.24+
- [templ](https://templ.guide/) CLI (`go install github.com/a-h/templ/cmd/templ@latest`)
- [Claude CLI](https://docs.anthropic.com/en/docs/claude-code) installed and authenticated (`claude login`)
- A Telegram bot token from [@BotFather](https://t.me/BotFather)

### Build

```bash
templ generate
go build ./...
```

### Configure

```bash
cp .env.example .env
```

Edit `.env` with your values:

```env
TELEGRAM_BOT_TOKEN=your_bot_token_here
TIMEZONE=Asia/Singapore
CARD_HOUR=9
WEB_BASE_URL=https://ddia.example.com
WEB_PORT=8081
DB_PATH=ddia.db
TOPICS_PATH=topics.yaml
DOCS_PATH=docs/ddia
CLAUDE_MODEL=sonnet
```

### Run

```bash
./ddia-bot
```

### Run as a systemd service

```bash
sudo bash scripts/install-service.sh
systemctl start ddia-bot
```

## Project structure

```
├── main.go              # Entry point
├── handlers.go          # Telegram command handlers
├── llm.go               # Claude AI integration
├── database.go          # SQLite schema, queries, FSRS state
├── web.go               # Web dashboard HTTP handlers
├── cron.go              # Daily refinement & weekly quiz
├── topics.go            # Topic selection algorithms
├── models.go            # Data structures
├── topics.yaml          # 42 topics across 12 chapters
├── cmd/dbhelper/        # CLI tool for Claude to write to the database
├── templates/           # Templ templates for the web dashboard
├── docs/ddia/           # DDIA book chapters in Markdown
└── scripts/             # Systemd service & utilities
```
