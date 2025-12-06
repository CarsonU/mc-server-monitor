package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/fsnotify/fsnotify"
)

// Session represents a player's play session with start and end times
type Session struct {
	Start time.Time
	End   time.Time // Zero if session is still active
}

// Player represents a Minecraft player
type Player struct {
	Name             string
	UUID             string // Player UUID for stats file lookup
	IsOnline         bool
	LastSeen         time.Time
	JoinedAt         time.Time
	TotalJoins       int
	TotalPlaytime    time.Duration // Accumulated playtime across all sessions (fallback if no stats file)
	ChatMessageCount int           // Total chat messages sent
	CommandCount     int           // Total commands executed
	Sessions         []Session     // Recent sessions for calculating daily playtime
}

// LogEntry represents any server event
type LogEntry struct {
	Timestamp time.Time
	EventType string // "join", "leave", "death", "chat", "command", "server", "warning", "error"
	Player    string // Player name (if applicable)
	Message   string // Full event message/details
	Severity  string // "info", "warning", "error" for filtering
}

// Tab represents a navigation tab
type Tab int

const (
	TabAllEvents Tab = iota
	TabAlerts
	TabPlayers
	TabChat
)

var tabNames = []string{"All Events", "Alerts", "Players", "Chat"}

// Model is the main application state
type model struct {
	players    map[string]*Player
	logEntries []LogEntry
	viewport   viewport.Model
	logPath    string
	statsPath  string // Path to world/stats directory for reading Minecraft statistics
	ready      bool
	statusMsg    string
	width        int
	height       int
	logChan      chan string
	activeTab    Tab
	autoScroll   bool // Auto-scroll to bottom when new events arrive

	// Command input (via docker exec)
	cmdInput      textinput.Model
	containerName string // Docker container name for minecraft server
	inputActive   bool   // Whether the command input is focused
}

// Messages for the Bubble Tea update loop
type logLineMsg struct {
	line string
}

type errMsg struct {
	err error
}

type tickMsg time.Time

type cmdResponseMsg struct {
	response string
	err      error
}

var (
	// Regex patterns for Minecraft log parsing
	// Timestamp pattern - extracts full timestamp from log lines (e.g., [04Dec2025 19:21:26.945])
	timestampPattern = regexp.MustCompile(`^\[(\d{2}\w{3}\d{4} \d{2}:\d{2}:\d{2})\.\d+\]`)

	// UUID pattern - captures player UUID from login authentication
	uuidPattern = regexp.MustCompile(`\[.*?\] \[.*?/INFO\] \[.*?\]: UUID of player (.+?) is ([0-9a-f-]+)`)

	// Player events
	joinPattern       = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: (.+?) joined the game`)
	leavePattern      = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: (.+?) left the game`)
	loginPattern      = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: (.+?)\[/([^\]]+)\] logged in with entity id (\d+) at \(([^)]+)\)`)
	disconnectPattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: (.+?) lost connection: (.+)`)

	// Death events - match various death messages
	deathPattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: (.+?) (was .+|died|drowned|suffocated|blew up|fell|burned|hit the ground too hard|went .+|walked .+|tried .+|discovered .+|froze .+|starved|withered away|experienced .+)`)

	// Advancements
	advancementPattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: (.+?) has (made the advancement|completed the challenge|reached the goal) \[(.+?)\]`)

	// Chat messages
	chatPattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: <(.+?)> (.+)`)

	// Commands
	commandPattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: \[(.+?): (.+?)\]`)

	// Teleportation
	teleportPattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: Teleported (.+?) to (.+)`)

	// Gamemode changes
	gamemodePattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: Set (.+?)'s game mode to (.+)`)

	// Admin actions (op, deop, ban, whitelist, kick)
	adminPattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: (Made .+? a server operator|Made .+? no longer a server operator|Banned .+|Unbanned .+|Added .+? to the whitelist|Removed .+? from the whitelist|Kicked .+)`)

	// Server lifecycle
	serverPattern = regexp.MustCompile(`\[.*?\] \[Server thread/INFO\] \[.*?\]: (Done|Starting|Stopping|Saving|Saved the (?:game|world)).*`)

	// Warnings and Errors (PRIORITY)
	warningPattern = regexp.MustCompile(`\[.*?\] \[.*?/WARN\] \[.*?\]: (.+)`)
	errorPattern   = regexp.MustCompile(`\[.*?\] \[.*?/ERROR\] \[.*?\]: (.+)`)

	// Catch-all for other INFO messages
	infoPattern = regexp.MustCompile(`\[.*?\] \[.*?/INFO\] \[.*?\]: (.+)`)

	// Catppuccin Mocha color palette
	colorBase     = lipgloss.Color("#1e1e2e") // Main background
	colorMantle   = lipgloss.Color("#181825") // Darker background
	colorSurface0 = lipgloss.Color("#313244") // Surface
	colorSurface1 = lipgloss.Color("#45475a") // Lighter surface
	colorSurface2 = lipgloss.Color("#585b70") // Even lighter
	colorText     = lipgloss.Color("#cdd6f4") // Main text
	colorSubtext0 = lipgloss.Color("#a6adc8") // Muted text
	colorSubtext1 = lipgloss.Color("#bac2de") // Slightly muted
	colorRed      = lipgloss.Color("#f38ba8")
	colorGreen    = lipgloss.Color("#a6e3a1")
	colorYellow   = lipgloss.Color("#f9e2af")
	colorBlue     = lipgloss.Color("#89b4fa")
	colorMauve    = lipgloss.Color("#cba6f7") // Purple
	colorPeach    = lipgloss.Color("#fab387") // Orange
	colorTeal     = lipgloss.Color("#94e2d5")
	colorSky      = lipgloss.Color("#89dceb")
	colorLavender = lipgloss.Color("#b4befe")

	// Styles
	headerStyle = lipgloss.NewStyle().
			Background(colorMantle).
			Foreground(colorText).
			Bold(true).
			Padding(1, 2).
			Border(lipgloss.RoundedBorder(), false, false, true, false).
			BorderForeground(colorSurface2)

	tabStyle = lipgloss.NewStyle().
			Foreground(colorSubtext0).
			Background(colorSurface0).
			Padding(0, 3)

	activeTabStyle = lipgloss.NewStyle().
			Foreground(colorBase).
			Background(colorLavender).
			Bold(true).
			Padding(0, 3)

	tabBarStyle = lipgloss.NewStyle().
			Background(colorSurface0).
			Padding(0, 1)

	contentStyle = lipgloss.NewStyle().
			Background(colorBase).
			Foreground(colorText).
			Padding(1, 2)

	footerStyle = lipgloss.NewStyle().
			Background(colorMantle).
			Foreground(colorSubtext0).
			Padding(0, 2).
			Border(lipgloss.RoundedBorder(), true, false, false, false).
			BorderForeground(colorSurface2)

	onlineStyle = lipgloss.NewStyle().
			Foreground(colorGreen).
			Bold(true)

	offlineStyle = lipgloss.NewStyle().
			Foreground(colorRed)

	// Event-specific styles
	logJoinStyle = lipgloss.NewStyle().
			Foreground(colorGreen)

	logLeaveStyle = lipgloss.NewStyle().
			Foreground(colorRed)

	logDeathStyle = lipgloss.NewStyle().
			Foreground(colorPeach)

	logChatStyle = lipgloss.NewStyle().
			Foreground(colorSky)

	logCommandStyle = lipgloss.NewStyle().
			Foreground(colorMauve)

	logServerStyle = lipgloss.NewStyle().
			Foreground(colorYellow)

	logWarningStyle = lipgloss.NewStyle().
			Foreground(colorYellow).
			Bold(true)

	logErrorStyle = lipgloss.NewStyle().
			Foreground(colorRed).
			Bold(true)

	timestampStyle = lipgloss.NewStyle().
			Foreground(colorSubtext0)

	playerNameStyle = lipgloss.NewStyle().
			Foreground(colorLavender).
			Bold(true)

	// Table styles
	tableHeaderStyle = lipgloss.NewStyle().
				Foreground(colorLavender).
				Bold(true)

	tableBorderStyle = lipgloss.NewStyle().
				Foreground(colorSurface2)
)

func initialModel(config Config) model {
	// Derive stats path from log path
	// Log path: /path/to/server/logs/latest.log
	// Stats path: /path/to/server/world/stats/
	serverRoot := filepath.Dir(filepath.Dir(config.LogPath)) // Go up from logs/latest.log to server root
	statsPath := filepath.Join(serverRoot, "world", "stats")

	// Load historical players from stats directory
	players := loadHistoricalPlayers(statsPath, serverRoot)

	// Note: Sessions are populated when watchLogFile reads the existing log
	// and sends lines through processLogLine, which tracks join/leave events

	// Initialize command input
	ti := textinput.New()
	ti.Placeholder = "Enter command (e.g., list, say hello, give Player diamond 64)"
	ti.CharLimit = 256
	ti.Width = 80

	return model{
		players:    players,
		logEntries: []LogEntry{},
		logPath:    config.LogPath,
		statsPath:  statsPath,
		statusMsg:  fmt.Sprintf("Loaded %d players, monitoring %s", len(players), config.LogPath),
		logChan:       make(chan string, 100),
		activeTab:     TabAllEvents,
		autoScroll:    true, // Start with auto-scroll enabled
		cmdInput:      ti,
		containerName: config.ContainerName,
		inputActive:   false,
	}
}

func (m model) Init() tea.Cmd {
	go watchLogFile(m.logPath, m.logChan)
	return tea.Batch(
		waitForLogLine(m.logChan),
		tickCmd(),
	)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Handle input mode
		if m.inputActive {
			switch msg.String() {
			case "ctrl+c":
				return m, tea.Quit
			case "esc":
				// Exit input mode
				m.inputActive = false
				m.cmdInput.Blur()
				return m, nil
			case "enter":
				// Send command via docker exec
				command := m.cmdInput.Value()
				if command != "" {
					m.cmdInput.SetValue("")
					// On Chat tab, automatically prepend "say " to send as chat
					if m.activeTab == TabChat {
						// Add to local chat log immediately (tellraw doesn't get logged by server)
						m.logEntries = append(m.logEntries, LogEntry{
							Timestamp: time.Now(),
							EventType: "chat",
							Player:    "Server",
							Message:   command,
							Severity:  "info",
						})
						m.updateViewportContent()
						command = "say " + command
					}
					return m, sendDockerCommand(m.containerName, command)
				}
				return m, nil
			}
			// Pass other keys to text input
			m.cmdInput, cmd = m.cmdInput.Update(msg)
			return m, cmd
		}

		// Normal mode key handling
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "/":
			// Enter input mode (on All Events or Chat tab)
			if m.activeTab == TabAllEvents || m.activeTab == TabChat {
				m.inputActive = true
				m.cmdInput.Focus()
				// Set appropriate placeholder based on tab
				if m.activeTab == TabChat {
					m.cmdInput.Placeholder = "Enter message..."
				} else {
					m.cmdInput.Placeholder = "Enter command (e.g., list, give Player diamond 64)"
				}
				return m, textinput.Blink
			}
		case " ", "p":
			// Toggle auto-scroll
			m.autoScroll = !m.autoScroll
			if m.autoScroll {
				// When re-enabling, immediately scroll to bottom
				m.updateViewportContent()
			}
			return m, nil
		case "up", "k", "down", "j", "pgup", "pgdown":
			// User is manually scrolling - disable auto-scroll
			m.autoScroll = false
			// Let viewport handle the scroll
			m.viewport, cmd = m.viewport.Update(msg)
			return m, cmd
		case "left", "h":
			if m.activeTab > 0 {
				m.activeTab--
				m.updateViewportContent()
			}
		case "right", "l":
			if m.activeTab < Tab(len(tabNames)-1) {
				m.activeTab++
				m.updateViewportContent()
			}
		case "tab":
			m.activeTab = (m.activeTab + 1) % Tab(len(tabNames))
			m.updateViewportContent()
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		// Header: 3 lines, Tab bar: 2 lines, Footer: 2 lines, Input: 2 lines (when on All Events or Chat) = 9 lines total
		contentHeight := msg.Height - 7
		if m.activeTab == TabAllEvents || m.activeTab == TabChat {
			contentHeight -= 2 // Make room for input field
		}
		if contentHeight < 1 {
			contentHeight = 1
		}
		if !m.ready {
			m.viewport = viewport.New(msg.Width, contentHeight)
			m.ready = true
		} else {
			m.viewport.Width = msg.Width
			m.viewport.Height = contentHeight
		}
		// Update input width
		m.cmdInput.Width = msg.Width - 4
		m.updateViewportContent()

	case cmdResponseMsg:
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Command error: %v", msg.err)
		} else if msg.response != "" {
			// Add command response as a log entry
			m.logEntries = append(m.logEntries, LogEntry{
				Timestamp: time.Now(),
				EventType: "rcon",
				Message:   msg.response,
				Severity:  "info",
			})
			m.updateViewportContent()
		}
		return m, nil

	case logLineMsg:
		m.processLogLine(msg.line)
		m.updateViewportContent()
		return m, waitForLogLine(m.logChan)

	case tickMsg:
		m.updateViewportContent()
		return m, tickCmd()

	case errMsg:
		m.statusMsg = fmt.Sprintf("Error: %v", msg.err)
		return m, nil
	}

	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

// sendDockerCommand sends a command to the Minecraft server via docker exec rcon-cli
func sendDockerCommand(containerName, command string) tea.Cmd {
	return func() tea.Msg {
		// Process command aliases
		command = processCommandAlias(command)

		cmd := exec.Command("docker", "exec", containerName, "rcon-cli", command)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return cmdResponseMsg{response: "", err: fmt.Errorf("%v: %s", err, string(output))}
		}
		response := strings.TrimSpace(string(output))
		return cmdResponseMsg{response: response, err: nil}
	}
}

// processCommandAlias converts command aliases to their full form
func processCommandAlias(command string) string {
	// "say <message>" -> tellraw with [Server] prefix
	if strings.HasPrefix(strings.ToLower(command), "say ") {
		message := strings.TrimPrefix(command, command[:4]) // Remove "say " preserving original case
		// Escape quotes in message for JSON
		message = strings.ReplaceAll(message, `\`, `\\`)
		message = strings.ReplaceAll(message, `"`, `\"`)
		return fmt.Sprintf(`tellraw @a [{"text":"[Server] ","color":"gray"},{"text":"%s","color":"white"}]`, message)
	}
	return command
}

// loadUserCache reads usercache.json and returns a map of UUID -> player name
func loadUserCache(serverRoot string) map[string]string {
	uuidToName := make(map[string]string)

	cacheFile := filepath.Join(serverRoot, "usercache.json")
	data, err := os.ReadFile(cacheFile)
	if err != nil {
		return uuidToName
	}

	var cache []struct {
		Name string `json:"name"`
		UUID string `json:"uuid"`
	}

	if err := json.Unmarshal(data, &cache); err != nil {
		return uuidToName
	}

	for _, entry := range cache {
		uuidToName[entry.UUID] = entry.Name
	}

	return uuidToName
}

// loadHistoricalPlayers scans the stats directory and pre-populates players map
func loadHistoricalPlayers(statsPath, serverRoot string) map[string]*Player {
	players := make(map[string]*Player)

	// Load UUID -> name mapping from usercache
	uuidToName := loadUserCache(serverRoot)

	// Scan stats directory for all player files
	files, err := os.ReadDir(statsPath)
	if err != nil {
		return players
	}

	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}

		// Extract UUID from filename (remove .json)
		uuid := strings.TrimSuffix(file.Name(), ".json")

		// Look up player name
		name, exists := uuidToName[uuid]
		if !exists {
			// If not in usercache, use UUID as name (fallback)
			name = uuid[:8] + "..."
		}

		// Read stats from stats file
		stats := readPlayerStats(statsPath, uuid)

		// Create player entry
		players[name] = &Player{
			Name:             name,
			UUID:             uuid,
			IsOnline:         false,
			TotalJoins:       0, // Unknown from stats
			TotalPlaytime:    stats.Playtime,
			ChatMessageCount: 0,
			CommandCount:     0,
		}
	}

	return players
}

// parseLogTimestamp extracts timestamp from a log line.
// Log format: [04Dec2025 19:21:26.945] ... Returns current time if parsing fails.
func (m *model) parseLogTimestamp(line string) time.Time {
	if matches := timestampPattern.FindStringSubmatch(line); len(matches) > 1 {
		// Format: 04Dec2025 19:21:26
		if parsed, err := time.ParseInLocation("02Jan2006 15:04:05", matches[1], time.Local); err == nil {
			return parsed
		}
	}
	return time.Now()
}

func (m *model) processLogLine(line string) {
	now := m.parseLogTimestamp(line)

	// Check for UUID login (happens before "joined the game")
	// This captures the player's UUID for stats file lookup
	if matches := uuidPattern.FindStringSubmatch(line); len(matches) > 2 {
		playerName := matches[1]
		uuid := matches[2]

		// Store UUID with player (create player if doesn't exist)
		if p, exists := m.players[playerName]; exists {
			p.UUID = uuid
		} else {
			m.players[playerName] = &Player{
				Name:             playerName,
				UUID:             uuid,
				IsOnline:         false,
				TotalJoins:       0,
				TotalPlaytime:    0,
				ChatMessageCount: 0,
				CommandCount:     0,
			}
		}
		return
	}

	// Check errors first (PRIORITY)
	if matches := errorPattern.FindStringSubmatch(line); len(matches) > 1 {
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "error",
			Message:   matches[1],
			Severity:  "error",
		})
	} else if matches := warningPattern.FindStringSubmatch(line); len(matches) > 1 {
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "warning",
			Message:   matches[1],
			Severity:  "warning",
		})
	} else if matches := joinPattern.FindStringSubmatch(line); len(matches) > 1 {
		playerName := matches[1]

		// Update player tracking
		if p, exists := m.players[playerName]; exists {
			p.IsOnline = true
			p.JoinedAt = now
			p.TotalJoins++
			// Start a new session
			p.Sessions = append(p.Sessions, Session{Start: now})
		} else {
			m.players[playerName] = &Player{
				Name:             playerName,
				IsOnline:         true,
				JoinedAt:         now,
				TotalJoins:       1,
				TotalPlaytime:    0,
				ChatMessageCount: 0,
				CommandCount:     0,
				Sessions:         []Session{{Start: now}},
			}
		}

		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "join",
			Player:    playerName,
			Message:   playerName + " joined the game",
			Severity:  "info",
		})
	} else if matches := leavePattern.FindStringSubmatch(line); len(matches) > 1 {
		playerName := matches[1]

		// Update player tracking
		if p, exists := m.players[playerName]; exists {
			p.IsOnline = false
			p.LastSeen = now
			// Close the current session
			if len(p.Sessions) > 0 && p.Sessions[len(p.Sessions)-1].End.IsZero() {
				p.Sessions[len(p.Sessions)-1].End = now
			}
		}

		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "leave",
			Player:    playerName,
			Message:   playerName + " left the game",
			Severity:  "info",
		})
	} else if matches := deathPattern.FindStringSubmatch(line); len(matches) > 2 {
		playerName := matches[1]
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "death",
			Player:    playerName,
			Message:   matches[2], // Death cause (e.g., "was slain by Zombie")
			Severity:  "info",
		})
	} else if matches := chatPattern.FindStringSubmatch(line); len(matches) > 2 {
		playerName := matches[1]

		// Increment chat counter for this player
		if p, exists := m.players[playerName]; exists {
			p.ChatMessageCount++
		}

		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "chat",
			Player:    playerName,
			Message:   matches[2],
			Severity:  "info",
		})
	} else if matches := commandPattern.FindStringSubmatch(line); len(matches) > 2 {
		playerName := matches[1]

		// Increment command counter for this player
		if p, exists := m.players[playerName]; exists {
			p.CommandCount++
		}

		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "command",
			Player:    playerName,
			Message:   matches[2],
			Severity:  "info",
		})
	} else if matches := serverPattern.FindStringSubmatch(line); len(matches) > 1 {
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "server",
			Message:   matches[1],
			Severity:  "info",
		})
	} else if matches := loginPattern.FindStringSubmatch(line); len(matches) > 4 {
		playerName := matches[1]
		ip := matches[2]
		coords := matches[4]
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "login",
			Player:    playerName,
			Message:   fmt.Sprintf("from %s at (%s)", ip, coords),
			Severity:  "info",
		})
	} else if matches := disconnectPattern.FindStringSubmatch(line); len(matches) > 2 {
		playerName := matches[1]
		reason := matches[2]
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "disconnect",
			Player:    playerName,
			Message:   reason,
			Severity:  "info",
		})
	} else if matches := advancementPattern.FindStringSubmatch(line); len(matches) > 3 {
		playerName := matches[1]
		advType := matches[2]
		advName := matches[3]
		var msg string
		switch advType {
		case "completed the challenge":
			msg = "completed challenge [" + advName + "]"
		case "reached the goal":
			msg = "reached goal [" + advName + "]"
		default:
			msg = "earned [" + advName + "]"
		}
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "advancement",
			Player:    playerName,
			Message:   msg,
			Severity:  "info",
		})
	} else if matches := teleportPattern.FindStringSubmatch(line); len(matches) > 2 {
		playerName := matches[1]
		coords := matches[2]
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "teleport",
			Player:    playerName,
			Message:   "to " + coords,
			Severity:  "info",
		})
	} else if matches := gamemodePattern.FindStringSubmatch(line); len(matches) > 2 {
		playerName := matches[1]
		gamemode := matches[2]
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "gamemode",
			Player:    playerName,
			Message:   gamemode,
			Severity:  "info",
		})
	} else if matches := adminPattern.FindStringSubmatch(line); len(matches) > 1 {
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "admin",
			Message:   matches[1],
			Severity:  "info",
		})
	} else if matches := infoPattern.FindStringSubmatch(line); len(matches) > 1 {
		// Catch-all for other INFO messages
		m.logEntries = append(m.logEntries, LogEntry{
			Timestamp: now,
			EventType: "info",
			Message:   matches[1],
			Severity:  "info",
		})
	}

	// Keep rolling buffer of last 1000 entries (increased from 100)
	if len(m.logEntries) > 1000 {
		m.logEntries = m.logEntries[1:]
	}
}

func (m model) View() string {
	if !m.ready {
		return "Initializing..."
	}

	// Build the UI components
	header := m.renderHeader()
	tabBar := m.renderTabBar()
	footer := m.renderFooter()

	// Calculate heights
	headerHeight := lipgloss.Height(header)
	tabBarHeight := lipgloss.Height(tabBar)
	footerHeight := lipgloss.Height(footer)

	// Build input bar for All Events and Chat tabs
	var inputBar string
	inputBarHeight := 0
	if m.activeTab == TabAllEvents || m.activeTab == TabChat {
		inputBar = m.renderInputBar()
		inputBarHeight = lipgloss.Height(inputBar)
	}

	// Ensure viewport fits properly
	availableHeight := m.height - headerHeight - tabBarHeight - footerHeight - inputBarHeight
	if availableHeight != m.viewport.Height {
		m.viewport.Height = availableHeight
		if availableHeight > 0 {
			m.updateViewportContent()
		}
	}

	// Combine all sections
	if m.activeTab == TabAllEvents || m.activeTab == TabChat {
		return lipgloss.JoinVertical(lipgloss.Left,
			header,
			tabBar,
			m.viewport.View(),
			inputBar,
			footer,
		)
	}

	return lipgloss.JoinVertical(lipgloss.Left,
		header,
		tabBar,
		m.viewport.View(),
		footer,
	)
}

// renderInputBar renders the command input field
func (m *model) renderInputBar() string {
	inputStyle := lipgloss.NewStyle().
		Background(colorSurface0).
		Foreground(colorText).
		Padding(0, 2).
		Border(lipgloss.RoundedBorder(), true, false, false, false).
		BorderForeground(colorSurface2)

	// Set placeholder based on active tab
	if m.activeTab == TabChat {
		m.cmdInput.Placeholder = "Enter message..."
	} else {
		m.cmdInput.Placeholder = "Enter command (e.g., list, give Player diamond 64)"
	}

	var prefix string
	if m.inputActive {
		prefix = lipgloss.NewStyle().Foreground(colorLavender).Bold(true).Render("❯ ")
	} else {
		prefix = lipgloss.NewStyle().Foreground(colorSubtext0).Render("/ ")
	}

	return inputStyle.Width(m.width).Render(prefix + m.cmdInput.View())
}

func (m *model) renderHeader() string {
	onlineCount := 0
	offlineCount := 0
	for _, p := range m.players {
		if p.IsOnline {
			onlineCount++
		} else {
			offlineCount++
		}
	}

	// Count warnings and errors
	warningCount := 0
	errorCount := 0
	for _, entry := range m.logEntries {
		switch entry.EventType {
		case "warning":
			warningCount++
		case "error":
			errorCount++
		}
	}

	// Title with styled icon
	titleStyle := lipgloss.NewStyle().Foreground(colorLavender).Bold(true)
	title := titleStyle.Render("⛏ Minecraft Server Monitor")

	// Stats with colored indicators
	statsStyle := lipgloss.NewStyle().Foreground(colorSubtext1)
	stats := fmt.Sprintf("%s %s   %s %s   %s %s   %s %s   %s %s",
		onlineStyle.Render("●"),
		statsStyle.Render(fmt.Sprintf("%d online", onlineCount)),
		offlineStyle.Render("●"),
		statsStyle.Render(fmt.Sprintf("%d offline", offlineCount)),
		lipgloss.NewStyle().Foreground(colorBlue).Render("●"),
		statsStyle.Render(fmt.Sprintf("%d events", len(m.logEntries))),
		logWarningStyle.Render("●"),
		statsStyle.Render(fmt.Sprintf("%d warnings", warningCount)),
		logErrorStyle.Render("●"),
		statsStyle.Render(fmt.Sprintf("%d errors", errorCount)))

	header := lipgloss.JoinVertical(lipgloss.Left, title, stats)
	return headerStyle.Width(m.width).Render(header)
}

func (m *model) renderTabBar() string {
	var tabs []string
	for i, name := range tabNames {
		if Tab(i) == m.activeTab {
			tabs = append(tabs, activeTabStyle.Render(name))
		} else {
			tabs = append(tabs, tabStyle.Render(name))
		}
	}
	tabBar := lipgloss.JoinHorizontal(lipgloss.Top, tabs...)
	return tabBarStyle.Width(m.width).Render(tabBar)
}

func (m *model) renderFooter() string {
	keyStyle := lipgloss.NewStyle().Foreground(colorLavender)
	sepStyle := lipgloss.NewStyle().Foreground(colorSurface2)
	descStyle := lipgloss.NewStyle().Foreground(colorSubtext0)

	sep := sepStyle.Render(" │ ")

	var scrollStatus string
	if m.autoScroll {
		scrollStatus = lipgloss.NewStyle().Foreground(colorGreen).Render("● ") + descStyle.Render("Auto-scroll")
	} else {
		scrollStatus = lipgloss.NewStyle().Foreground(colorYellow).Render("● ") + descStyle.Render("Paused")
	}

	var keys string
	if m.inputActive {
		keys = keyStyle.Render("Enter") + descStyle.Render(" Send") + sep +
			keyStyle.Render("Esc") + descStyle.Render(" Cancel")
	} else if m.activeTab == TabAllEvents {
		keys = keyStyle.Render("↑↓") + descStyle.Render(" Scroll") + sep +
			keyStyle.Render("/") + descStyle.Render(" Command") + sep +
			keyStyle.Render("Space") + descStyle.Render(" Pause") + sep +
			keyStyle.Render("q") + descStyle.Render(" Quit") + sep +
			scrollStatus
	} else if m.activeTab == TabChat {
		keys = keyStyle.Render("↑↓") + descStyle.Render(" Scroll") + sep +
			keyStyle.Render("/") + descStyle.Render(" Chat") + sep +
			keyStyle.Render("Space") + descStyle.Render(" Pause") + sep +
			keyStyle.Render("q") + descStyle.Render(" Quit") + sep +
			scrollStatus
	} else {
		keys = keyStyle.Render("↑↓") + descStyle.Render(" Scroll") + sep +
			keyStyle.Render("Space") + descStyle.Render(" Pause") + sep +
			keyStyle.Render("q") + descStyle.Render(" Quit") + sep +
			scrollStatus
	}

	return footerStyle.Width(m.width).Render(keys)
}

func (m *model) updateViewportContent() {
	if !m.ready {
		return
	}

	var content string
	switch m.activeTab {
	case TabAllEvents:
		content = m.renderAllEvents()
	case TabChat:
		content = m.renderChat()
	case TabAlerts:
		content = m.renderAlerts()
	case TabPlayers:
		content = m.renderPlayers()
	}

	m.viewport.SetContent(content)

	// Auto-scroll to bottom if enabled
	if m.autoScroll {
		m.viewport.GotoBottom()
	}
}

func (m *model) renderAllEvents() string {
	var b strings.Builder

	if len(m.logEntries) == 0 {
		emptyStyle := lipgloss.NewStyle().Foreground(colorSubtext0).Italic(true)
		b.WriteString(emptyStyle.Render("No events yet. Monitoring server activity..."))
		b.WriteString("\n")
		return b.String()
	}

	// Show all events in chronological order (oldest first)
	// Tag style helper - all tags are 8 chars wide for alignment
	makeTag := func(label string, bg lipgloss.Color) string {
		return lipgloss.NewStyle().
			Foreground(colorBase).
			Background(bg).
			Width(8).
			Align(lipgloss.Center).
			Render(label)
	}

	// Prefix width: "HH:MM:SS " (9) + "[  TAG  ] " (10) = 19 chars
	prefixWidth := 19
	indent := strings.Repeat(" ", prefixWidth)
	msgWidth := m.width - prefixWidth
	if msgWidth < 20 {
		msgWidth = 20
	}

	for i := 0; i < len(m.logEntries); i++ {
		entry := m.logEntries[i]
		timeStr := timestampStyle.Render(entry.Timestamp.Format("15:04:05"))

		var eventTag string
		var plainMsg string // Plain text for wrapping
		var msgColor lipgloss.Color

		switch entry.EventType {
		case "join":
			eventTag = makeTag("JOIN", colorGreen)
			plainMsg = entry.Player + " joined the game"
			msgColor = colorText
		case "leave":
			eventTag = makeTag("LEAVE", colorRed)
			plainMsg = entry.Player + " left the game"
			msgColor = colorText
		case "death":
			eventTag = makeTag("DEATH", colorPeach)
			plainMsg = entry.Player + " " + entry.Message
			msgColor = colorPeach
		case "chat":
			eventTag = makeTag("CHAT", colorSky)
			plainMsg = entry.Player + ": " + entry.Message
			msgColor = colorText
		case "command":
			eventTag = makeTag("CMD", colorMauve)
			plainMsg = entry.Player + " → " + entry.Message
			msgColor = colorText
		case "server":
			eventTag = makeTag("SERVER", colorYellow)
			plainMsg = entry.Message
			msgColor = colorText
		case "warning":
			eventTag = makeTag("WARN", colorYellow)
			plainMsg = entry.Message
			msgColor = colorYellow
		case "error":
			eventTag = makeTag("ERROR", colorRed)
			plainMsg = entry.Message
			msgColor = colorRed
		case "rcon":
			eventTag = makeTag("RCON", colorMauve)
			plainMsg = entry.Message
			msgColor = colorText
		case "login":
			eventTag = makeTag("LOGIN", colorGreen)
			plainMsg = entry.Player + " " + entry.Message
			msgColor = colorText
		case "disconnect":
			eventTag = makeTag("DISCON", colorRed)
			plainMsg = entry.Player + " - " + entry.Message
			msgColor = colorText
		case "advancement":
			eventTag = makeTag("ADVANCE", colorTeal)
			plainMsg = entry.Player + " " + entry.Message
			msgColor = colorText
		case "teleport":
			eventTag = makeTag("TELE", colorBlue)
			plainMsg = entry.Player + " " + entry.Message
			msgColor = colorText
		case "gamemode":
			eventTag = makeTag("MODE", colorBlue)
			plainMsg = entry.Player + " → " + entry.Message
			msgColor = colorText
		case "admin":
			eventTag = makeTag("ADMIN", colorMauve)
			plainMsg = entry.Message
			msgColor = colorMauve
		case "info":
			eventTag = makeTag("INFO", colorSurface2)
			plainMsg = entry.Message
			msgColor = colorSubtext0
		default:
			eventTag = makeTag("???", colorSurface2)
			plainMsg = entry.Message
			msgColor = colorText
		}

		// Wrap the plain message
		wrappedMsg := wrapText(plainMsg, msgWidth, indent)
		// Apply styling to the wrapped message
		msgStyle := lipgloss.NewStyle().Foreground(msgColor)
		styledMsg := msgStyle.Render(wrappedMsg)

		b.WriteString(fmt.Sprintf("%s %s %s\n", timeStr, eventTag, styledMsg))
	}

	return b.String()
}

func (m *model) renderChat() string {
	var b strings.Builder

	// Filter to chat, join, leave, death, and advancement events
	chatCount := 0
	for _, entry := range m.logEntries {
		if entry.EventType == "chat" || entry.EventType == "join" || entry.EventType == "leave" || entry.EventType == "death" || entry.EventType == "advancement" {
			chatCount++
		}
	}

	if chatCount == 0 {
		emptyStyle := lipgloss.NewStyle().Foreground(colorSubtext0).Italic(true)
		b.WriteString(emptyStyle.Render("No chat activity yet."))
		b.WriteString("\n")
		return b.String()
	}

	// Prefix width: "HH:MM:SS " (9) + "X " (2) = 11 chars for most, chat has longer prefix
	prefixWidth := 11
	indent := strings.Repeat(" ", prefixWidth)
	msgWidth := m.width - prefixWidth
	if msgWidth < 20 {
		msgWidth = 20
	}

	// Show chat events in chronological order
	for i := 0; i < len(m.logEntries); i++ {
		entry := m.logEntries[i]

		// Only show chat, join, leave, death, and advancement events
		if entry.EventType != "chat" && entry.EventType != "join" && entry.EventType != "leave" && entry.EventType != "death" && entry.EventType != "advancement" {
			continue
		}

		timeStr := timestampStyle.Render(entry.Timestamp.Format("15:04:05"))

		switch entry.EventType {
		case "chat":
			// Chat has format: "HH:MM:SS <Player> message" - adjust indent for player name
			chatPrefix := 11 + len(entry.Player) + 2 // time + < + player + > + space
			chatIndent := strings.Repeat(" ", chatPrefix)
			chatMsgWidth := m.width - chatPrefix
			if chatMsgWidth < 20 {
				chatMsgWidth = 20
			}
			wrappedMsg := wrapText(entry.Message, chatMsgWidth, chatIndent)
			bracket := lipgloss.NewStyle().Foreground(colorSubtext0)
			msgStyle := lipgloss.NewStyle().Foreground(colorText)
			b.WriteString(fmt.Sprintf("%s %s%s%s %s\n",
				timeStr,
				bracket.Render("<"),
				playerNameStyle.Render(entry.Player),
				bracket.Render(">"),
				msgStyle.Render(wrappedMsg)))
		case "join":
			plainMsg := entry.Player + " joined the game"
			wrappedMsg := wrapText(plainMsg, msgWidth, indent)
			b.WriteString(fmt.Sprintf("%s %s %s\n",
				timeStr,
				lipgloss.NewStyle().Foreground(colorGreen).Render("→"),
				logJoinStyle.Render(wrappedMsg)))
		case "leave":
			plainMsg := entry.Player + " left the game"
			wrappedMsg := wrapText(plainMsg, msgWidth, indent)
			b.WriteString(fmt.Sprintf("%s %s %s\n",
				timeStr,
				lipgloss.NewStyle().Foreground(colorRed).Render("←"),
				logLeaveStyle.Render(wrappedMsg)))
		case "death":
			plainMsg := entry.Player + " " + entry.Message
			wrappedMsg := wrapText(plainMsg, msgWidth, indent)
			b.WriteString(fmt.Sprintf("%s %s %s\n",
				timeStr,
				lipgloss.NewStyle().Foreground(colorPeach).Render("☠"),
				logDeathStyle.Render(wrappedMsg)))
		case "advancement":
			plainMsg := entry.Player + " " + entry.Message
			wrappedMsg := wrapText(plainMsg, msgWidth, indent)
			b.WriteString(fmt.Sprintf("%s %s %s\n",
				timeStr,
				lipgloss.NewStyle().Foreground(colorTeal).Render("★"),
				lipgloss.NewStyle().Foreground(colorTeal).Render(wrappedMsg)))
		}
	}

	return b.String()
}

func (m *model) renderAlerts() string {
	var b strings.Builder

	// Filter to only warnings and errors
	alertCount := 0
	for _, entry := range m.logEntries {
		if entry.EventType == "warning" || entry.EventType == "error" {
			alertCount++
		}
	}

	if alertCount == 0 {
		successStyle := lipgloss.NewStyle().Foreground(colorGreen)
		emptyStyle := lipgloss.NewStyle().Foreground(colorSubtext0).Italic(true)
		b.WriteString(successStyle.Render("✓ "))
		b.WriteString(emptyStyle.Render("No warnings or errors. Server is running smoothly."))
		b.WriteString("\n")
		return b.String()
	}

	// Prefix width: "HH:MM:SS " (9) + "[  TAG  ] " (10) = 19 chars
	prefixWidth := 19
	indent := strings.Repeat(" ", prefixWidth)
	msgWidth := m.width - prefixWidth
	if msgWidth < 20 {
		msgWidth = 20
	}

	// Show alerts in chronological order (oldest first)
	for i := 0; i < len(m.logEntries); i++ {
		entry := m.logEntries[i]

		// Only show warnings and errors
		if entry.EventType != "warning" && entry.EventType != "error" {
			continue
		}

		timeStr := timestampStyle.Render(entry.Timestamp.Format("15:04:05"))

		makeTag := func(label string, bg lipgloss.Color) string {
			return lipgloss.NewStyle().
				Foreground(colorBase).
				Background(bg).
				Bold(true).
				Width(8).
				Align(lipgloss.Center).
				Render(label)
		}

		var eventTag string
		var msgColor lipgloss.Color
		switch entry.EventType {
		case "warning":
			eventTag = makeTag("WARN", colorYellow)
			msgColor = colorYellow
		case "error":
			eventTag = makeTag("ERROR", colorRed)
			msgColor = colorRed
		}

		wrappedMsg := wrapText(entry.Message, msgWidth, indent)
		msgStyle := lipgloss.NewStyle().Foreground(msgColor)
		b.WriteString(fmt.Sprintf("%s %s %s\n", timeStr, eventTag, msgStyle.Render(wrappedMsg)))
	}

	return b.String()
}

func (m *model) renderPlayers() string {
	var b strings.Builder

	if len(m.players) == 0 {
		emptyStyle := lipgloss.NewStyle().Foreground(colorSubtext0).Italic(true)
		b.WriteString(emptyStyle.Render("No players tracked yet."))
		b.WriteString("\n")
		return b.String()
	}

	// Table title
	titleStyle := lipgloss.NewStyle().Foreground(colorLavender).Bold(true)
	b.WriteString(titleStyle.Render("Player Statistics"))
	b.WriteString("\n\n")

	// Column headers
	headerStyle := lipgloss.NewStyle().Foreground(colorSubtext0).Bold(true)
	borderStyle := lipgloss.NewStyle().Foreground(colorSurface2)

	// Fixed column widths
	colPlayer := 16
	colStatus := 10
	colPlaytime := 10
	colToday := 10
	colLastSeen := 16
	colDeaths := 7
	colChat := 6
	colCmds := 6

	header := fmt.Sprintf("  %-*s  %-*s  %-*s  %-*s  %-*s  %-*s  %-*s  %-*s",
		colPlayer, "Player",
		colStatus, "Status",
		colPlaytime, "Playtime",
		colToday, "Today",
		colLastSeen, "Last Seen",
		colDeaths, "Deaths",
		colChat, "Chat",
		colCmds, "Cmds")
	b.WriteString(headerStyle.Render(header))
	b.WriteString("\n")
	b.WriteString(borderStyle.Render("  " + strings.Repeat("─", colPlayer+colStatus+colPlaytime+colToday+colLastSeen+colDeaths+colChat+colCmds+14)))
	b.WriteString("\n")

	// Sort players: online first, then alphabetically within each group
	playerNames := make([]string, 0, len(m.players))
	for name := range m.players {
		playerNames = append(playerNames, name)
	}

	// Custom sort: online players first, then alphabetically
	sort.Slice(playerNames, func(i, j int) bool {
		pi := m.players[playerNames[i]]
		pj := m.players[playerNames[j]]

		// If one is online and the other isn't, online comes first
		if pi.IsOnline != pj.IsOnline {
			return pi.IsOnline
		}

		// Both have same online status, sort alphabetically
		return playerNames[i] < playerNames[j]
	})

	// Render each player row
	for _, name := range playerNames {
		p := m.players[name]

		// Player name (fixed width, styled after padding)
		playerName := fmt.Sprintf("%-*s", colPlayer, truncateString(p.Name, colPlayer))
		if p.IsOnline {
			playerName = lipgloss.NewStyle().Foreground(colorLavender).Bold(true).Render(playerName)
		} else {
			playerName = lipgloss.NewStyle().Foreground(colorText).Render(playerName)
		}

		// Status (fixed width with dot)
		var statusStr string
		if p.IsOnline {
			statusStr = onlineStyle.Render("●") + " " + lipgloss.NewStyle().Foreground(colorText).Render(fmt.Sprintf("%-*s", colStatus-2, "Online"))
		} else {
			statusStr = offlineStyle.Render("●") + " " + lipgloss.NewStyle().Foreground(colorSubtext0).Render(fmt.Sprintf("%-*s", colStatus-2, "Offline"))
		}

		// Read stats from Minecraft stats file
		playerStats := readPlayerStats(m.statsPath, p.UUID)
		totalPlaytime := playerStats.Playtime

		// If player is online, add current session (stats file updates on save/logout)
		if p.IsOnline && !p.JoinedAt.IsZero() {
			currentSession := time.Since(p.JoinedAt)
			totalPlaytime += currentSession
		}
		playtimeStr := lipgloss.NewStyle().Foreground(colorTeal).Render(fmt.Sprintf("%-*s", colPlaytime, formatDuration(totalPlaytime)))

		// Today's playtime (last 24 hours)
		todayPlaytime := calculatePlaytimeToday(p.Sessions)
		todayStr := lipgloss.NewStyle().Foreground(colorSky).Render(fmt.Sprintf("%-*s", colToday, formatDuration(todayPlaytime)))

		// Last seen (fixed width)
		var lastSeenStr string
		if p.IsOnline {
			lastSeenStr = lipgloss.NewStyle().Foreground(colorGreen).Render(fmt.Sprintf("%-*s", colLastSeen, "Now"))
		} else if !p.LastSeen.IsZero() {
			lastSeenStr = lipgloss.NewStyle().Foreground(colorSubtext0).Render(fmt.Sprintf("%-*s", colLastSeen, p.LastSeen.Format("01/02/06 3:04PM")))
		} else {
			lastSeenStr = lipgloss.NewStyle().Foreground(colorSubtext0).Render(fmt.Sprintf("%-*s", colLastSeen, "N/A"))
		}

		// Stats (fixed width)
		statStyle := lipgloss.NewStyle().Foreground(colorSubtext1)
		deathsStr := lipgloss.NewStyle().Foreground(colorPeach).Render(fmt.Sprintf("%-*d", colDeaths, playerStats.Deaths))
		chatStr := statStyle.Render(fmt.Sprintf("%-*d", colChat, p.ChatMessageCount))
		cmdsStr := statStyle.Render(fmt.Sprintf("%-*d", colCmds, p.CommandCount))

		b.WriteString(fmt.Sprintf("  %s  %s  %s  %s  %s  %s  %s  %s\n",
			playerName,
			statusStr,
			playtimeStr,
			todayStr,
			lastSeenStr,
			deathsStr,
			chatStr,
			cmdsStr,
		))
	}

	return b.String()
}

// truncateString truncates a string to maxLen and adds ellipsis if needed
func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}

// wrapText wraps text to fit within maxWidth, with optional indent for continuation lines
func wrapText(text string, maxWidth int, indent string) string {
	if maxWidth <= 0 || len(text) <= maxWidth {
		return text
	}

	var result strings.Builder
	indentLen := len(indent)
	remaining := text

	// First line uses full width
	firstLineWidth := maxWidth
	if len(remaining) <= firstLineWidth {
		return remaining
	}

	// Find a good break point for first line
	breakPoint := firstLineWidth
	for breakPoint > 0 && remaining[breakPoint] != ' ' {
		breakPoint--
	}
	if breakPoint == 0 {
		breakPoint = firstLineWidth // No space found, hard break
	}

	result.WriteString(remaining[:breakPoint])
	remaining = strings.TrimLeft(remaining[breakPoint:], " ")

	// Subsequent lines have reduced width due to indent
	lineWidth := maxWidth - indentLen
	if lineWidth <= 0 {
		lineWidth = 10 // Minimum width
	}

	for len(remaining) > 0 {
		result.WriteString("\n")
		result.WriteString(indent)

		if len(remaining) <= lineWidth {
			result.WriteString(remaining)
			break
		}

		// Find break point
		breakPoint = lineWidth
		for breakPoint > 0 && remaining[breakPoint] != ' ' {
			breakPoint--
		}
		if breakPoint == 0 {
			breakPoint = lineWidth
		}

		result.WriteString(remaining[:breakPoint])
		remaining = strings.TrimLeft(remaining[breakPoint:], " ")
	}

	return result.String()
}

// formatDuration formats a time.Duration into a human-readable string
func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	} else if d < time.Hour {
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	} else if d < 24*time.Hour {
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	} else {
		days := int(d.Hours()) / 24
		hours := int(d.Hours()) % 24
		return fmt.Sprintf("%dd %dh", days, hours)
	}
}

// calculatePlaytimeToday calculates total playtime within the last 24 hours
func calculatePlaytimeToday(sessions []Session) time.Duration {
	var total time.Duration
	cutoff := time.Now().Add(-24 * time.Hour)

	for _, session := range sessions {
		// Skip sessions that ended before the 24h window
		if !session.End.IsZero() && session.End.Before(cutoff) {
			continue
		}

		// Determine effective start (clamp to cutoff if session started earlier)
		start := session.Start
		if start.Before(cutoff) {
			start = cutoff
		}

		// Determine effective end (use now if session is still active)
		end := session.End
		if end.IsZero() {
			end = time.Now()
		}

		// Add the duration if it's positive
		if end.After(start) {
			total += end.Sub(start)
		}
	}

	return total
}

// PlayerStats holds statistics read from Minecraft's stats file
type PlayerStats struct {
	Playtime time.Duration
	Deaths   int
}

// readPlayerStats reads stats from Minecraft's stats file
// Stats files are stored as world/stats/<uuid>.json
func readPlayerStats(statsPath, uuid string) PlayerStats {
	result := PlayerStats{}

	if uuid == "" {
		return result
	}

	statsFile := filepath.Join(statsPath, uuid+".json")

	// Check if file exists
	if _, err := os.Stat(statsFile); os.IsNotExist(err) {
		return result
	}

	// Read file
	data, err := os.ReadFile(statsFile)
	if err != nil {
		return result
	}

	// Parse JSON - Minecraft stats format
	var stats struct {
		Stats struct {
			Custom map[string]int `json:"minecraft:custom"`
		} `json:"stats"`
	}

	if err := json.Unmarshal(data, &stats); err != nil {
		return result
	}

	// Get play_time in ticks (20 ticks = 1 second)
	if playTimeTicks, exists := stats.Stats.Custom["minecraft:play_time"]; exists {
		seconds := playTimeTicks / 20
		result.Playtime = time.Duration(seconds) * time.Second
	}

	// Get deaths
	if deaths, exists := stats.Stats.Custom["minecraft:deaths"]; exists {
		result.Deaths = deaths
	}

	return result
}

// watchLogFile watches the Minecraft log file for changes and sends lines to the channel
func watchLogFile(path string, logChan chan string) {
	// First, read and process existing log file
	file, err := os.Open(path)
	if err != nil {
		return
	}

	// Read existing lines and send them to channel
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) != "" {
			logChan <- line
		}
	}
	file.Close()

	// Now set up file watcher for new entries
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return
	}
	defer watcher.Close()

	err = watcher.Add(path)
	if err != nil {
		return
	}

	// Open file for reading new content
	file, err = os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	// Seek to end of file
	file.Seek(0, 2)
	reader := bufio.NewReader(file)

	// Watch for changes continuously
	for {
		select {
		case event := <-watcher.Events:
			if event.Op&fsnotify.Write == fsnotify.Write {
				// Read all new lines
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						break
					}
					trimmed := strings.TrimSpace(line)
					if trimmed != "" {
						logChan <- trimmed
					}
				}
			}
		case <-watcher.Errors:
			return
		}
	}
}

// waitForLogLine returns a command that waits for the next log line from the channel
func waitForLogLine(logChan chan string) tea.Cmd {
	return func() tea.Msg {
		line := <-logChan
		return logLineMsg{line: line}
	}
}

// tickCmd returns a command that sends a tick message every second
func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// Config holds application configuration
type Config struct {
	LogPath       string
	ContainerName string
}

// loadConfig reads configuration from various sources
// Priority: 1. Environment variables, 2. Config file, 3. Defaults
func loadConfig() (Config, error) {
	config := Config{
		ContainerName: "minecraft-server", // default
	}

	// Load from config file first (~/.config/minecraftsiem/config)
	homeDir, err := os.UserHomeDir()
	if err == nil {
		configPath := filepath.Join(homeDir, ".config", "minecraftsiem", "config")
		if data, err := os.ReadFile(configPath); err == nil {
			lines := strings.Split(string(data), "\n")
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				parts := strings.SplitN(line, "=", 2)
				if len(parts) == 2 {
					key := strings.TrimSpace(parts[0])
					value := strings.TrimSpace(parts[1])
					switch key {
					case "log_path":
						config.LogPath = value
					case "container_name":
						config.ContainerName = value
					}
				}
			}
		}
	}

	// Environment variables override config file
	if envPath := os.Getenv("MINECRAFT_LOG_PATH"); envPath != "" {
		config.LogPath = envPath
	}
	if envContainer := os.Getenv("MINECRAFT_CONTAINER"); envContainer != "" {
		config.ContainerName = envContainer
	}

	// Command-line argument overrides everything (for log path)
	if len(os.Args) >= 2 {
		config.LogPath = os.Args[1]
	}

	if config.LogPath == "" {
		return config, fmt.Errorf("no log path configured")
	}

	return config, nil
}

func main() {
	config, err := loadConfig()
	if err != nil {
		fmt.Println("Minecraft SIEM - Server Monitor")
		fmt.Println()
		fmt.Println("No log path configured. Set it using one of these methods:")
		fmt.Println()
		fmt.Println("  1. Config file (~/.config/minecraftsiem/config):")
		fmt.Println("     log_path=/path/to/logs/latest.log")
		fmt.Println("     container_name=minecraft-server")
		fmt.Println()
		fmt.Println("  2. Environment variables:")
		fmt.Println("     export MINECRAFT_LOG_PATH=/path/to/logs/latest.log")
		fmt.Println("     export MINECRAFT_CONTAINER=minecraft-server")
		fmt.Println()
		fmt.Println("  3. Command-line argument (log path only):")
		fmt.Println("     minecraftsiem /path/to/logs/latest.log")
		os.Exit(1)
	}

	// Check if log file exists
	if _, err := os.Stat(config.LogPath); os.IsNotExist(err) {
		fmt.Printf("Error: Log file not found: %s\n", config.LogPath)
		os.Exit(1)
	}

	p := tea.NewProgram(
		initialModel(config),
		tea.WithAltScreen(),
	)

	if _, err := p.Run(); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
}
