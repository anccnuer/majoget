package tui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"legado-tui/internal/config"
	"legado-tui/internal/engine"
	"legado-tui/internal/jobs"
	"legado-tui/internal/store"
)

type sourceFile struct {
	name    string
	content string
}

type harness struct {
	t         *testing.T
	app       *App
	st        *store.Store
	manager   *jobs.Manager
	paths     config.Paths
	sourceDir string
	opened    []string
	openErr   error
}

func newHarness(t *testing.T, files []sourceFile, tweak func(*config.Settings)) *harness {
	t.Helper()
	home := t.TempDir()
	paths := config.Paths{
		ConfigFile:       filepath.Join(home, "config.json"),
		DBFile:           filepath.Join(home, "state.db"),
		CacheDir:         filepath.Join(home, "cache"),
		DefaultOutputDir: filepath.Join(home, "downloads"),
	}
	sourceDir := filepath.Join(home, "source")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		writeSourceFile(t, sourceDir, file.name, file.content)
	}
	settings := config.Defaults(paths)
	settings.HTTPTimeoutSec = 5
	settings.SourceConcurrency = 2
	if tweak != nil {
		tweak(&settings)
	}
	st, err := store.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	manager := jobs.NewManager(st, paths.CacheDir, sourceDir, settings, nil)
	h := &harness{t: t, st: st, manager: manager, paths: paths, sourceDir: sourceDir}
	app, err := New(st, manager, paths, settings, sourceDir, nil, func(path string) error {
		h.opened = append(h.opened, path)
		return h.openErr
	})
	if err != nil {
		manager.Close()
		_ = st.Close()
		t.Fatal(err)
	}
	h.app = app
	t.Cleanup(func() {
		manager.Close()
		_ = st.Close()
	})
	return h
}

func writeSourceFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const fakeSourceTemplate = `{
  "bookSourceUrl": %q,
  "bookSourceName": %q,
  "bookSourceGroup": "测试",
  "searchUrl": "/%s/search?q={{key}}",
  "ruleSearch": {
    "bookList": "class.result@tag.li",
    "name": "tag.a@text",
    "author": "class.author@text",
    "bookUrl": "tag.a@href"
  },
  "ruleBookInfo": {
    "name": "class.name@text",
    "author": "class.author@text",
    "intro": "class.intro@text",
    "kind": "class.kind@text",
    "lastChapter": "class.last@text",
    "tocUrl": "class.toc@href"
  },
  "ruleToc": {
    "chapterList": "class.chapters@tag.li",
    "chapterName": "tag.a@text",
    "chapterUrl": "tag.a@href",
    "isVolume": "class.vol@text"
  },
  "ruleContent": {
    "content": "id.content@html"
  }
}`

func fakeSourceJSON(t *testing.T, sourceURL, name string) string {
	t.Helper()
	parsed, err := url.Parse(sourceURL)
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.Trim(parsed.Path, "/")
	return fmt.Sprintf(fakeSourceTemplate, sourceURL, name, prefix)
}

func minimalSourceJSON(sourceURL, name string) string {
	return fmt.Sprintf(`{"bookSourceUrl":%q,"bookSourceName":%q,"searchUrl":"/search?q={{key}}","ruleSearch":{"bookList":".item","name":"tag.a@text","bookUrl":"tag.a@href"}}`, sourceURL, name)
}

func (h *harness) send(msg tea.Msg) tea.Cmd {
	h.t.Helper()
	model, cmd := h.app.Update(msg)
	if app, ok := model.(*App); ok {
		h.app = app
	}
	return cmd
}

func (h *harness) resize(width, height int) {
	h.t.Helper()
	h.send(tea.WindowSizeMsg{Width: width, Height: height})
}

func (h *harness) typeText(text string) tea.Cmd {
	h.t.Helper()
	return h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

func (h *harness) press(key string) tea.Cmd {
	h.t.Helper()
	switch key {
	case "enter":
		return h.send(tea.KeyMsg{Type: tea.KeyEnter})
	case "esc":
		return h.send(tea.KeyMsg{Type: tea.KeyEsc})
	case "tab":
		return h.send(tea.KeyMsg{Type: tea.KeyTab})
	case "shift+tab":
		return h.send(tea.KeyMsg{Type: tea.KeyShiftTab})
	case "up":
		return h.send(tea.KeyMsg{Type: tea.KeyUp})
	case "down":
		return h.send(tea.KeyMsg{Type: tea.KeyDown})
	case "left":
		return h.send(tea.KeyMsg{Type: tea.KeyLeft})
	case "right":
		return h.send(tea.KeyMsg{Type: tea.KeyRight})
	case "home":
		return h.send(tea.KeyMsg{Type: tea.KeyHome})
	case "end":
		return h.send(tea.KeyMsg{Type: tea.KeyEnd})
	case "pgup":
		return h.send(tea.KeyMsg{Type: tea.KeyPgUp})
	case "pgdown":
		return h.send(tea.KeyMsg{Type: tea.KeyPgDown})
	case "backspace":
		return h.send(tea.KeyMsg{Type: tea.KeyBackspace})
	case "space":
		return h.send(tea.KeyMsg{Type: tea.KeySpace})
	case "ctrl+f":
		return h.send(tea.KeyMsg{Type: tea.KeyCtrlF})
	case "ctrl+e":
		return h.send(tea.KeyMsg{Type: tea.KeyCtrlE})
	case "ctrl+r":
		return h.send(tea.KeyMsg{Type: tea.KeyCtrlR})
	case "ctrl+t":
		return h.send(tea.KeyMsg{Type: tea.KeyCtrlT})
	case "ctrl+u":
		return h.send(tea.KeyMsg{Type: tea.KeyCtrlU})
	case "ctrl+c":
		return h.send(tea.KeyMsg{Type: tea.KeyCtrlC})
	default:
		if len([]rune(key)) != 1 {
			h.t.Fatalf("press only accepts single keys, got %q", key)
		}
		return h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	}
}

func (h *harness) drainSearch(cmd tea.Cmd) {
	h.t.Helper()
	for steps := 0; cmd != nil; steps++ {
		if steps > 50 {
			h.t.Fatal("search did not settle")
		}
		msg := cmd()
		if msg == nil {
			return
		}
		if _, ok := msg.(searchDoneMsg); !ok {
			h.t.Fatalf("unexpected search message %T", msg)
		}
		cmd = h.send(msg)
	}
}

func (h *harness) runTOC(cmd tea.Cmd) {
	h.t.Helper()
	if cmd == nil {
		h.t.Fatal("expected a TOC load command")
	}
	msg := cmd()
	if msg == nil {
		h.t.Fatal("TOC command returned no message")
	}
	if _, ok := msg.(tocLoadedMsg); !ok {
		h.t.Fatalf("unexpected TOC message %T", msg)
	}
	h.send(msg)
}

func (h *harness) runImport(cmd tea.Cmd) {
	h.t.Helper()
	if cmd == nil {
		h.t.Fatal("expected an import command")
	}
	msg := cmd()
	if _, ok := msg.(importDoneMsg); !ok {
		h.t.Fatalf("unexpected import message %T", msg)
	}
	h.send(msg)
}

func (h *harness) view() string          { return h.app.View() }
func (h *harness) plainView() string     { return ansi.Strip(h.app.View()) }
func (h *harness) plain(s string) string { return ansi.Strip(s) }

func assertViewFits(t *testing.T, view string, width, height int) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) != height {
		t.Fatalf("view has %d lines, want %d at %dx%d:\n%s", len(lines), height, width, height, ansi.Strip(view))
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w > width {
			t.Fatalf("line %d is %d cells wide, limit %d at %dx%d: %q", i, w, width, width, height, ansi.Strip(line))
		}
		if strings.Contains(line, "\t") {
			t.Fatalf("line %d contains a tab: %q", i, ansi.Strip(line))
		}
	}
}

func assertContains(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Fatalf("expected to find %q in:\n%s", want, text)
	}
}

func assertNotContains(t *testing.T, text, want string) {
	t.Helper()
	if strings.Contains(text, want) {
		t.Fatalf("did not expect %q in:\n%s", want, text)
	}
}

func (h *harness) selectTaskByID(id int64) {
	h.t.Helper()
	h.press("home")
	for i := 0; i < 40 && h.app.downloads.selectedID != id; i++ {
		h.press("down")
	}
	if h.app.downloads.selectedID != id {
		h.t.Fatalf("could not select task %d, selected %d", id, h.app.downloads.selectedID)
	}
}

func insertTestTask(t *testing.T, h *harness, name, status string, mutate func(*store.Task)) *store.Task {
	t.Helper()
	task := &store.Task{
		SourceURL:  "https://task.test",
		SourceJSON: []byte(`{"bookSourceUrl":"https://task.test","bookSourceName":"任务源"}`),
		Book: engine.Book{
			Name: name, Author: "作者", BookURL: "https://task.test/book",
			SourceURL: "https://task.test", SourceName: "任务源",
		},
		Chapters: []store.TaskChapter{
			{Index: 0, Title: "第一章", URL: "https://task.test/c/1"},
			{Index: 1, Title: "第二章", URL: "https://task.test/c/2"},
		},
		Formats: store.Formats{TXT: true, EPUB: true},
		Status:  status,
	}
	if mutate != nil {
		mutate(task)
	}
	if err := h.st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	h.app.refreshTasks()
	return task
}

func quitMsgFrom(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected quit command, got nil")
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg, got %T", msg)
	}
	return msg
}
