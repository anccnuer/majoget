package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"legado-tui/internal/store"
)

// submitOverlayInput resolves text-input dialogs. Validation failures keep the
// dialog open and place the reason directly under the field.
func (a *App) submitOverlayInput(o *overlay, value string) tea.Cmd {
	switch o.id {
	case "import":
		value = strings.TrimSpace(value)
		if value == "" {
			o.errorText = "请输入书源文件路径或 URL"
			return nil
		}
		a.closeOverlay()
		a.setNotice("", "正在读取书源: "+value)
		return importCmd(value, a.savedSettings)
	case "range":
		if err := a.submitRange(value); err != nil {
			o.errorText = err.Error()
			return nil
		}
		a.closeOverlay()
	case "jump":
		if err := a.submitJump(value); err != nil {
			o.errorText = err.Error()
			return nil
		}
		a.closeOverlay()
	case "setting:outputDir", "setting:proxy":
		a.settings.applyText(o.id, value)
		a.settings.markDirty()
		a.closeOverlay()
	case "sheet:outputDir":
		value = strings.TrimSpace(value)
		if value == "" {
			o.errorText = "输出目录不能为空"
			return nil
		}
		draft := a.currentDraft()
		if draft == nil || draft.Sheet == nil {
			a.closeOverlay()
			return nil
		}
		draft.Sheet.OutputDir = value
		draft.Sheet.Err = ""
		a.overlay = &overlay{kind: overlayDownload, id: "download"}
	default:
		if strings.HasPrefix(o.id, "setting:number:") {
			key := strings.TrimPrefix(o.id, "setting:number:")
			if err := a.settings.applyNumberText(key, value); err != nil {
				o.errorText = err.Error()
				return nil
			}
			a.closeOverlay()
			return nil
		}
		a.closeOverlay()
	}
	return nil
}

func (a *App) resolveConfirm(o *overlay) tea.Cmd {
	switch o.id {
	case "quit":
		a.closeOverlay()
		return tea.Quit
	case "deleteSource":
		a.closeOverlay()
		if err := a.deleteManualSource(o.payload); err != nil {
			a.setNotice("err", "删除书源失败: "+err.Error())
		}
	case "clearDoneTasks":
		a.closeOverlay()
		removed := 0
		var firstErr error
		for _, task := range a.tasks {
			if task.Status != store.TaskDone {
				continue
			}
			if err := a.manager.DeleteTask(task.ID); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			removed++
		}
		a.refreshTasks()
		if firstErr != nil {
			a.setNotice("warn", fmt.Sprintf("已移除 %d 个已完成任务，另有清理失败: %s", removed, firstErr.Error()))
		} else {
			a.setNotice("ok", fmt.Sprintf("已移除 %d 个已完成任务记录；已导出的 TXT/EPUB 文件没有被删除", removed))
		}
	case "deleteTask":
		a.closeOverlay()
		err := a.manager.DeleteTask(o.taskID)
		a.refreshTasks()
		if err != nil {
			if strings.Contains(err.Error(), "任务记录已删除") {
				a.setNotice("warn", "任务记录已移除，但清理缓存失败: "+err.Error())
			} else {
				a.setNotice("err", "移除任务记录失败: "+err.Error())
			}
		} else {
			a.setNotice("ok", "已移除任务记录和章节缓存；已导出的文件没有被删除")
		}
	case "enableSearch":
		a.closeOverlay()
		if err := a.setSourceEnabled(o.payload, true); err != nil {
			a.setNotice("err", "启用书源失败: "+err.Error())
			return nil
		}
		a.enterScopedSearch(o.payload)
	case "testSources":
		a.closeOverlay()
		return a.startSourceTest()
	case "resetSettings":
		a.closeOverlay()
		a.settings.resetDraft(a.paths)
		a.setNotice("", "设置草稿已恢复为默认值；按 s 保存后才会生效")
	default:
		a.closeOverlay()
	}
	return nil
}

func (a *App) chooseOverlay(o *overlay, index int) tea.Cmd {
	if index < 0 || index >= len(o.choices) {
		return nil
	}
	switch o.id {
	case "bookSource":
		value := ""
		if index < len(o.values) {
			value = o.values[index]
		}
		bookKey := o.payload
		a.closeOverlay()
		entry, ok := a.find.entryByKey(bookKey)
		if !ok {
			a.setNotice("err", "这本书的结果已不在列表中，请重新搜索")
			return nil
		}
		match, ok := entry.matchFor(value)
		if !ok {
			a.setNotice("err", "所选书源已不在结果中，请重新搜索")
			return nil
		}
		return a.openBookSource(entry, match)
	case "scope":
		if index >= len(o.values) {
			a.closeOverlay()
			return nil
		}
		value := o.values[index]
		a.closeOverlay()
		return a.applyScope(value)
	case "settingsDirty":
		a.closeOverlay()
		switch index {
		case 0:
			if err := a.settings.save(a); err != nil {
				a.setNotice("err", "设置校验失败，请继续编辑: "+err.Error())
				a.section = secSettings
				return nil
			}
			if o.pendingQuit {
				return a.requestQuit()
			}
			a.switchSection(a.settings.cameFrom)
		case 1:
			a.settings.discard()
			if o.pendingQuit {
				return a.requestQuit()
			}
			a.switchSection(a.settings.cameFrom)
		case 2:
			a.section = secSettings
		}
	default:
		a.closeOverlay()
	}
	return nil
}

func (a *App) cancelChoiceOverlay(o *overlay) tea.Cmd {
	a.closeOverlay()
	return nil
}

func (a *App) openSettingsDirtyOverlay(pendingQuit bool) {
	choices := []string{"保存并返回", "放弃修改并返回", "继续编辑"}
	if pendingQuit {
		choices = []string{"保存修改并退出", "放弃修改并退出", "继续编辑"}
	}
	lines := []string{"设置页有尚未保存的修改。"}
	if err := a.settings.validate(); err != nil {
		lines = append(lines, "当前草稿未通过校验："+err.Error())
	}
	a.openChoiceOverlay("settingsDirty", "有未保存的设置", lines, choices, nil, 0, pendingQuit)
}

func (a *App) openHelpOverlay() {
	a.openDetailOverlay("help", "按键帮助", helpLines(a.section))
}

func helpLines(section sectionID) []string {
	lines := []string{
		"全局",
		"  1-4        切换：1 找书 / 2 下载 / 3 书源 / 4 设置（也可以直接点顶部标签）",
		"  ?          打开本帮助（找书关键词输入框聚焦时，1-4、?、q 会作为文字输入，先按 Tab 或 Esc 离开输入框）",
		"  q          退出；有运行中任务或未保存设置时先确认",
		"  Ctrl+C     立即退出；任务进度会保存为暂停",
		"  !          查看最近的消息记录（完整错误、警告和操作提示）",
		"  y          复制当前选中项的路径/URL/详情内容（设置页复制字段值，详情弹层复制全部）",
		"  Esc        关闭弹层 > 取消当前操作 > 离开输入框 > 子页面返回",
		"",
		"鼠标",
		"  左键       点顶部标签切页；点列表行选中，再点一次打开/激活",
		"  右键       相当于按 Esc：关闭弹层或从书籍页返回",
		"  按钮栏     每页底部的 [键名 动作] 按钮，点一下等于按那个键",
		"  滚轮       上下滚动列表或弹层内容",
		"  弹层外     点击确认/选择/详情框外面等于按 Esc 关闭（输入框不会误关）",
		"  提示       终端用鼠标时，选中文字通常需要按住 Shift 拖动",
		"",
	}
	switch section {
	case secFind:
		lines = append(lines,
			"找书",
			"  Enter      输入框聚焦：搜索；结果列表聚焦：打开选中的书（也可再点一次选中的行）",
			"  Tab       切换输入框与结果列表；结果列表按 / 回到输入框",
			"  ↑ / ↓      输入框聚焦时调出最近搜索历史（↓ 回到当前草稿/结果列表）",
			"  ↓          输入框聚焦且有结果时可进入结果列表",
			"  直接打字   结果列表聚焦时输入非快捷键字符会回到输入框并开始新搜索",
			"  /          结果列表按 / 回到输入框；弹层里按 / 过滤选项或内容",
			"  y          复制选中书籍的详情页地址（没有则复制书源地址）",
			"  t / Ctrl+T 只重试失败或已停止的书源，保留已完成的结果",
			"  Esc        搜索中停止等待；结果列表回到输入框；输入框失焦",
			"  Ctrl+E     精准匹配开关：只保留书名或作者与关键词完全一致的结果",
			"             只重新过滤已有结果，不会重新搜索；关掉就全部恢复",
			"  x          展开/收起当前书源被折叠的结果（也可点“还有 N 本”那一行）",
			"  Ctrl+F     选择搜索范围（全部已启用或单个书源）；点范围那行也一样",
			"  v          查看每个来源的搜索状态、结果数和完整错误",
			"  Esc        搜索中先停止等待；否则让输入框失焦",
			"  选择器     范围选择、换源选择支持按 / 输入关键词过滤",
			"",
			"结果按书合并：书名和作者都相同的来自多个书源的结果只占一行，",
			"  行尾的 [N 个源] 就是有几个书源有这本书；列表上方一行显示",
			"  “M 条结果合并为 N 本书 / 搜索中 / 失败”。",
			"  结果太多时先显示 30 本，其余折叠成一行；精准匹配可把几本同名",
			"  无关书筛掉，摘要会写“精准匹配 N 本（过滤 M 本）”。",
			"",
			"选择书源（在结果上按 Enter）",
			"  多个书源有同一本书时，先弹窗选择从哪个源下载：",
			"    按搜索用时从快到慢排列，★ 是最快返回的源，● 是当前已加载的源",
			"  只有一个书源时直接进目录，不弹窗；已加载过的书再按 Enter 直接回到目录",
			"",
			"书籍与目录（在结果上按 Enter 进入）",
			"  ↑↓ PgUp PgDn Home End   移动（滑鼠滚轮也可以）",
			"  Space      勾选/取消当前章节；卷标题不能下载（点行首的复选框也可以）",
			"  a / n      全选可下载章节 / 清空选择",
			"  r          输入序号区间（如 1-50,80-），替换当前选择",
			"  g          输入序号或标题片段跳转，不筛选列表",
			"  Enter / d  打开下载确认面板（检查章节数、格式、图片和输出目录）",
			"  s          换源：这本书有多个书源时，重新选择从哪个源下载",
			"             已选章节按标题尽量保留（不同源章节标题通常一致）",
			"  Ctrl+R     重新加载目录，保留仍存在的已选章节",
			"  Esc        返回搜索结果，保留搜索词、范围和光标",
		)
	case secDownloads:
		lines = append(lines,
			"下载",
			"  ↑↓         选择任务；任务换区时仍跟随同一个任务",
			"  p          暂停运行中/排队中的任务（可继续）",
			"  x          取消运行中/排队中的任务（可继续）",
			"  r          继续已暂停/已取消的任务；失败任务重试失败章节或重新导出",
			"  Enter      查看完整错误、失败章节、重试次数、提示与警告、进度分解、当前章节/状态和输出路径",
			"  o          打开输出文件所在文件夹",
			"  y          复制输出路径（尚无输出时复制书籍/书源地址）",
			"  f          切换筛选：全部 → 进行中/排队 → 需要处理 → 已完成",
			"  C          清理全部已完成任务记录（需确认；不删除已导出文件）",
			"  d          移除已完成/失败/已取消的任务记录（需确认；不删除已导出文件）",
			"  Esc        有筛选时先清除筛选；否则返回找书页",
		)
	case secSources:
		lines = append(lines,
			"书源",
			"  Enter      用选中的书源搜索；已禁用时会先询问是否启用",
			"  Space      启用/禁用（重扫和重启后保留）",
			"  t          测试全部书源；不兼容或请求失败的会被删除（测试中按 Esc 停止）",
			"  i          导入本地文件或 http(s) 链接   r 重扫 source 目录",
			"  /          按名称/分组/状态/兼容性过滤书源；Esc 清除过滤",
			"  y          复制选中书源的 URL",
			"  v          查看全部书源问题（冲突、损坏文件、不支持的条目）",
			"  o          打开 source 目录",
			"  x          删除手动导入的书源（会确认）；目录书源请直接管理文件",
			"  Esc        有过滤时先清除；否则返回找书页",
		)
	case secSettings:
		lines = append(lines,
			"设置",
			"  ↑↓         选择字段；下方会显示当前字段的说明",
			"  Enter      编辑文本/数值字段；切换开关",
			"  ←→ / + -   调整数值字段",
			"  y          复制当前字段的值（例如输出目录、代理地址）",
			"  s          校验并保存；失败时错误显示在对应字段",
			"  R          将草稿恢复为默认设置（需确认，保存后才生效）",
			"  o / O      打开书源目录 / 输出目录；点击底部路径行可复制路径",
			"  Esc        有修改时询问保存/放弃；无修改时返回上一个页面",
		)
	}
	return lines
}

// beginScoped is used when the user starts a search from a source page. It
// clears the previous result set so the scope and displayed results always
// agree.
func (f *findModel) beginScoped(a *App, sourceURL string) {
	if f.currentBookKey != "" {
		f.currentBookKey = ""
	}
	a.resetSearchResults()
	f.scope = scope{SourceURL: sourceURL}
	if a.catalog != nil {
		if entry, ok := a.catalog.Find(sourceURL); ok {
			f.scope.SourceName = entry.Source.BookSourceName
		}
	}
	f.input.SetValue("")
	f.input.CursorEnd()
	f.focus = findFocusInput
	f.input.Focus()
}
