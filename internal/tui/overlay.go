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

	// filter/filtering implement type-to-filter in choice and detail dialogs.
	filter    string
	filtering bool
	// confirmFocus selects the focused button in confirm dialogs (0 confirm,
	// 1 cancel). Destructive dialogs start on Cancel so Enter cannot delete by
	// accident.
	confirmFocus int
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

// openDangerConfirmOverlay opens a confirmation whose default focus is Cancel,
// so pressing Enter without looking does not delete or reset anything.
func (a *App) openDangerConfirmOverlay(id, title string, lines []string, payload string, taskID int64, pendingQuit bool) {
	a.openConfirmOverlay(id, title, lines, payload, taskID, pendingQuit)
	a.overlay.confirmFocus = 1
}

// visibleChoiceIndices returns choice indexes that match the current filter.
func (o *overlay) visibleChoiceIndices() []int {
	if o == nil {
		return nil
	}
	needle := strings.ToLower(strings.TrimSpace(o.filter))
	out := make([]int, 0, len(o.choices))
	for i, choice := range o.choices {
		if needle == "" || strings.Contains(strings.ToLower(choice), needle) {
			out = append(out, i)
		}
	}
	return out
}

func (o *overlay) ensureVisibleChoiceCursor() []int {
	visible := o.visibleChoiceIndices()
	if len(visible) == 0 {
		return visible
	}
	for _, idx := range visible {
		if idx == o.cursor {
			return visible
		}
	}
	o.cursor = visible[0]
	return visible
}

func (o *overlay) moveChoice(delta int) {
	visible := o.ensureVisibleChoiceCursor()
	if len(visible) == 0 {
		return
	}
	pos := 0
	for i, idx := range visible {
		if idx == o.cursor {
			pos = i
			break
		}
	}
	pos += delta
	if pos < 0 {
		pos = 0
	}
	if pos >= len(visible) {
		pos = len(visible) - 1
	}
	o.cursor = visible[pos]
}

func (o *overlay) setChoiceEdge(last bool) {
	visible := o.ensureVisibleChoiceCursor()
	if len(visible) == 0 {
		return
	}
	if last {
		o.cursor = visible[len(visible)-1]
	} else {
		o.cursor = visible[0]
	}
}

func (o *overlay) resetFilter() {
	o.filter = ""
	o.filtering = false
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
			// The download sheet temporarily opens an input dialog for its
			// output directory; Esc returns to the sheet instead of losing it.
			if strings.HasPrefix(o.id, "sheet:") {
				a.overlay = &overlay{kind: overlayDownload, id: "download"}
				return nil
			}
			a.closeOverlay()
		case tea.KeyEnter:
			return a.submitOverlayInput(o, o.input.Value())
		default:
			if msg.String() == "ctrl+u" {
				o.input.SetValue("")
				o.input.CursorStart()
				return nil
			}
			var cmd tea.Cmd
			o.input, cmd = o.input.Update(msg)
			return cmd
		}
	case overlayConfirm:
		switch msg.String() {
		case "tab", "shift+tab", "left", "right":
			o.confirmFocus = 1 - o.confirmFocus
		case "enter":
			if o.confirmFocus == 1 {
				a.closeOverlay()
				return nil
			}
			return a.resolveConfirm(o)
		case "esc":
			a.closeOverlay()
		}
	case overlayChoice:
		if o.handleFilterKey(msg) {
			if msg.String() == "enter" {
				if visible := o.ensureVisibleChoiceCursor(); len(visible) > 0 {
					return a.chooseOverlay(o, o.cursor)
				}
			}
			return nil
		}
		switch msg.String() {
		case "/":
			o.filtering = true
		case "up", "k":
			o.moveChoice(-1)
		case "down", "j":
			o.moveChoice(1)
		case "pgup":
			o.moveChoice(-8)
		case "pgdown":
			o.moveChoice(8)
		case "home":
			o.setChoiceEdge(false)
		case "end":
			o.setChoiceEdge(true)
		case "enter":
			if visible := o.ensureVisibleChoiceCursor(); len(visible) > 0 {
				return a.chooseOverlay(o, o.cursor)
			}
		case "esc":
			if o.filter != "" {
				o.resetFilter()
				return nil
			}
			return a.cancelChoiceOverlay(o)
		}
	case overlayDetail:
		if o.filtering {
			if o.handleFilterKey(msg) {
				return nil
			}
			// Allow scrolling while the filter text is being edited.
			switch msg.String() {
			case "up", "k":
				if o.scroll > 0 {
					o.scroll--
				}
			case "down", "j":
				o.scroll++
			}
			return nil
		}
		switch msg.String() {
		case "/":
			o.filtering = true
		case "y":
			a.copyValue("内容", strings.Join(o.lines, "\n"))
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
		case "esc":
			if o.filter != "" {
				o.resetFilter()
				o.scroll = 0
				return nil
			}
			a.closeOverlay()
		case "enter":
			a.closeOverlay()
		}
	case overlayDownload:
		return a.updateDownloadOverlay(msg)
	}
	return nil
}

// handleFilterKey consumes keys while filtering. It returns true when the key
// belonged to the filter editor so the caller should stop processing it.
func (o *overlay) handleFilterKey(msg tea.KeyMsg) bool {
	if !o.filtering {
		return false
	}
	switch msg.Type {
	case tea.KeyEsc:
		o.filter = ""
		o.filtering = false
		return true
	case tea.KeyEnter:
		o.filtering = false
		return true
	case tea.KeyBackspace:
		runes := []rune(o.filter)
		if len(runes) > 0 {
			runes = runes[:len(runes)-1]
		}
		o.filter = string(runes)
		if o.filter == "" {
			o.filtering = false
		}
		return true
	case tea.KeyRunes:
		if msg.Alt {
			return false
		}
		o.filter += string(msg.Runes)
		o.cursor = 0
		return true
	case tea.KeySpace:
		o.filter += " "
		return true
	}
	if msg.String() == "ctrl+u" {
		o.filter = ""
		o.filtering = false
		return true
	}
	if msg.String() == "up" {
		return false
	}
	if msg.String() == "down" {
		return false
	}
	// Consume other non-printable keys while editing the filter so they do
	// not scroll or activate the dialog behind it.
	return true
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
		if o.confirmFocus == 1 {
			return "Tab / ←→ 切换按钮   Enter 执行   当前: 取消   Esc 取消"
		}
		return "Tab / ←→ 切换按钮   Enter 确认   Esc 取消"
	case overlayChoice:
		if o.filtering {
			return "输入过滤词   Enter 确认   Esc 清除过滤"
		}
		return "↑↓ 选择   Enter 确认   / 过滤   Esc 取消"
	case overlayDetail:
		if o.filtering {
			return "输入过滤词   Enter 保留过滤   Esc 清除过滤"
		}
		return "↑↓ / PgUp / PgDn 滚动   / 过滤   y 复制   Esc 关闭"
	case overlayDownload:
		return "Tab / ←→ 选项   Space 勾选/编辑   Enter 开始下载   Esc 返回"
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

// dialogButton renders a clickable action inside a dialog.
type dialogButton struct {
	label   string
	hint    string
	kind    hitKind
	primary bool
}

// renderDialogButtons draws the button row of a dialog and records its hit
// zones. Coordinates are relative to the dialog content area.
func renderDialogButtons(a *App, buttons []dialogButton, row, width int) string {
	var out strings.Builder
	x := 0
	for _, button := range buttons {
		text := button.label
		if button.hint != "" {
			text = button.hint + " " + button.label
		}
		cell := "[" + text + "]"
		style := styleBtn
		if button.primary {
			style = styleBtnPrimary
			// Keep the focused button visible even when colors are stripped.
			cell = "›" + cell
		}
		w := displayWidth(cell)
		separator := ""
		if out.Len() > 0 {
			separator = "  "
		}
		if x+displayWidth(separator)+w > width {
			break
		}
		if separator != "" {
			out.WriteString(separator)
			x += displayWidth(separator)
		}
		out.WriteString(style.Render(cell))
		a.markHit(x, row, w, hitTarget{kind: button.kind})
		x += w
	}
	return out.String()
}

// viewOverlay renders the dialog box, centres it in the body area, and returns
// the body lines plus the origin of the dialog content so hit zones line up.
func (a *App) viewOverlay() ([]string, int, int) {
	o := a.overlay
	bodyHeight := a.bodyHeight()
	bodyWidth := a.maxWidth() - 1
	if o == nil {
		return make([]string, bodyHeight), 0, 1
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
		confirmPrimary := o.confirmFocus == 0
		content = append(content, "", renderDialogButtons(a, []dialogButton{
			{label: "确认", hint: "Enter", kind: hitDialogConfirm, primary: confirmPrimary},
			{label: "取消", hint: "Esc", kind: hitDialogCancel, primary: !confirmPrimary},
		}, len(content), inner))
	case overlayChoice:
		content = append(content, styleHead.Render(truncate(o.title, inner)))
		for _, line := range wrapPlain(strings.Join(o.lines, "\n"), inner) {
			content = append(content, line)
		}
		if len(o.lines) > 0 {
			content = append(content, "")
		}
		visible := o.ensureVisibleChoiceCursor()
		if o.filtering || o.filter != "" {
			cursorText := "_"
			if !o.filtering {
				cursorText = ""
			}
			filterLine := "过滤: " + o.filter + cursorText + fmt.Sprintf("  （匹配 %d/%d）", len(visible), len(o.choices))
			content = append(content, styleFocusLabel.Render(truncate(filterLine, inner)))
		}
		titleRows := len(content)
		visibleChoices := maxRows - titleRows - 1 // reserve the button row
		if visibleChoices < 1 {
			visibleChoices = 1
		}
		if len(visible) == 0 {
			content = append(content, styleWarn.Render(truncate("没有匹配的选项；按 Esc 清除过滤。", inner)))
		} else {
			cursorPos := 0
			for i, idx := range visible {
				if idx == o.cursor {
					cursorPos = i
					break
				}
			}
			start, end := window(len(visible), cursorPos, visibleChoices)
			for pos := start; pos < end; pos++ {
				i := visible[pos]
				prefix := "  "
				line := o.choices[i]
				if i == o.cursor {
					prefix = "› "
					line = styleSelected.Render(truncate(prefix+line, inner))
				} else {
					line = "  " + truncate(line, inner-2)
				}
				a.markHit(0, len(content), inner, hitTarget{kind: hitChoice, index: i})
				content = append(content, line)
			}
			if start > 0 || end < len(visible) {
				content = append(content, styleDim.Render(truncate("… 还有更多选项，↑↓ 滚动", inner)))
			}
		}
		content = append(content, "", renderDialogButtons(a, []dialogButton{
			{label: "确定", hint: "Enter", kind: hitDialogConfirm, primary: true},
			{label: "取消", hint: "Esc", kind: hitDialogCancel},
		}, len(content), inner))
	case overlayDetail:
		content = append(content, styleHead.Render(truncate(o.title, inner)))
		if o.filtering || o.filter != "" {
			cursorText := ""
			if o.filtering {
				cursorText = "_"
			}
			content = append(content, styleFocusLabel.Render(truncate("过滤: "+o.filter+cursorText, inner)))
		}
		content = append(content, "")
		var wrapped []string
		needle := strings.ToLower(strings.TrimSpace(o.filter))
		for _, raw := range o.lines {
			if needle != "" && !strings.Contains(strings.ToLower(raw), needle) {
				continue
			}
			wrapped = append(wrapped, wrapPlain(raw, inner)...)
		}
		if len(wrapped) == 0 {
			if needle != "" {
				wrapped = []string{styleWarn.Render("没有匹配过滤条件的内容；按 Esc 清除过滤。")}
			} else {
				wrapped = []string{styleDim.Render("没有可显示的内容")}
			}
		}
		bodyRows := maxRows - 2
		if o.filtering || o.filter != "" {
			bodyRows-- // reserve the filter line
		}
		if len(wrapped) > bodyRows && bodyRows > 1 {
			bodyRows-- // reserve one row for the scroll indicator
		}
		if bodyRows < 1 {
			bodyRows = 1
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
			pos := fmt.Sprintf("… 第 %d-%d 行 / 共 %d 行，滚轮或 PgUp/PgDn 滚动", o.scroll+1, end, len(wrapped))
			content = append(content, styleDim.Render(truncate(pos, inner)))
		}
	case overlayDownload:
		content = append(content, a.find.sheetLines(a, inner)...)
	}
	if len(content) > maxRows {
		content = content[:maxRows]
	}
	box := styleBox.Render(strings.Join(content, "\n"))
	boxLines := strings.Split(box, "\n")
	boxWidth := 0
	for _, line := range boxLines {
		if w := displayWidth(line); w > boxWidth {
			boxWidth = w
		}
	}
	offsetX := (bodyWidth - boxWidth) / 2
	if offsetX < 0 {
		offsetX = 0
	}
	offsetY := (bodyHeight - len(boxLines)) / 2
	if offsetY < 0 {
		offsetY = 0
	}
	lines := make([]string, 0, bodyHeight)
	for i := 0; i < bodyHeight; i++ {
		index := i - offsetY
		if index < 0 || index >= len(boxLines) {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, strings.Repeat(" ", offsetX)+boxLines[index])
	}
	// content row 0 sits below the top border; column 0 is inside the border
	// and the one-cell horizontal padding. The body itself starts at screen row
	// 1 (the header takes row 0), so vertical offsets carry that extra row.
	return lines, offsetX + 2, offsetY + 2
}
