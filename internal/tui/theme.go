package tui

import (
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	minTerminalWidth  = 60
	minTerminalHeight = 18
)

var (
	styleTitle      lipgloss.Style
	styleNav        lipgloss.Style
	styleNavActive  lipgloss.Style
	styleFocusBar   lipgloss.Style
	styleFocusLabel lipgloss.Style
	styleSelected   lipgloss.Style
	styleDim        lipgloss.Style
	styleOK         lipgloss.Style
	styleWarn       lipgloss.Style
	styleErr        lipgloss.Style
	styleHead       lipgloss.Style
	styleFooter     lipgloss.Style
	styleLabel      lipgloss.Style
	styleBox        lipgloss.Style
	styleBadge      lipgloss.Style
	// Clickable shortcut buttons. They show the key that does the same thing,
	// so the mouse doubles as a legend for the keyboard.
	styleBtn        lipgloss.Style
	styleBtnPrimary lipgloss.Style
	styleHelp       lipgloss.Style
)

func init() {
	applyTheme(false)
}

// SetTheme selects the palette. "light" uses darker foreground colors that
// stay readable on white/light terminals; "dark" keeps the original palette;
// "auto" inspects COLORFGBG and otherwise defaults to dark.
func SetTheme(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "light":
		applyTheme(true)
	case "dark":
		applyTheme(false)
	case "", "auto":
		applyTheme(detectLightBackground())
	default:
		applyTheme(false)
	}
}

func detectLightBackground() bool {
	// Many terminals export COLORFGBG as "fg;bg" (or "fg;bold;bg").
	parts := strings.Split(os.Getenv("COLORFGBG"), ";")
	if len(parts) < 2 {
		return false
	}
	bg, err := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	if err != nil {
		return false
	}
	return bg >= 7
}

func applyTheme(light bool) {
	if light {
		styleTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("24")).Padding(0, 1)
		styleNav = lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Padding(0, 1)
		styleNavActive = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("25")).Padding(0, 1)
		styleFocusBar = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("24"))
		styleFocusLabel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("25"))
		styleSelected = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("25"))
		styleDim = lipgloss.NewStyle().Foreground(lipgloss.Color("242"))
		styleOK = lipgloss.NewStyle().Foreground(lipgloss.Color("28"))
		styleWarn = lipgloss.NewStyle().Foreground(lipgloss.Color("166"))
		styleErr = lipgloss.NewStyle().Foreground(lipgloss.Color("160"))
		styleHead = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("25"))
		styleFooter = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
		styleLabel = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
		styleBox = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("242")).Padding(0, 1)
		styleBadge = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("166"))
		styleBtn = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
		styleBtnPrimary = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("25"))
		styleHelp = lipgloss.NewStyle().Foreground(lipgloss.Color("242"))
		return
	}
	styleTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("24")).Padding(0, 1)
	styleNav = lipgloss.NewStyle().Foreground(lipgloss.Color("250")).Padding(0, 1)
	styleNavActive = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("117")).Padding(0, 1)
	styleFocusBar = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("229")).Background(lipgloss.Color("24"))
	styleFocusLabel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("117"))
	styleSelected = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("229")).Background(lipgloss.Color("25"))
	styleDim = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	styleOK = lipgloss.NewStyle().Foreground(lipgloss.Color("78"))
	styleWarn = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	styleErr = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	styleHead = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("117"))
	styleFooter = lipgloss.NewStyle().Foreground(lipgloss.Color("248"))
	styleLabel = lipgloss.NewStyle().Foreground(lipgloss.Color("250"))
	styleBox = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("244")).Padding(0, 1)
	styleBadge = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	styleBtn = lipgloss.NewStyle().Foreground(lipgloss.Color("252"))
	styleBtnPrimary = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("117"))
	styleHelp = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
}

// rowPrefix marks the cursor independently of background color so selected
// rows remain visible with NO_COLOR or monochrome terminals.
func rowPrefix(selected bool) string {
	if selected {
		return "› "
	}
	return "  "
}

func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

func displayWidth(s string) int {
	return ansi.StringWidth(s)
}

// fillSelected pads a plain or already styled line to width and highlights the
// selected row. It is only used for list rows without nested background styles.
func fillSelected(s string, selected bool, width int) string {
	s = truncate(s, width)
	if !selected {
		return s
	}
	pad := width - displayWidth(s)
	if pad < 0 {
		pad = 0
	}
	return styleSelected.Render(s + strings.Repeat(" ", pad))
}

func padRight(s string, width int) string {
	s = truncate(s, width)
	if pad := width - displayWidth(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}

func window(total, cursor, height int) (start, end int) {
	if height < 1 {
		height = 1
	}
	if total <= height {
		return 0, total
	}
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= total {
		cursor = total - 1
	}
	start = cursor - height/2
	if start < 0 {
		start = 0
	}
	end = start + height
	if end > total {
		end = total
		start = end - height
	}
	return start, end
}

// wrapPlain wraps plain text (without ANSI styling) to a display width. It is
// used for error messages inside dialogs and detail views.
func wrapPlain(text string, width int) []string {
	if width < 1 {
		return []string{text}
	}
	var out []string
	for _, paragraph := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		paragraph = strings.TrimRight(paragraph, " \t")
		if paragraph == "" {
			out = append(out, "")
			continue
		}
		line := ""
		lineWidth := 0
		for _, r := range paragraph {
			rw := displayWidth(string(r))
			if lineWidth+rw > width && line != "" {
				out = append(out, line)
				line = ""
				lineWidth = 0
			}
			line += string(r)
			lineWidth += rw
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func wrapPrefixed(prefix, text string, width int) []string {
	prefixWidth := displayWidth(prefix)
	if width-prefixWidth < 8 {
		prefixWidth = 0
	}
	lines := wrapPlain(text, width-prefixWidth)
	if len(lines) == 0 {
		return []string{prefix}
	}
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if i == 0 {
			out = append(out, prefix+line)
		} else {
			out = append(out, strings.Repeat(" ", prefixWidth)+line)
		}
	}
	return out
}

// clipLines normalizes a block to exactly height lines and at most width cells
// per line, so footers never get pushed off-screen by oversized content.
func clipLines(lines []string, width, height int) []string {
	if height < 0 {
		height = 0
	}
	out := make([]string, 0, height)
	for i := 0; i < height; i++ {
		if i < len(lines) {
			out = append(out, truncate(lines[i], width))
		} else {
			out = append(out, "")
		}
	}
	return out
}

// fitHints picks the full or compact hint line for the available width. If even
// the compact line is too wide, leading action tokens are kept as long as they
// fit and a trailing help entry is never silently truncated away.
func fitHints(width int, full, compact string) string {
	if width < 1 {
		return ""
	}
	if displayWidth(full)+1 <= width {
		return full
	}
	if compact == "" {
		compact = full
	}
	if displayWidth(compact)+1 <= width {
		return compact
	}
	tokens := strings.Split(compact, "   ")
	help := ""
	if n := len(tokens); n > 0 && strings.Contains(tokens[n-1], "? 帮助") {
		help = tokens[n-1]
		tokens = tokens[:n-1]
	}
	if help == "" {
		return truncate(compact, width-1)
	}
	suffix := "   " + help
	result := ""
	for _, token := range tokens {
		if strings.TrimSpace(token) == "" {
			continue
		}
		candidate := token
		if result != "" {
			candidate = result + "   " + token
		}
		if displayWidth(candidate+suffix)+1 <= width {
			result = candidate
		} else {
			break
		}
	}
	if result == "" {
		return truncate(help, width-1)
	}
	return result + suffix
}

func valueOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
