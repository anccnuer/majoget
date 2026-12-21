package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type overlayKind int

const (
	overlayNone overlayKind = iota
	overlayInput
	overlayConfirm
	overlayChoice
	overlayDetail
	overlayDownload
)

type overlay struct {
	kind        overlayKind
	id          string
	title       string
	lines       []string
	label       string
	input       textinput.Model
	errorText   string
	choices     []string
	values      []string
	cursor      int
	scroll      int
	payload     string
	taskID      int64
	pendingQuit bool
}

func newInputModel(initial string, password bool) textinput.Model {
	input := textinput.New()
	input.Prompt = ""
	input.CharLimit = 0
	input.SetValue(initial)
	input.CursorEnd()
	if password {
		input.EchoMode = textinput.EchoPassword
	}
	input.Focus()
	return input
}

func (a *App) openInputOverlay(id, title, label, initial string, password bool) {
	a.overlay = &overlay{kind: overlayInput, id: id, title: title, label: label, input: newInputModel(initial, password)}
}

func (a *App) openConfirmOverlay(id, title string, lines []string, payload string, taskID int64, pendingQuit bool) {
	a.overlay = &overlay{kind: overlayConfirm, id: id, title: title, lines: lines, payload: payload, taskID: taskID, pendingQuit: pendingQuit}
}

func (a *App) openChoiceOverlay(id, title string, lines []string, choices, values []string, cursor int, pendingQuit bool) {
	if cursor < 0 || cursor >= len(choices) {
		cursor = 0
	}
	a.overlay = &overlay{kind: overlayChoice, id: id, title: title, lines: lines, choices: choices, values: values, cursor: cursor, pendingQuit: pendingQuit}
}

func (a *App) openDetailOverlay(id, title string, lines []string) {
	a.overlay = &overlay{kind: overlayDetail, id: id, title: title, lines: lines}
}

func (a *App) closeOverlay() {
	a.overlay = nil
}

func (a *App) updateOverlay(msg tea.KeyMsg) tea.Cmd {
	o := a.overlay
	if o == nil {
		return nil
	}
	switch o.kind {
	case overlayInput:
		switch msg.Type {
		case tea.KeyEsc:
			a.closeOverlay()
		case tea.KeyEnter:
			return a.submitOverlayInput(o, o.input.Value())
		default:
			var cmd tea.Cmd
			o.input, cmd = o.input.Update(msg)
			return cmd
		}
	case overlayConfirm:
		switch msg.String() {
		case "enter":
			return a.resolveConfirm(o)
		case "esc":
			a.closeOverlay()
		}
	case overlayChoice:
		switch msg.String() {
		case "up", "k":
			if o.cursor > 0 {
				o.cursor--
			}
		case "down", "j":
			if o.cursor < len(o.choices)-1 {
				o.cursor++
			}
		case "home":
			o.cursor = 0
		case "end":
			o.cursor = len(o.choices) - 1
		case "enter":
			if len(o.choices) > 0 {
				return a.chooseOverlay(o, o.cursor)
			}
		case "esc":
			return a.cancelChoiceOverlay(o)
		}
	case overlayDetail:
		switch msg.String() {
		case "up", "k":
			if o.scroll > 0 {
				o.scroll--
			}
		case "down", "j":
			o.scroll++
		case "pgup":
			o.scroll -= 8
		case "pgdown":
			o.scroll += 8
		case "home":
			o.scroll = 0
		case "end":
			o.scroll = len(o.lines)
		case "esc", "enter":
			a.closeOverlay()
		}
	case overlayDownload:
		return a.updateDownloadOverlay(msg)
	}
	return nil
}

func (a *App) overlayHints(width int) string {
	o := a.overlay
	if o == nil {
		return ""
	}
	switch o.kind {
	case overlayInput:
		return "Enter 确认   Esc 取消   ←→ 光标   Ctrl+U 清空"
	case overlayConfirm:
		return "Enter 确认   Esc 取消"
	case overlayChoice:
		return "↑↓ 选择   Enter 确认   Esc 取消"
	case overlayDetail:
		return "↑↓ / PgUp / PgDn 滚动   Esc 关闭"
	case overlayDownload:
		return "Tab / ←→ 选项   Space 勾选   Enter 开始下载   Esc 返回"
	}
	return ""
}

// overlayRows is the usable content height inside a bordered dialog.
func (a *App) overlayRows() int {
	rows := a.bodyHeight() - 2 // box border top and bottom
	if rows < 3 {
		rows = 3
	}
	return rows
}

func (a *App) viewOverlay() []string {
	o := a.overlay
	bodyHeight := a.bodyHeight()
	if o == nil {
		return make([]string, bodyHeight)
	}
	width := a.width - 4
	if width > 90 {
		width = 90
	}
	if width < 30 {
		width = 30
	}
	inner := width - 4 // border (2) + horizontal padding (2)
	if inner < 10 {
		inner = 10
	}
	maxRows := a.overlayRows()

	var content []string
	switch o.kind {
	case overlayInput:
		o.input.Width = inner - 1
		content = append(content, styleHead.Render(truncate(o.title, inner)), "")
		content = append(content, styleLabel.Render(truncate(o.label, inner)))
		content = append(content, o.input.View())
		if o.errorText != "" {
			content = append(content, "")
			for _, line := range wrapPrefixed("! ", o.errorText, inner) {
				content = append(content, styleErr.Render(line))
			}
		}
		content = append(content, "", styleDim.Render("Enter 确认，Esc 取消；取消不会修改当前内容。"))
	case overlayConfirm:
		content = append(content, styleHead.Render(truncate(o.title, inner)), "")
		for _, line := range wrapPlain(strings.Join(o.lines, "\n"), inner) {
			content = append(content, line)
		}
	case overlayChoice:
		content = append(content, styleHead.Render(truncate(o.title, inner)))
		for _, line := range wrapPlain(strings.Join(o.lines, "\n"), inner) {
			content = append(content, line)
		}
		if len(o.lines) > 0 {
			content = append(content, "")
		}
		titleRows := len(content)
		visibleChoices := maxRows - titleRows
		if visibleChoices < 1 {
			visibleChoices = 1
		}
		start, end := window(len(o.choices), o.cursor, visibleChoices)
		for i := start; i < end; i++ {
			prefix := "  "
			line := o.choices[i]
			if i == o.cursor {
				prefix = "› "
				line = styleSelected.Render(truncate(prefix+line, inner))
			} else {
				line = "  " + truncate(line, inner-2)
			}
			content = append(content, line)
		}
		if start > 0 || end < len(o.choices) {
			content = append(content, styleDim.Render(truncate("… 还有更多选项，↑↓ 查看", inner)))
		}
	case overlayDetail:
		content = append(content, styleHead.Render(truncate(o.title, inner)), "")
		var wrapped []string
		for _, raw := range o.lines {
			wrapped = append(wrapped, wrapPlain(raw, inner)...)
		}
		if len(wrapped) == 0 {
			wrapped = []string{styleDim.Render("没有可显示的内容")}
		}
		bodyRows := maxRows - 2
		if len(wrapped) > bodyRows && bodyRows > 1 {
			bodyRows-- // reserve one row for the scroll indicator
		}
		if bodyRows < 1 {
			bodyRows = 1
		}
		if o.scroll > len(wrapped)-bodyRows {
			o.scroll = len(wrapped) - bodyRows
		}
		if o.scroll < 0 {
			o.scroll = 0
		}
		end := o.scroll + bodyRows
		if end > len(wrapped) {
			end = len(wrapped)
		}
		content = append(content, wrapped[o.scroll:end]...)
		if len(wrapped) > bodyRows {
			pos := fmt.Sprintf("… 第 %d-%d 行 / 共 %d 行，PgUp/PgDn 滚动", o.scroll+1, end, len(wrapped))
			content = append(content, styleDim.Render(truncate(pos, inner)))
		}
	case overlayDownload:
		content = append(content, a.find.sheetLines(inner)...)
	}
	if len(content) > maxRows {
		content = content[:maxRows]
	}
	box := styleBox.Render(strings.Join(content, "\n"))
	lines := strings.Split(box, "\n")
	return clipLines(lines, a.maxWidth()-1, bodyHeight)
}
