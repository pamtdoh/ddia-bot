#!/usr/bin/env bash
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
    echo "Error: this script must be run as root" >&2
    exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
INSTALL_DIR="/etc/ddia-bot"
SERVICE_NAME="ddia-bot"

echo "==> Building binaries..."
cd "$PROJECT_DIR"
# templ generate
go build -o "$SERVICE_NAME" .
go build -o dbhelper ./cmd/dbhelper

echo "==> Creating install directory..."
mkdir -p "$INSTALL_DIR"

# Stop the service if it's already running
if systemctl is-active --quiet "$SERVICE_NAME" 2>/dev/null; then
    echo "==> Stopping existing service for update..."
    systemctl stop "$SERVICE_NAME"
fi

echo "==> Installing binaries..."
cp "$PROJECT_DIR/$SERVICE_NAME" "$INSTALL_DIR/$SERVICE_NAME"
cp "$PROJECT_DIR/dbhelper" "$INSTALL_DIR/dbhelper"

# Copy topics and docs
cp "$PROJECT_DIR/topics.yaml" "$INSTALL_DIR/topics.yaml"
if [ -d "$PROJECT_DIR/docs" ]; then
    rm -rf "$INSTALL_DIR/docs"
    cp -r "$PROJECT_DIR/docs" "$INSTALL_DIR/docs"
fi

# Only copy .env and db if they don't already exist (preserve config/data on updates)
if [ ! -f "$INSTALL_DIR/.env" ]; then
    if [ -f "$PROJECT_DIR/.env" ]; then
        echo "==> Copying .env (first install)..."
        cp "$PROJECT_DIR/.env" "$INSTALL_DIR/.env"
    else
        echo "==> No .env found — copy .env.example to $INSTALL_DIR/.env and configure it"
    fi
else
    echo "==> .env already exists, skipping (edit $INSTALL_DIR/.env to update config)"
fi

if [ ! -f "$INSTALL_DIR/ddia.db" ]; then
    if [ -f "$PROJECT_DIR/ddia.db" ]; then
        echo "==> Copying database (first install)..."
        cp "$PROJECT_DIR/ddia.db" "$INSTALL_DIR/ddia.db"
    fi
else
    echo "==> Database already exists, skipping"
fi

echo "==> Setting ownership..."
chown -R boop:boop "$INSTALL_DIR"

echo "==> Installing systemd service..."
cp "$SCRIPT_DIR/ddia-bot.service" /etc/systemd/system/$SERVICE_NAME.service
systemctl daemon-reload
systemctl enable "$SERVICE_NAME"
systemctl start "$SERVICE_NAME"

echo "==> Done! Checking status..."
systemctl status "$SERVICE_NAME" --no-pager
