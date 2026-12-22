package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"legado-tui/internal/retrypolicy"
	"legado-tui/internal/store"
)

type downloadsFilter int

const (
	downloadsFilterAll downloadsFilter = iota
	downloadsFilterActive
	downloadsFilterAttention
	downloadsFilterDone
)

type downloadsModel struct {
	selectedID int64
	filter     downloadsFilter
}

func (d *downloadsModel) init() { d.selectedID = 0 }

func (d *downloadsModel) filterLabel() string {
	switch d.filter {
	case downloadsFilterActive:
		return "进行中/排队"
	case downloadsFilterAttention:
		return "需要处理"
	case downloadsFilterDone:
		return "已完成"
	}
	return "全部"
}

func (d *downloadsModel) matchesFilter(task store.Task) bool {
	switch d.filter {
	case downloadsFilterActive:
		return task.Status == store.TaskQueued || task.Status == store.TaskRunning
	case downloadsFilterAttention:
		return task.Status == store.TaskPaused || task.Status == store.TaskFailed || task.Status == store.TaskCanceled
	case downloadsFilterDone:
		return task.Status == store.TaskDone
	}
	return true
}

func (d *downloadsModel) visibleTasks(tasks []store.Task) []store.Task {
	if d.filter == downloadsFilterAll {
		return tasks
	}
	out := make([]store.Task, 0, len(tasks))
	for _, task := range tasks {
		if d.matchesFilter(task) {
			out = append(out, task)
		}
	}
	return out
}

func (d *downloadsModel) cycleFilter() {
	d.filter = (d.filter + 1) % 4
}

// taskCurrentChapter returns the title of the chapter currently being fetched.
// The persisted activity is authoritative for running tasks; older tasks and
// idle states fall back to deriving it from chapter statuses.
func taskCurrentChapter(task store.Task) string {
	if task.Activity.Active() {
		return strings.TrimSpace(task.Activity.ChapterTitle)
	}
	for _, chapter := range task.Chapters {
		if chapter.Status == store.ChapterRunning {
			return valueOr(chapter.Title, fmt.Sprintf("#%d", chapter.Index+1))
		}
	}
	return ""
}

func taskCurrentRetry(task store.Task) string {
	if task.Activity.Active() {
		if task.Activity.Kind == store.ActivityRetrying {
			return task.Activity.Text
		}
		return ""
	}
	for _, chapter := range task.Chapters {
		if chapter.Status == store.ChapterRunning && strings.TrimSpace(chapter.Error) != "" {
			return chapter.Error
		}
	}
	return ""
}

// taskCurrentStatusText surfaces phases that have no current chapter title
// (source fallback, exporting, or the brief "chapter failed, moving on" note).
func taskCurrentStatusText(task store.Task) string {
	activity := task.Activity
	if strings.TrimSpace(activity.Text) == "" {
		return ""
	}
	switch activity.Kind {
	case store.ActivityFallback, store.ActivityExporting:
		return activity.Text
	case store.ActivityDownloading:
		if strings.TrimSpace(activity.ChapterTitle) == "" {
			return activity.Text
		}
	}
	return ""
}

func taskProgressDetail(progress store.TaskProgress) string {
	unfinished := progress.Pending + progress.Running
	return fmt.Sprintf("已处理 %d/%d 章（完成 %d · 失败 %d · 未完成 %d）",
		progress.Processed, progress.Total, progress.Done, progress.Failed, unfinished)
}

func chapterErrorDetails(chapter store.TaskChapter) string {
	var parts []string
	if chapter.Attempts > 0 {
		parts = append(parts, fmt.Sprintf("尝试 %d 次", chapter.Attempts))
	}
	if kind := strings.TrimSpace(chapter.ErrorKind); kind != "" {
		parts = append(parts, "类型："+retrypolicy.Kind(kind).Label())
	}
	if len(parts) == 0 {
		return ""
	}
	return "（" + strings.Join(parts, "，") + "）"
}

func taskElapsed(task store.Task) string {
	if task.CreatedAt.IsZero() {
		return ""
	}
	end := task.UpdatedAt
	if task.Status == store.TaskRunning || task.Status == store.TaskQueued || end.Before(task.CreatedAt) {
		end = time.Now()
	}
	if end.Before(task.CreatedAt) {
		return ""
	}
	return shortDuration(end.Sub(task.CreatedAt))
}

func (d *downloadsModel) selectTask(id int64) { d.selectedID = id }

type taskRow struct {
	header string
	task   store.Task
	isTask bool
}

func taskSection(status string) int {
	switch status {
	case store.TaskRunning, store.TaskQueued:
		return 0
	case store.TaskPaused, store.TaskFailed, store.TaskCanceled:
		return 1
	case store.TaskDone:
		return 2
	}
	return 1
}

func groupTaskRows(tasks []store.Task) []taskRow {
	sections := []string{"进行中 / 排队", "需要处理", "已完成"}
	var rows []taskRow
	for section := 0; section < 3; section++ {
		count := 0
		for _, task := range tasks {
			if taskSection(task.Status) == section {
				count++
			}
		}
		if count == 0 {
			continue
		}
		rows = append(rows, taskRow{header: fmt.Sprintf("%s（%d）", sections[section], count)})
		for _, task := range tasks {
			if taskSection(task.Status) == section {
				rows = append(rows, taskRow{task: task, isTask: true})
			}
		}
	}
	return rows
}

func (d *downloadsModel) sync(tasks []store.Task) {
	if len(tasks) == 0 {
		d.selectedID = 0
		return
	}
	for _, task := range tasks {
		if task.ID == d.selectedID {
			return
		}
	}
	rows := groupTaskRows(tasks)
	for _, row := range rows {
		if row.isTask {
			d.selectedID = row.task.ID
			return
		}
	}
	d.selectedID = 0
}

func (d *downloadsModel) selected(tasks []store.Task) (store.Task, bool) {
	for _, task := range tasks {
		if task.ID == d.selectedID {
			return task, true
		}
	}
	if len(tasks) == 0 {
		return store.Task{}, false
	}
	rows := groupTaskRows(tasks)
	for _, row := range rows {
		if row.isTask {
			d.selectedID = row.task.ID
			return row.task, true
		}
	}
	return store.Task{}, false
}

func moveTaskSelection(tasks []store.Task, currentID int64, delta int) int64 {
	rows := groupTaskRows(tasks)
	idx := -1
	for i, row := range rows {
		if row.isTask && row.task.ID == currentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return currentID
	}
	if delta == 0 {
		return currentID
	}
	step := 1
	if delta < 0 {
		step = -1
		delta = -delta
	}
	for n := 0; n < delta; n++ {
		next := idx + step
		for next >= 0 && next < len(rows) && !rows[next].isTask {
			next += step
		}
		if next < 0 || next >= len(rows) {
			break
		}
		idx = next
	}
	return rows[idx].task.ID
}

func taskStatusLabel(status string) string {
	switch status {
	case store.TaskQueued:
		return "… 排队"
	case store.TaskRunning:
		return "● 下载中"
	case store.TaskPaused:
		return "‖ 暂停"
	case store.TaskDone:
		return "✓ 完成"
	case store.TaskFailed:
		return "✗ 失败"
	case store.TaskCanceled:
		return "× 取消"
	default:
		return status
	}
}

func taskCanPause(task store.Task) bool {
	return task.Status == store.TaskRunning || task.Status == store.TaskQueued
}

func taskCanCancel(task store.Task) bool {
	return task.Status == store.TaskRunning || task.Status == store.TaskQueued
}

func taskCanResume(task store.Task) bool {
	return task.Status == store.TaskPaused || task.Status == store.TaskCanceled || task.Status == store.TaskFailed
}

func taskCanDelete(task store.Task) bool {
	return task.Status == store.TaskDone || task.Status == store.TaskFailed || task.Status == store.TaskCanceled
}

func retryLabel(task store.Task) string {
	if task.Status != store.TaskFailed {
		return "继续"
	}
	if task.AllChaptersDone() {
		return "重新导出"
	}
	return "重试失败章节"
}

func taskHasOutputs(task store.Task) bool {
	return task.OutputTXT != "" || task.OutputEPUB != ""
}

func progressBar(done, total, width int) string {
	if width < 4 {
		width = 4
	}
	filled := 0
	if total > 0 {
		filled = done * width / total
	}
	if filled > width {
		filled = width
	}
	if filled < 0 {
		filled = 0
	}
	return "[" + strings.Repeat("#", filled) + strings.Repeat(".", width-filled) + "]"
}

func (a *App) updateDownloads(msg tea.KeyMsg) tea.Cmd {
	d := &a.downloads
	visible := d.visibleTasks(a.tasks)
	task, hasTask := d.selected(visible)
	key := msg.String()
	switch key {
	case "up", "k":
		d.selectedID = moveTaskSelection(visible, d.selectedID, -1)
	case "down", "j":
		d.selectedID = moveTaskSelection(visible, d.selectedID, 1)
	case "pgup":
		d.selectedID = moveTaskSelection(visible, d.selectedID, -8)
	case "pgdown":
		d.selectedID = moveTaskSelection(visible, d.selectedID, 8)
	case "home":
		if len(visible) > 0 {
			rows := groupTaskRows(visible)
			for _, row := range rows {
				if row.isTask {
					d.selectedID = row.task.ID
					break
				}
			}
		}
	case "end":
		rows := groupTaskRows(visible)
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].isTask {
				d.selectedID = rows[i].task.ID
				break
			}
		}
	case "f":
		d.cycleFilter()
		next := d.visibleTasks(a.tasks)
		d.selected(next) // keep or repair the selection for the new filter
		a.setNotice("", "下载筛选: "+d.filterLabel())
	case "C":
		done := 0
		for _, item := range a.tasks {
			if item.Status == store.TaskDone {
				done++
			}
		}
		if done == 0 {
			a.setNotice("", "没有已完成的任务可以清理")
			return nil
		}
		a.openDangerConfirmOverlay("clearDoneTasks", "清理已完成任务", []string{
			fmt.Sprintf("将移除全部 %d 个已完成任务记录。", done),
			"",
			"会删除：任务记录和未成书的章节缓存。",
			"不会删除：已经导出的 TXT / EPUB 文件。",
		}, "", 0, false)
	case "enter":
		if hasTask {
			a.openDetailOverlay("taskDetail", fmt.Sprintf("任务 #%d · %s", task.ID, taskStatusLabel(task.Status)), taskDetailLines(task))
		}
	case "y":
		if !hasTask {
			return nil
		}
		if taskHasOutputs(task) {
			if path, err := existingOutputPath(task); err == nil {
				a.copyValue("输出路径", path)
				return nil
			}
			if task.OutputTXT != "" {
				a.copyValue("输出路径", task.OutputTXT)
				return nil
			}
			a.copyValue("输出路径", task.OutputEPUB)
			return nil
		}
		if url := strings.TrimSpace(task.Book.BookURL); url != "" {
			a.copyValue("书籍地址", url)
		} else {
			a.copyValue("书源地址", task.SourceURL)
		}
	case "p":
		if !hasTask || !taskCanPause(task) {
			return nil
		}
		if err := a.manager.Pause(task.ID); err != nil {
			a.setNotice("err", "暂停失败: "+err.Error())
		} else {
			a.setNotice("", fmt.Sprintf("正在暂停任务 #%d；已完成的章节会保留，可继续（稍后按 r）", task.ID))
		}
		a.refreshTasks()
	case "x":
		if !hasTask || !taskCanCancel(task) {
			return nil
		}
		if err := a.manager.Cancel(task.ID); err != nil {
			a.setNotice("err", "取消失败: "+err.Error())
		} else {
			a.setNotice("", fmt.Sprintf("正在取消任务 #%d；之后仍可在“需要处理”中继续", task.ID))
		}
		a.refreshTasks()
	case "r":
		if !hasTask || !taskCanResume(task) {
			return nil
		}
		label := retryLabel(task)
		if err := a.manager.Resume(task.ID); err != nil {
			a.setNotice("err", label+"失败: "+err.Error())
		} else {
			a.setNotice("ok", fmt.Sprintf("任务 #%d 已重新入队（%s）；已完成章节不会重抓", task.ID, label))
		}
		a.refreshTasks()
	case "o":
		if !hasTask {
			return nil
		}
		if !taskHasOutputs(task) {
			a.setNotice("warn", "这个任务还没有导出的文件")
			return nil
		}
		path, err := existingOutputPath(task)
		if err != nil {
			a.setNotice("err", err.Error())
			return nil
		}
		if err := a.openPath(filepath.Dir(path)); err != nil {
			a.setNotice("err", "无法打开输出文件夹: "+err.Error()+"；路径: "+filepath.Dir(path))
			return nil
		}
		a.setNotice("ok", "已请求打开输出文件夹: "+filepath.Dir(path))
	case "d":
		if !hasTask || !taskCanDelete(task) {
			return nil
		}
		tp := task.Progress()
		lines := []string{
			fmt.Sprintf("将移除任务 #%d：", task.ID),
			fmt.Sprintf("《%s》（%s，已处理 %d/%d 章）", valueOr(task.Book.Name, "未命名"), taskStatusLabel(task.Status), tp.Processed, tp.Total),
			"",
			"会删除：任务记录、未成书的章节缓存。",
			"不会删除：已经导出的 TXT / EPUB，以及书源文件和设置。",
		}
		if taskHasOutputs(task) {
			lines = append(lines, "", "已导出的文件会原样保留在原位置。")
		}
		a.openDangerConfirmOverlay("deleteTask", "移除任务记录", lines, "", task.ID, false)
	case "esc":
		if d.filter != downloadsFilterAll {
			d.filter = downloadsFilterAll
			a.setNotice("", "下载筛选: 全部")
			return nil
		}
		a.switchSection(secFind)
	}
	return nil
}

func existingOutputPath(task store.Task) (string, error) {
	for _, path := range []string{task.OutputTXT, task.OutputEPUB} {
		if strings.TrimSpace(path) == "" {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			continue
		}
		return path, nil
	}
	if task.OutputTXT != "" {
		return "", fmt.Errorf("任务记录的 TXT 文件已不存在: %s", task.OutputTXT)
	}
	if task.OutputEPUB != "" {
		return "", fmt.Errorf("任务记录的 EPUB 文件已不存在: %s", task.OutputEPUB)
	}
	return "", fmt.Errorf("这个任务还没有导出的文件")
}

func taskDetailLines(task store.Task) []string {
	tp := task.Progress()
	lines := []string{
		"书名: " + valueOr(task.Book.Name, "未命名"),
		"作者: " + valueOr(task.Book.Author, "未知"),
		"来源: " + valueOr(task.Book.SourceName, task.SourceURL),
		fmt.Sprintf("进度: %s · 状态: %s · 格式: %s", taskProgressDetail(tp), taskStatusLabel(task.Status), formatLabel(task.Formats)),
	}
	if elapsed := taskElapsed(task); elapsed != "" {
		lines = append(lines, "用时: "+elapsed)
	}
	if current := taskCurrentChapter(task); current != "" {
		lines = append(lines, "当前章节: 《"+current+"》")
	}
	if retry := taskCurrentRetry(task); retry != "" {
		lines = append(lines, "重试状态: "+retry)
	}
	if status := taskCurrentStatusText(task); status != "" {
		lines = append(lines, "当前状态: "+status)
	}
	lines = append(lines, "")
	if task.Error != "" {
		lines = append(lines, "错误: "+task.Error)
	} else {
		lines = append(lines, "错误: 无")
	}
	lines = append(lines, "")
	if task.OutputTXT != "" {
		lines = append(lines, "TXT:  "+task.OutputTXT)
	}
	if task.OutputEPUB != "" {
		lines = append(lines, "EPUB: "+task.OutputEPUB)
	}
	if !taskHasOutputs(task) {
		lines = append(lines, "输出: 尚未导出")
	}
	lines = append(lines, "")
	failed := 0
	for _, chapter := range task.Chapters {
		if chapter.Status == store.ChapterFailed {
			failed++
		}
	}
	if failed > 0 {
		lines = append(lines, fmt.Sprintf("失败章节（%d）：", failed))
		for _, chapter := range task.Chapters {
			if chapter.Status != store.ChapterFailed {
				continue
			}
			title := valueOr(chapter.Title, fmt.Sprintf("#%d", chapter.Index+1))
			lines = append(lines, "  - 《"+title+"》: "+chapter.Error+chapterErrorDetails(chapter))
		}
	} else {
		lines = append(lines, "失败章节: 无")
	}
	lines = append(lines, "")
	if len(task.Warnings) == 0 {
		lines = append(lines, "提示与警告: 无")
	} else {
		lines = append(lines, fmt.Sprintf("提示与警告（%d）：", len(task.Warnings)))
		for _, warning := range task.Warnings {
			lines = append(lines, "  - "+warning)
		}
	}
	return lines
}

func (d *downloadsModel) view(a *App, width, bodyHeight int) []string {
	running, queued, failed, done := 0, 0, 0, 0
	for _, task := range a.tasks {
		switch task.Status {
		case store.TaskRunning:
			running++
		case store.TaskQueued:
			queued++
		case store.TaskFailed:
			failed++
		case store.TaskDone:
			done++
		}
	}
	headText := fmt.Sprintf("运行 %d · 排队 %d · 失败 %d · 完成 %d · 筛选: %s", running, queued, failed, done, d.filterLabel())
	lines := []string{styleHead.Render("下载") + styleDim.Render("  "+headText)}
	if len(a.tasks) == 0 {
		lines = append(lines, "", "还没有下载任务。", "",
			"到“找书”里搜索并打开一本书，在目录页按 Enter 打开下载选项，确认后任务会出现在这里。",
			"暂停或退出不会丢失已完成的章节；完成的任务可按 o 打开输出文件夹。")
		lines = append(lines, "", a.renderBar([]barButton{
			{label: "去搜书", hint: "1", action: "1", primary: true},
			{label: "帮助", hint: "?", action: "?"},
		}, len(lines)+1, width))
		return clipLines(lines, width, bodyHeight)
	}
	visible := d.visibleTasks(a.tasks)
	if len(visible) == 0 {
		lines = append(lines, "", fmt.Sprintf("当前筛选“%s”下没有任务。", d.filterLabel()), "按 f 切换筛选，按 Esc 回到全部任务。")
		lines = append(lines, "", a.renderBar([]barButton{
			{label: "切换筛选", hint: "f", action: "f", primary: true},
			{label: "帮助", hint: "?", action: "?"},
		}, len(lines)+1, width))
		return clipLines(lines, width, bodyHeight)
	}
	rows := groupTaskRows(visible)
	selectedIdx := -1
	for i, row := range rows {
		if row.isTask && row.task.ID == d.selectedID {
			selectedIdx = i
			break
		}
	}
	if selectedIdx < 0 {
		for i, row := range rows {
			if row.isTask {
				selectedIdx = i
				d.selectedID = row.task.ID
				break
			}
		}
	}

	detailsCount := 4
	if bodyHeight < 12 {
		detailsCount = 2
	}
	listHeight := bodyHeight - 1 - detailsCount - 1 // title, details, action bar
	if listHeight < 1 {
		listHeight = 1
	}
	start, end := window(len(rows), maxInt(selectedIdx, 0), listHeight)
	if len(rows) > listHeight {
		pos := fmt.Sprintf("  · 显示 %d-%d / %d", start+1, end, len(rows))
		lines[0] = truncate(lines[0], maxInt(1, width-displayWidth(pos))) + styleDim.Render(pos)
	}
	for i := start; i < end; i++ {
		row := rows[i]
		if !row.isTask {
			lines = append(lines, styleHead.Render("  "+truncate(row.header, width-3)))
			continue
		}
		task := row.task
		tp := task.Progress()
		progress := progressBar(tp.Processed, tp.Total, 10)
		text := fmt.Sprintf("[%s] %s  %d/%d %s", taskStatusLabel(task.Status), valueOr(task.Book.Name, "未命名"),
			tp.Processed, tp.Total, progress)
		if tp.Failed > 0 {
			text += fmt.Sprintf("  完成 %d · 失败 %d", tp.Done, tp.Failed)
		}
		text += "  " + formatLabel(task.Formats)
		a.markHit(0, len(lines), width, hitTarget{kind: hitTask, id: task.ID})
		lines = append(lines, fillSelected(rowPrefix(i == selectedIdx)+text, i == selectedIdx, width))
	}
	for len(lines) < 1+listHeight {
		lines = append(lines, "")
	}
	task, ok := d.selected(visible)
	if !ok {
		for i := 0; i < detailsCount; i++ {
			lines = append(lines, "")
		}
		return clipLines(lines, width, bodyHeight)
	}
	tp := task.Progress()
	progressLine := fmt.Sprintf("%s · 状态 %s · 格式 %s", taskProgressDetail(tp), taskStatusLabel(task.Status), formatLabel(task.Formats))
	if elapsed := taskElapsed(task); elapsed != "" {
		progressLine += " · 用时 " + elapsed
	}
	if current := taskCurrentChapter(task); current != "" {
		progressLine += " · 当前《" + current + "》"
	}
	if taskCurrentRetry(task) != "" {
		progressLine += " · 重试中"
	}
	if status := taskCurrentStatusText(task); status != "" {
		progressLine += " · " + status
	}
	detail := []string{
		fmt.Sprintf("《%s》 — %s · 来源: %s", valueOr(task.Book.Name, "未命名"), valueOr(task.Book.Author, "未知"), valueOr(task.Book.SourceName, task.SourceURL)),
		progressLine,
	}
	if task.Error != "" {
		detail = append(detail, styleErr.Render("错误: "+task.Error))
	} else {
		detail = append(detail, styleDim.Render("错误: 无"))
	}
	if taskHasOutputs(task) {
		var parts []string
		if task.OutputTXT != "" {
			parts = append(parts, "TXT: "+task.OutputTXT)
		}
		if task.OutputEPUB != "" {
			parts = append(parts, "EPUB: "+task.OutputEPUB)
		}
		detail = append(detail, styleDim.Render(strings.Join(parts, "  |  ")))
	} else {
		detail = append(detail, styleDim.Render("输出: 尚未导出"))
	}
	if len(task.Warnings) > 0 {
		detail = append(detail, styleWarn.Render(fmt.Sprintf("提示与警告 %d 条: %s", len(task.Warnings), task.Warnings[0])))
	} else {
		detail = append(detail, styleDim.Render("提示与警告: 无"))
	}
	if len(detail) > detailsCount {
		detail = detail[:detailsCount]
	}
	for len(detail) < detailsCount {
		detail = append(detail, "")
	}
	lines = append(lines, detail...)
	lines = append(lines, a.renderBar(taskButtons(task), len(lines), width))
	return clipLines(lines, width, bodyHeight)
}

// taskButtons builds the clickable action bar for the selected task. It mirrors
// the footer hints so the mouse and keyboard never diverge.
func taskButtons(task store.Task) []barButton {
	var buttons []barButton
	if taskCanPause(task) {
		buttons = append(buttons, barButton{label: "暂停", hint: "p", action: "p"})
	}
	if taskCanCancel(task) {
		buttons = append(buttons, barButton{label: "取消", hint: "x", action: "x"})
	}
	if taskCanResume(task) {
		buttons = append(buttons, barButton{label: retryLabel(task), hint: "r", action: "r"})
	}
	if taskHasOutputs(task) {
		buttons = append(buttons, barButton{label: "文件夹", hint: "o", action: "o"})
	}
	if taskCanDelete(task) {
		buttons = append(buttons, barButton{label: "移除记录", hint: "d", action: "d"})
	}
	buttons = append(buttons, barButton{label: "详情", hint: "Enter", action: "enter"})
	buttons = append(buttons, barButton{label: "复制", hint: "y", action: "y"})
	if len(buttons) > 0 {
		buttons[0].primary = true
	}
	return buttons
}

func (d *downloadsModel) hints(a *App) (string, string) {
	task, ok := d.selected(d.visibleTasks(a.tasks))
	if !ok {
		return "f 筛选   C 清理已完成   1-4 切换页面   ? 帮助", "f 筛选   ? 帮助"
	}
	var parts []string
	var compact []string
	add := func(full, short string) {
		parts = append(parts, full)
		compact = append(compact, short)
	}
	if taskCanPause(task) {
		add("p 暂停", "p 暂停")
	}
	if taskCanCancel(task) {
		add("x 取消", "x 取消")
	}
	if taskCanResume(task) {
		add("r "+retryLabel(task), "r "+retryLabel(task))
	}
	if taskHasOutputs(task) {
		add("o 打开文件夹", "o 文件夹")
	}
	add("Enter 详情", "Enter 详情")
	add("y 复制路径", "y 复制")
	if taskCanDelete(task) {
		add("d 移除记录", "d 移除")
	}
	add("f 筛选", "f 筛选")
	add("C 清理已完成", "C 清理")
	add("1-4 切换", "")
	add("? 帮助", "? 帮助")
	full := strings.Join(parts, "   ")
	short := strings.Join(compact, "   ")
	return full, short
}
