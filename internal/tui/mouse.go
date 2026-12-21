package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// hitKind identifies what a rendered rectangle does when clicked. Views record
// one rectangle per clickable element while they render; the next mouse event
// is resolved against that list. Rows are "select on first click, activate on
// the second click", so no double-click timing is needed.
type hitKind int

const (
	hitNav hitKind = iota
	hitFindBook
	hitChapter
	hitChapterToggle
	hitTask
	hitSource
	hitSetting
	hitButton
	hitSheetOption
	hitChoice
	hitDialogConfirm
	hitDialogCancel
	hitMoreRow
	hitCopyPath
)

type hitTarget struct {
	kind  hitKind
	index int
	id    int64
	// key carries the row identity for lists (book key, source URL) or the
	// shortcut dispatched by a button.
	key string
}

type hitRect struct {
	x, y, w int
	target  hitTarget
}

// barButton is one clickable shortcut button. It always shows the same key the
// keyboard uses, so the mouse and keyboard stay discoverable and equivalent.
type barButton struct {
	label   string
	hint    string // shortcut shown inside the brackets, e.g. "Enter"
	action  string // key synthesised on click, e.g. "enter"
	primary bool
}

func (a *App) resetHits() {
	a.hits = a.hits[:0]
	a.pendingHits = a.pendingHits[:0]
}

// markHit records a rectangle relative to the block currently being rendered
// (a page body or a dialog's content area).
func (a *App) markHit(x, y, width int, target hitTarget) {
	if width < 1 || x < 0 || y < 0 {
		return
	}
	a.pendingHits = append(a.pendingHits, hitRect{x: x, y: y, w: width, target: target})
}

// markHitAbs records a rectangle already in screen coordinates; the header uses
// it because it is rendered above the body origin.
func (a *App) markHitAbs(x, y, width int, target hitTarget) {
	if width < 1 || x < 0 || y < 0 {
		return
	}
	a.hits = append(a.hits, hitRect{x: x, y: y, w: width, target: target})
}

// finishHits translates everything recorded during this frame and publishes it
// as the clickable map.
func (a *App) finishHits(baseX, baseY int) {
	for _, r := range a.pendingHits {
		a.hits = append(a.hits, hitRect{x: r.x + baseX, y: r.y + baseY, w: r.w, target: r.target})
	}
	a.pendingHits = a.pendingHits[:0]
}

func (a *App) hitAt(x, y int) (hitTarget, bool) {
	// Later rectangles win: they are drawn on top of earlier ones.
	for i := len(a.hits) - 1; i >= 0; i-- {
		r := a.hits[i]
		if y >= r.y && y < r.y+1 && x >= r.x && x < r.x+r.w {
			return r.target, true
		}
	}
	return hitTarget{}, false
}

// renderBar draws a row of clickable shortcut buttons and records their
// rectangles. Buttons that do not fit are dropped, so the bar never wraps.
func (a *App) renderBar(buttons []barButton, row, width int) string {
	var out strings.Builder
	x := 0
	dropped := false
	for _, button := range buttons {
		if button.action == "" {
			continue
		}
		text := button.label
		if button.hint != "" {
			text = button.hint + " " + button.label
		}
		cell := "[" + text + "]"
		w := displayWidth(cell)
		separator := ""
		if out.Len() > 0 {
			separator = " "
		}
		if x+displayWidth(separator)+w > width {
			dropped = true
			continue
		}
		if separator != "" {
			out.WriteString(separator)
			x++
		}
		style := styleBtn
		if button.primary {
			style = styleBtnPrimary
		}
		out.WriteString(style.Render(cell))
		a.markHit(x, row, w, hitTarget{kind: hitButton, key: button.action})
		x += w
	}
	if dropped && x+1 <= width {
		out.WriteString(" ")
		x++
		out.WriteString(styleDim.Render("…"))
		a.markHit(x, row, 1, hitTarget{kind: hitButton, key: "?"})
	}
	return out.String()
}

func (a *App) handleMouse(msg tea.MouseMsg) tea.Cmd {
	event := tea.MouseEvent(msg)
	switch event.Button {
	case tea.MouseButtonWheelUp:
		return a.wheel(-1)
	case tea.MouseButtonWheelDown:
		return a.wheel(1)
	}
	if event.Action != tea.MouseActionPress {
		return nil
	}
	if event.Button == tea.MouseButtonRight {
		// Right click is a universal "back": it follows the same priority as
		// Esc, so it closes dialogs and leaves sub pages but never discards
		// typed input.
		if a.overlay != nil && a.overlay.kind == overlayInput {
			return nil
		}
		_, cmd := a.handleKey(syntheticKey("esc"))
		return cmd
	}
	if event.Button != tea.MouseButtonLeft {
		return nil
	}
	target, ok := a.hitAt(event.X, event.Y)
	if !ok {
		// A click outside a dialog behaves like Esc: it dismisses passive
		// dialogs without ever discarding typed input.
		if a.overlay != nil {
			switch a.overlay.kind {
			case overlayConfirm, overlayChoice, overlayDetail:
				a.closeOverlay()
			}
		}
		return nil
	}
	return a.applyHit(target)
}

func (a *App) wheel(delta int) tea.Cmd {
	if a.overlay != nil {
		o := a.overlay
		switch o.kind {
		case overlayDetail:
			o.scroll += delta * 3
			if o.scroll < 0 {
				o.scroll = 0
			}
		case overlayChoice:
			o.moveChoice(delta)
		case overlayDownload:
			if draft := a.currentDraft(); draft != nil && draft.Sheet != nil {
				draft.Sheet.moveCursor(delta)
				draft.Sheet.Err = ""
			}
		}
		return nil
	}
	step := delta * 3
	switch a.section {
	case secFind:
		f := &a.find
		if draft := a.currentDraft(); draft != nil {
			draft.Cursor += step
			if draft.Cursor < 0 {
				draft.Cursor = 0
			}
			if draft.Cursor > len(draft.Chapters)-1 {
				draft.Cursor = len(draft.Chapters) - 1
			}
			if draft.Cursor < 0 {
				draft.Cursor = 0
			}
			return nil
		}
		f.moveSelection(f.resultRows(), step)
	case secDownloads:
		visible := a.downloads.visibleTasks(a.tasks)
		a.downloads.selectedID = moveTaskSelection(visible, a.downloads.selectedID, step)
	case secSources:
		if a.catalog == nil || len(a.catalog.Entries) == 0 {
			return nil
		}
		visible := a.sources.filteredSourceIndices(a)
		if len(visible) == 0 {
			return nil
		}
		pos := 0
		for i, entryIdx := range visible {
			if a.catalog.Entries[entryIdx].Source.BookSourceURL == a.sources.selectedURL {
				pos = i
				break
			}
		}
		pos += step
		if pos < 0 {
			pos = 0
		}
		if pos > len(visible)-1 {
			pos = len(visible) - 1
		}
		a.sources.selectedURL = a.catalog.Entries[visible[pos]].Source.BookSourceURL
	case secSettings:
		a.settings.cursor += delta
		if a.settings.cursor < 0 {
			a.settings.cursor = 0
		}
		if a.settings.cursor > len(settingFields)-1 {
			a.settings.cursor = len(settingFields) - 1
		}
	}
	return nil
}

// applyHit implements "click selects, click again activates" for list rows.
// Buttons, options and tabs act immediately.
func (a *App) applyHit(target hitTarget) tea.Cmd {
	switch target.kind {
	case hitNav, hitButton, hitChoice, hitSheetOption, hitChapterToggle, hitDialogConfirm, hitDialogCancel, hitMoreRow, hitCopyPath:
		return a.runHit(target)
	case hitFindBook, hitTask, hitSource, hitSetting:
		if a.rowSelected(target) {
			return a.runHit(target)
		}
		return a.selectRow(target)
	case hitChapter:
		return a.selectRow(target)
	}
	return nil
}

func (a *App) rowSelected(target hitTarget) bool {
	switch target.kind {
	case hitFindBook:
		return a.find.selectedKey != "" && a.find.selectedKey == target.key
	case hitTask:
		return a.downloads.selectedID == target.id
	case hitSource:
		return a.sources.selectedURL != "" && a.sources.selectedURL == target.key
	case hitSetting:
		return a.settings.cursor == target.index
	}
	return false
}

func (a *App) selectRow(target hitTarget) tea.Cmd {
	switch target.kind {
	case hitFindBook:
		a.find.selectedKey = target.key
	case hitTask:
		a.downloads.selectedID = target.id
	case hitSource:
		a.sources.selectedURL = target.key
	case hitSetting:
		a.settings.cursor = target.index
	case hitChapter, hitChapterToggle:
		if draft := a.currentDraft(); draft != nil && target.index >= 0 && target.index < len(draft.Chapters) {
			draft.Cursor = target.index
		}
	}
	return nil
}

func (a *App) runHit(target hitTarget) tea.Cmd {
	switch target.kind {
	case hitNav:
		a.switchSection(sectionID(target.index))
		return nil
	case hitButton:
		return a.pressSectionKey(target.key)
	case hitChoice:
		return a.chooseOverlay(a.overlay, target.index)
	case hitDialogConfirm:
		if a.overlay == nil {
			return nil
		}
		switch a.overlay.kind {
		case overlayChoice:
			return a.chooseOverlay(a.overlay, a.overlay.cursor)
		case overlayDownload:
			return a.confirmDownloadSheet()
		}
		return a.resolveConfirm(a.overlay)
	case hitDialogCancel:
		if a.overlay == nil {
			return nil
		}
		if a.overlay.kind == overlayChoice {
			return a.cancelChoiceOverlay(a.overlay)
		}
		a.closeOverlay()
		return nil
	case hitCopyPath:
		a.copyValue("路径", target.key)
		return nil
	case hitMoreRow:
		if len(a.find.visibleEntries()) > bookPreviewLimit {
			a.find.expanded = !a.find.expanded
			a.find.ensureSelection()
		}
		return nil
	case hitSheetOption:
		draft := a.currentDraft()
		if draft == nil || draft.Sheet == nil {
			a.closeOverlay()
			return nil
		}
		draft.Sheet.Cursor = target.index
		return a.updateDownloadOverlay(syntheticKey("space"))
	case hitChapterToggle:
		a.selectRow(target)
		return a.pressSectionKey("space")
	case hitFindBook:
		a.selectRow(target)
		return a.openSelectedBook()
	case hitTask:
		a.selectRow(target)
		return a.pressSectionKey("enter")
	case hitSource:
		a.selectRow(target)
		return a.pressSectionKey("enter")
	case hitSetting:
		a.selectRow(target)
		return a.pressSectionKey("enter")
	}
	return nil
}

// pressSectionKey runs a shortcut as if it had been typed on the focused page.
// It bypasses the global key router so a button click never lands in a text
// field that happens to be focused.
func (a *App) pressSectionKey(key string) tea.Cmd {
	switch key {
	case "1":
		a.switchSection(secFind)
		return nil
	case "2":
		a.switchSection(secDownloads)
		return nil
	case "3":
		a.switchSection(secSources)
		return nil
	case "4":
		a.switchSection(secSettings)
		return nil
	case "?":
		a.openHelpOverlay()
		return nil
	case "!":
		a.openNoticeLogOverlay()
		return nil
	case "search":
		if a.section == secFind {
			return a.startSearch()
		}
		return nil
	}
	msg := syntheticKey(key)
	switch a.section {
	case secFind:
		if a.find.currentBookKey != "" {
			return a.updateBook(msg)
		}
		return a.updateFindList(msg)
	case secDownloads:
		return a.updateDownloads(msg)
	case secSources:
		return a.updateSources(msg)
	case secSettings:
		return a.updateSettings(msg)
	}
	return nil
}

// syntheticKey builds the KeyMsg for a shortcut name used by the button bars.
func syntheticKey(key string) tea.KeyMsg {
	switch key {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "ctrle", "ctrl+e":
		return tea.KeyMsg{Type: tea.KeyCtrlE}
	case "ctrlf", "ctrl+f":
		return tea.KeyMsg{Type: tea.KeyCtrlF}
	case "ctrlr", "ctrl+r":
		return tea.KeyMsg{Type: tea.KeyCtrlR}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
}
