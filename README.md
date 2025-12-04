# Minecraft Server Monitor

A terminal-based monitoring application for Minecraft servers. Track player activity, chat messages, server events, and send commands—all from a beautiful TUI.

## Features

- **Real-time Log Monitoring** - Watch server events as they happen
- **Player Tracking** - See online/offline status, playtime (from Minecraft stats), join counts, and activity
- **Chat View** - Mirror in-game chat with player messages, joins, leaves, and deaths
- **Alerts Tab** - Filter to only warnings and errors for quick troubleshooting
- **Command Execution** - Send server commands via Docker's rcon-cli
- **Auto-scroll** - Automatically follow new events, or pause to review history

## Installation

### Build from source

```bash
go build -o minecraftsiem
```

### Install system-wide (optional)

```bash
sudo cp minecraftsiem /usr/local/bin/
```

## Configuration

Create a config file at `~/.config/minecraftsiem/config`:

```bash
mkdir -p ~/.config/minecraftsiem
cp config.example ~/.config/minecraftsiem/config
```

Edit the config file with your settings:

```
# Path to the Minecraft server's latest.log file
log_path=/path/to/minecraft/server/logs/latest.log

# Docker container name for sending commands via rcon-cli
container_name=minecraft-server
```

### Configuration Priority

Settings are loaded in this order (later sources override earlier ones):

1. Config file (`~/.config/minecraftsiem/config`)
2. Environment variables (`MINECRAFT_LOG_PATH`, `MINECRAFT_CONTAINER`)
3. Command-line argument (log path only)

## Usage

```bash
# Using config file
minecraftsiem

# Or specify log path directly
minecraftsiem /path/to/minecraft/server/logs/latest.log
```

## Keyboard Shortcuts

| Key | Action |
|-----|--------|
| `Tab` | Switch between tabs |
| `←` `→` or `h` `l` | Navigate tabs |
| `↑` `↓` or `j` `k` | Scroll through events |
| `Space` or `p` | Toggle auto-scroll |
| `/` | Enter command mode (All Events) or chat mode (Chat tab) |
| `Enter` | Send command/message |
| `Esc` | Exit command mode |
| `q` | Quit |

## Tabs

- **All Events** - Complete server activity log with color-coded event tags
- **Alerts** - Warnings and errors only
- **Players** - Player statistics table with status, playtime, and activity counts
- **Chat** - In-game chat mirror with joins, leaves, and death messages

## Requirements

- Go 1.21+
- Docker (for command execution via rcon-cli)
- A Minecraft server with accessible log files

## Dependencies

- [Bubble Tea](https://github.com/charmbracelet/bubbletea) - TUI framework
- [Lip Gloss](https://github.com/charmbracelet/lipgloss) - Styling
- [Bubbles](https://github.com/charmbracelet/bubbles) - TUI components
- [fsnotify](https://github.com/fsnotify/fsnotify) - File watching
