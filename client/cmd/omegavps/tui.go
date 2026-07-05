package main

// ═══════════════════════════════════════════════════════════════
// OmegaVPS TUI — Premium Terminal Interface
// FANCIDE-inspired: monochrome, pixel art, keyboard-only
// Cross-platform (Windows, Linux, macOS)
// ═══════════════════════════════════════════════════════════════

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// ── ANSI Escape Codes ──

const (
	ANSI_CLEAR = "\033[2J\033[H"
	ANSI_HOME  = "\033[H"
	ANSI_HIDE  = "\033[?25l"
	ANSI_SHOW  = "\033[?25h"
	ANSI_RESET = "\033[0m"
	ANSI_BOLD  = "\033[1m"
)

func ansiPos(row, col int) string {
	return fmt.Sprintf("\033[%d;%dH", row, col)
}

// ── Terminal Helpers ──

func termSize() (width, height int) {
	// Try using stty via shell (works on most systems)
	if runtime.GOOS != "windows" {
		cmd := exec.Command("stty", "size")
		cmd.Stdin = os.Stdin
		out, err := cmd.Output()
		if err == nil {
			fmt.Sscanf(string(out), "%d %d", &height, &width)
			if width > 0 && height > 0 {
				return
			}
		}
	}
	// Fallback: try PowerShell on Windows
	if runtime.GOOS == "windows" {
		cmd := exec.Command("powershell", "-NoProfile", "-Command",
			"$h=$Host.UI.RawUI.WindowSize.Height;$w=$Host.UI.RawUI.WindowSize.Width;Write-Output \"$h $w\"")
		out, err := cmd.Output()
		if err == nil {
			fmt.Sscanf(string(out), "%d %d", &height, &width)
			if width > 0 && height > 0 {
				return
			}
		}
	}
	return 80, 24
}

func enableRaw() {
	if runtime.GOOS == "windows" {
		exec.Command("powershell", "-NoProfile", "-Command",
			"[Console]::TreatControlCAsInput = $true").Run()
		return
	}
	exec.Command("stty", "-echo", "-icanon", "-icrnl", "-ixon", "min", "1", "time", "0").Run()
}

func disableRaw() {
	if runtime.GOOS == "windows" {
		exec.Command("powershell", "-NoProfile", "-Command",
			"[Console]::TreatControlCAsInput = $false").Run()
		return
	}
	exec.Command("stty", "echo", "icanon", "icrnl").Run()
}

func readKey() (string, bool) {
	// Read single byte
	buf := make([]byte, 8)
	n, err := os.Stdin.Read(buf)
	if err != nil || n == 0 {
		return "", false
	}

	// Ctrl+C
	if buf[0] == 3 {
		return "CTRL_C", true
	}

	// Escape sequences (arrows, etc.)
	if buf[0] == 0x1b && n > 1 {
		// Skip CSI sequences like ESC[
		i := 1
		if i < n && buf[i] == '[' {
			i++
			for i < n && buf[i] >= '0' && buf[i] <= '9' {
				i++
			}
			if i < n {
				switch buf[i] {
				case 'A':
					return "UP", true
				case 'B':
					return "DOWN", true
				case 'C':
					return "RIGHT", true
				case 'D':
					return "LEFT", true
				case 'H':
					return "HOME", true
				case 'F':
					return "END", true
				case '~':
					code := string(buf[2:i])
					switch code {
					case "2":
						return "INSERT", true
					case "3":
						return "DELETE", true
					case "5":
						return "PAGEUP", true
					case "6":
						return "PAGEDOWN", true
					}
				}
			}
		}
		return "ESC", true
	}

	switch buf[0] {
	case '\r', '\n':
		return "ENTER", true
	case '\t':
		return "TAB", true
	case 0x7f, 0x08:
		return "BACKSPACE", true
	case 'q', 'Q':
		return "q", true
	case 'w':
		return "w", true
	}

	return "", false
}

// ═══════════════════════════════════════════════════════════════
// PIXEL ART — FANCIDE Robot + Body
// ═══════════════════════════════════════════════════════════════

const logoArt = `
                    ██░░░░░░░░░░░░░░░░░░░░░░██
                  ██░░░░░░░░░░░░░░░░░░░░░░░░░░██
                ██░░░░░░████████████████░░░░░░░░██
              ██░░░░████░░░░░░░░░░░░░░░░████░░░░░░██
            ██░░░░████░░░░░░████████░░░░░░████░░░░░░██
          ██░░░░████░░░░████░░░░░░░░████░░░░████░░░░░░██
        ██░░░░████░░░░████░░░░░░░░░░░░████░░░░████░░░░░░██
      ██░░░░░░████░░░░████░░░░░░░░░░░░░░████░░░░████░░░░░░░░██
    ██░░░░░░░░████░░░░░░████░░░░░░░░░░████░░░░░░████░░░░░░░░░░██
    ██░░░░░░░░░░████░░░░░░████████████████░░░░░░████░░░░░░░░░░░░██
    ██░░░░░░░░░░░░████░░░░░░░░░░░░░░░░░░░░░░░░████░░░░░░░░░░░░░░██
    ██░░░░░░░░░░░░░░████░░░░░░░░░░░░░░░░░░░░████░░░░░░░░░░░░░░░░██
      ██░░░░░░░░░░░░░░████░░░░░░░░░░░░░░░░████░░░░░░░░░░░░░░░░██
        ██░░░░░░░░░░░░░░████░░░░░░░░░░░░████░░░░░░░░░░░░░░░░██
          ██░░░░░░░░░░░░░░░░████░░░░░░████░░░░░░░░░░░░░░░░██
            ██░░░░░░░░░░░░░░░░░░████████░░░░░░░░░░░░░░░░██
              ██░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░██
                ██████░░░░░░░░░░░░░░░░░░░░░░░░██████
                    ████████████████████████████
`

const bodyArt = `
                      ██
                      ██
                    ██████
                  ██    ██
                ██      ██
              ██        ██
            ██          ██
          ██            ██
          ████████████████
          ██            ██
          ██            ██
          ██            ██
          ██            ██
        ██████        ██████
      ██    ██        ██    ██
    ██      ██        ██      ██
`

const titleText = `
  ███████╗ █████╗ ███╗   ██╗ ██████╗██╗██████╗ ███████╗
  ██╔════╝██╔══██╗████╗  ██║██╔════╝██║██╔══██╗██╔════╝
  █████╗  ███████║██╔██╗ ██║██║     ██║██████╔╝█████╗
  ██╔══╝  ██╔══██║██║╚██╗██║██║     ██║██╔══██╗██╔══╝
  ██║     ██║  ██║██║ ╚████║╚██████╗██║██║  ██║███████╗
  ╚═╝     ╚═╝  ╚═╝╚═╝  ╚═══╝ ╚═════╝╚═╝╚═╝  ╚═╝╚══════╝
`

// ═══════════════════════════════════════════════════════════════
// SCREENS
// ═══════════════════════════════════════════════════════════════

type Screen int

const (
	ScreenHome Screen = iota
	ScreenConnectors
	ScreenNotebooks
	ScreenNodeDetail
	ScreenLoading
	ScreenSupport
)

type TUI struct {
	screen     Screen
	menuIdx    int
	subIdx     int
	cfg        Config
	nodes      []NodeInfo
	loadingMsg string
	errorMsg   string
	statusLine string
}

type NodeInfo struct {
	ID       string  `json:"id"`
	Group    string  `json:"group"`
	Status   string  `json:"status"`
	Platform string  `json:"platform"`
	CPUUsage float64 `json:"cpu_usage"`
	RAMUsage float64 `json:"ram_usage"`
	RAMTotal float64 `json:"ram_total"`
}

var homeMenu = []string{"Support", "Web UI", "Connectors", "Notebooks", "Exit"}

var connectorMenu = []string{
	"Render", "SSH VPS", "VPS <1 Core",
	"VPS >1 Core", "Notebooks", "Back",
}

var notebookMenu = []string{
	"Google Colab", "Lightning AI", "Kaggle",
	"SageMaker Studio Lab", "Paperspace", "Other", "Back",
}

// ═══════════════════════════════════════════════════════════════
// TUI CORE
// ═══════════════════════════════════════════════════════════════

func NewTUI(cfg Config) *TUI {
	return &TUI{
		screen:  ScreenHome,
		menuIdx: 0,
		subIdx:  0,
		cfg:     cfg,
	}
}

func (t *TUI) Run() {
	enableRaw()
	defer disableRaw()
	fmt.Print(ANSI_HIDE)
	defer fmt.Print(ANSI_SHOW)

	t.fetchNodes()

	for {
		t.render()
		key, ok := readKey()
		if !ok {
			continue
		}
		if key == "CTRL_C" {
			return
		}

		switch t.screen {
		case ScreenHome:
			switch key {
			case "UP":
				if t.menuIdx > 0 {
					t.menuIdx--
				}
			case "DOWN":
				if t.menuIdx < len(homeMenu)-1 {
					t.menuIdx++
				}
			case "ENTER":
				switch t.menuIdx {
				case 0:
					t.screen = ScreenSupport
				case 1:
					t.openWebUI()
				case 2:
					t.screen = ScreenConnectors
					t.subIdx = 0
				case 3:
					t.screen = ScreenNotebooks
					t.subIdx = 0
				case 4:
					return
				}
			case "q":
				return
			}

		case ScreenConnectors:
			switch key {
			case "UP":
				if t.subIdx > 0 {
					t.subIdx--
				}
			case "DOWN":
				if t.subIdx < len(connectorMenu)-1 {
					t.subIdx++
				}
			case "ENTER":
				if connectorMenu[t.subIdx] == "Back" {
					t.screen = ScreenHome
					t.menuIdx = 2
				} else if connectorMenu[t.subIdx] == "Notebooks" {
					t.screen = ScreenNotebooks
					t.subIdx = 0
				} else {
					t.screen = ScreenNodeDetail
					t.menuIdx = t.subIdx
				}
			case "ESC", "q":
				t.screen = ScreenHome
				t.menuIdx = 2
			}

		case ScreenNotebooks:
			switch key {
			case "UP":
				if t.subIdx > 0 {
					t.subIdx--
				}
			case "DOWN":
				if t.subIdx < len(notebookMenu)-1 {
					t.subIdx++
				}
			case "ENTER":
				if notebookMenu[t.subIdx] == "Back" {
					t.screen = ScreenHome
					t.menuIdx = 3
				} else {
					t.loadingMsg = fmt.Sprintf("Connecting to %s...", notebookMenu[t.subIdx])
					t.screen = ScreenLoading
				}
			case "ESC", "q":
				t.screen = ScreenHome
				t.menuIdx = 3
			}

		case ScreenNodeDetail:
			switch key {
			case "ESC", "q":
				t.screen = ScreenConnectors
			}

		case ScreenLoading:
			switch key {
			case "ESC", "q":
				t.screen = ScreenHome
				t.menuIdx = 0
			default:
				// Auto-return after 1.5s
				t.screen = ScreenHome
			}

		case ScreenSupport:
			switch key {
			case "ENTER":
				t.openEmail()
			case "ESC", "q":
				t.screen = ScreenHome
				t.menuIdx = 0
			}
		}
	}
}

func (t *TUI) openWebUI() {
	url := t.cfg.BaseURL()
	switch runtime.GOOS {
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		exec.Command("open", url).Start()
	default:
		exec.Command("xdg-open", url).Start()
	}
}

func (t *TUI) openEmail() {
	// Try to open mailto
	mailto := "mailto:support@omegavps.dev"
	switch runtime.GOOS {
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", mailto).Start()
	case "darwin":
		exec.Command("open", mailto).Start()
	default:
		exec.Command("xdg-open", mailto).Start()
	}
}

func (t *TUI) fetchNodes() {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(t.cfg.BaseURL() + "/api/nodes")
	if err != nil {
		t.errorMsg = fmt.Sprintf("Cannot connect: %v", err)
		return
	}
	defer resp.Body.Close()

	// Read and discard body to a temp decoder
	var nodes []NodeInfo
	if err := json.NewDecoder(resp.Body).Decode(&nodes); err != nil {
		t.errorMsg = fmt.Sprintf("API error: %v", err)
		return
	}
	t.nodes = nodes
	t.errorMsg = ""

	alive := 0
	for _, n := range nodes {
		if n.Status == "ALIVE" {
			alive++
		}
	}
	t.statusLine = fmt.Sprintf("Connected — %d/%d nodes alive", alive, len(nodes))
}

// ═══════════════════════════════════════════════════════════════
// RENDERER
// ═══════════════════════════════════════════════════════════════

func (t *TUI) render() {
	w, h := termSize()
	var out strings.Builder
	out.WriteString(ANSI_CLEAR)

	switch t.screen {
	case ScreenHome:
		t.renderHome(&out, w, h)
	case ScreenConnectors:
		t.renderConnectors(&out, w, h)
	case ScreenNotebooks:
		t.renderNotebooks(&out, w, h)
	case ScreenNodeDetail:
		t.renderNodeDetail(&out, w, h)
	case ScreenLoading:
		t.renderLoading(&out, w, h)
	case ScreenSupport:
		t.renderSupport(&out, w, h)
	}

	fmt.Print(out.String())
}

func (t *TUI) renderHome(out *strings.Builder, w, h int) {
	// Render robot art
	logoLines := strings.Split(logoArt, "\n")
	bodyLines := strings.Split(bodyArt, "\n")
	titleLines := strings.Split(titleText, "\n")

	allArt := append(logoLines, bodyLines...)
	allArt = append(allArt, titleLines...)

	currentRow := 1
	for _, line := range allArt {
		if line == "" || strings.TrimSpace(line) == "" {
			currentRow++
			continue
		}
		// Pad to center
		display := strings.ReplaceAll(line, "░", " ")
		display = strings.ReplaceAll(display, "█", string([]byte{219}))
		display = strings.ReplaceAll(display, "▓", string([]byte{178}))
		display = strings.ReplaceAll(display, "▒", string([]byte{177}))

		padding := (w - len(line)) / 2
		if padding < 0 {
			padding = 0
		}
		out.WriteString(ansiPos(currentRow, 1))
		out.WriteString(strings.Repeat(" ", padding))
		out.WriteString(ANSI_BOLD)
		out.WriteString(display)
		out.WriteString(ANSI_RESET)
		currentRow++
	}

	// Menu
	menuStart := currentRow + 1
	for i, item := range homeMenu {
		row := menuStart + i
		padding := (w - 25) / 2
		if padding < 0 {
			padding = 0
		}
		out.WriteString(ansiPos(row, 1))
		out.WriteString(strings.Repeat(" ", padding))

		if t.menuIdx == i {
			out.WriteString("▶ ")
			out.WriteString(ANSI_BOLD)
			out.WriteString(item)
			out.WriteString(ANSI_RESET)
		} else {
			out.WriteString("  ")
			out.WriteString(item)
		}
	}

	// Footer
	statusRow := h - 1
	if statusRow > menuStart+len(homeMenu)+2 {
		out.WriteString(ansiPos(statusRow, 1))
		out.WriteString(strings.Repeat("─", w))
		infoRow := statusRow + 1
		if infoRow <= h {
			out.WriteString(ansiPos(infoRow, 1))
			if t.statusLine != "" {
				out.WriteString("  " + t.statusLine)
			}
			if t.errorMsg != "" {
				out.WriteString("  ⚠ " + t.errorMsg)
			}
			if t.statusLine == "" && t.errorMsg == "" {
				out.WriteString("  ↑↓ Navigate  ·  Enter Select  ·  q Quit")
			}
		}
	}
}

func (t *TUI) renderConnectors(out *strings.Builder, w, h int) {
	header := "  CONNECTORS"
	pad := (w - len(header)) / 2

	out.WriteString(ansiPos(2, 1))
	out.WriteString(strings.Repeat(" ", pad))
	out.WriteString(ANSI_BOLD)
	out.WriteString(header)
	out.WriteString(ANSI_RESET)

	renderCount := 0
	for _, n := range t.nodes {
		if strings.EqualFold(n.Group, "render") {
			renderCount++
		}
	}
	sshCount := 0
	for _, n := range t.nodes {
		if strings.EqualFold(n.Group, "ssh") {
			sshCount++
		}
	}
	smallCount := 0
	for _, n := range t.nodes {
		if strings.EqualFold(n.Group, "small") || strings.EqualFold(n.Group, "default") {
			smallCount++
		}
	}
	largeCount := 0
	for _, n := range t.nodes {
		if strings.EqualFold(n.Group, "large") {
			largeCount++
		}
	}
	notebookCount := 0
	for _, n := range t.nodes {
		if strings.EqualFold(n.Group, "notebook") {
			notebookCount++
		}
	}

	counts := []int{renderCount, sshCount, smallCount, largeCount, notebookCount}
	maxSlots := []int{20, 10, 10, 5, 0}

	menuStart := 5
	for i, label := range connectorMenu {
		row := menuStart + i
		pad := (w - 30) / 2
		if pad < 0 {
			pad = 0
		}
		out.WriteString(ansiPos(row, 1))
		out.WriteString(strings.Repeat(" ", pad))

		selected := t.subIdx == i
		if selected {
			out.WriteString("▶ ")
		} else {
			out.WriteString("  ")
		}

		if selected {
			out.WriteString(ANSI_BOLD)
		}
		if i < len(counts) {
			out.WriteString(fmt.Sprintf("%-18s (%d/%d)", label, counts[i], maxSlots[i]))
		} else {
			out.WriteString(fmt.Sprintf("%-18s", label))
		}
		if selected {
			out.WriteString(ANSI_RESET)
		}
	}

	out.WriteString(ansiPos(menuStart+len(connectorMenu)+2, 1))
	out.WriteString(fmt.Sprintf("  Total: %d nodes  ·  ↑↓ Navigate  ·  ESC Back", len(t.nodes)))
}

func (t *TUI) renderNotebooks(out *strings.Builder, w, h int) {
	header := "  NOTEBOOKS"
	pad := (w - len(header)) / 2

	out.WriteString(ansiPos(2, 1))
	out.WriteString(strings.Repeat(" ", pad))
	out.WriteString(ANSI_BOLD)
	out.WriteString(header)
	out.WriteString(ANSI_RESET)

	menuStart := 5
	for i, label := range notebookMenu {
		row := menuStart + i
		pad := (w - 25) / 2
		if pad < 0 {
			pad = 0
		}
		out.WriteString(ansiPos(row, 1))
		out.WriteString(strings.Repeat(" ", pad))

		selected := t.subIdx == i
		if selected {
			out.WriteString("▶ ")
		} else {
			out.WriteString("  ")
		}
		if selected {
			out.WriteString(ANSI_BOLD)
		}
		out.WriteString(label)
		if selected {
			out.WriteString(ANSI_RESET)
		}
	}
}

func (t *TUI) renderNodeDetail(out *strings.Builder, w, h int) {
	header := "  CONNECTED NODES"
	pad := (w - len(header)) / 2

	out.WriteString(ansiPos(2, 1))
	out.WriteString(strings.Repeat(" ", pad))
	out.WriteString(ANSI_BOLD)
	out.WriteString(header)
	out.WriteString(ANSI_RESET)

	// Column headers
	out.WriteString(ansiPos(5, 1))
	out.WriteString(fmt.Sprintf("  %-24s %-8s %-10s %-8s %s", "NODE", "STATUS", "PLATFORM", "CPU", "RAM"))
	out.WriteString("\n")
	out.WriteString(ansiPos(6, 1))
	out.WriteString("  " + strings.Repeat("─", 65))

	for i, node := range t.nodes {
		row := 7 + i
		if row > h-3 {
			break
		}
		statusIcon := "○"
		statusStr := "OFF"
		if node.Status == "ALIVE" {
			statusIcon = "●"
			statusStr = "ALIVE"
		}
		out.WriteString(ansiPos(row, 1))
		out.WriteString(fmt.Sprintf("  %s %-22s %-8s %-10s %-6s %.0f MB",
			statusIcon, node.ID, statusStr, node.Platform,
			fmt.Sprintf("%.1f%%", node.CPUUsage), node.RAMUsage))
	}

	footerRow := h - 2
	out.WriteString(ansiPos(footerRow, 1))
	out.WriteString("  " + strings.Repeat("─", 65))
	out.WriteString("\n")
	out.WriteString(ansiPos(footerRow+1, 1))
	out.WriteString(fmt.Sprintf("  %d nodes total  ·  ESC Back", len(t.nodes)))
}

func (t *TUI) renderLoading(out *strings.Builder, w, h int) {
	msg := t.loadingMsg
	if msg == "" {
		msg = "Connecting..."
	}
	pad := (w - len(msg)) / 2
	row := h / 2

	out.WriteString(ansiPos(row, 1))
	out.WriteString(strings.Repeat(" ", pad))
	out.WriteString(msg)

	// Simple spinner
	idx := time.Now().UnixMilli() / 200 % 4
	spinner := []string{"◐", "◓", "◑", "◒"}
	out.WriteString(" " + ANSI_BOLD + spinner[idx] + ANSI_RESET)
}

func (t *TUI) renderSupport(out *strings.Builder, w, h int) {
	header := "  SUPPORT"
	pad := (w - len(header)) / 2

	out.WriteString(ansiPos(3, 1))
	out.WriteString(strings.Repeat(" ", pad))
	out.WriteString(ANSI_BOLD)
	out.WriteString(header)
	out.WriteString(ANSI_RESET)

	lines := []string{
		"",
		"  OmegaVPS v" + Version,
		"  Distributed Compute Mesh",
		"",
		"  ▶ Press ENTER to open email: support@omegavps.dev",
		"",
		"  GitHub: github.com/UNKNOWN052409/vps-manager-",
		"",
	}

	for i, line := range lines {
		row := 6 + i
		pad := (w - 42) / 2
		if pad < 0 {
			pad = 0
		}
		out.WriteString(ansiPos(row, 1))
		out.WriteString(strings.Repeat(" ", pad))
		out.WriteString(line)
	}

	footerRow := h - 2
	out.WriteString(ansiPos(footerRow, 1))
	out.WriteString("  ENTER Email  ·  ESC Back")
}

// ── TUI Entry ──

func runTUI(cfg Config) {
	tui := NewTUI(cfg)
	tui.Run()
}
