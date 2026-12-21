package source

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScanDirLoadsObjectsArraysAndIsolatesErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "source")
	writeTestFile(t, filepath.Dir(dir), "keep.txt", "not used")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dir, "a-single.json", "\xEF\xBB\xBF"+`{"bookSourceUrl":"https://a.test","bookSourceName":"A","searchUrl":"/s?q={{key}}","ruleSearch":{"bookList":"@json:$","name":"name"}}`)
	writeTestFile(t, dir, "b-array.json", `[
		{"bookSourceUrl":"https://b.test","bookSourceName":"B"},
		{"bookSourceName":"missing url"},
		{"bookSourceUrl":"https://audio.test","bookSourceName":"Audio","bookSourceType":1},
		{"bookSourceUrl":"https://c.test","bookSourceName":"C","ruleSearch":"{\"bookList\":\".item\"}"}
	]`)
	writeTestFile(t, dir, "c-broken.json", `{"bookSourceUrl":`)
	writeTestFile(t, dir, "ignored.json.txt", `{"bookSourceUrl":"https://ignored.test"}`)

	result := ScanDir(dir)
	if len(result.Sources) != 3 {
		t.Fatalf("sources = %d, want 3: %+v", len(result.Sources), result.Sources)
	}
	byURL := map[string]ScannedSource{}
	for _, s := range result.Sources {
		byURL[s.Source.BookSourceURL] = s
	}
	if got := byURL["https://a.test"].Origins[0]; got.File != "a-single.json" || got.Index != -1 {
		t.Fatalf("single object origin = %+v", got)
	}
	if got := byURL["https://b.test"].Origins[0]; got.File != "b-array.json" || got.Index != 0 {
		t.Fatalf("array origin = %+v", got)
	}
	c := byURL["https://c.test"]
	if c.Source.RuleSearch == nil || c.Source.RuleSearch.BookList != ".item" {
		t.Fatalf("string-encoded rule not parsed: %+v", c.Source.RuleSearch)
	}
	if c.Origins[0].Index != 3 {
		t.Fatalf("array index = %d, want 3", c.Origins[0].Index)
	}
	if len(result.Issues) != 3 {
		t.Fatalf("issues = %+v, want invalid URL, audio type and broken file", result.Issues)
	}
}

func TestScanDirCreatesMissingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "source")
	result := ScanDir(dir)
	if len(result.Issues) != 0 {
		t.Fatalf("unexpected issues: %+v", result.Issues)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("source dir not created: %v", err)
	}
}

func TestScanDirDeduplicatesIdenticalDefinitionsAndRejectsConflicts(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "one.json", `{"bookSourceUrl":"https://same.test","bookSourceName":"Same","searchUrl":"/s"}`)
	writeTestFile(t, dir, "two.json", `{
		"searchUrl": "/s",
		"bookSourceName": "Same",
		"bookSourceUrl": "https://same.test"
	}`)
	writeTestFile(t, dir, "three.json", `[{"bookSourceUrl":"https://clash.test","bookSourceName":"First"}]`)
	writeTestFile(t, dir, "four.json", `[{"bookSourceUrl":"https://clash.test","bookSourceName":"Second"}]`)

	result := ScanDir(dir)
	if len(result.Sources) != 1 || result.Sources[0].Source.BookSourceURL != "https://same.test" {
		t.Fatalf("sources = %+v", result.Sources)
	}
	same := result.Sources[0]
	if len(same.Origins) != 2 || len(result.Conflicts) != 1 {
		t.Fatalf("origins=%+v conflicts=%+v", same.Origins, result.Conflicts)
	}
	if result.Conflicts[0].URL != "https://clash.test" {
		t.Fatalf("conflict = %+v", result.Conflicts[0])
	}
	var sawBlocking bool
	for _, issue := range result.Issues {
		if issue.Kind == IssueConflict && issue.Blocking && strings.Contains(issue.Message, "three.json") && strings.Contains(issue.Message, "four.json") {
			sawBlocking = true
		}
	}
	if !sawBlocking {
		t.Fatalf("blocking conflict issue missing: %+v", result.Issues)
	}
}

func TestScanDirDoesNotModifyFiles(t *testing.T) {
	dir := t.TempDir()
	path := writeTestFile(t, dir, "source.json", `{"bookSourceUrl":"https://a.test","bookSourceName":"A"}`)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ScanDir(dir)
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("scan modified the source file")
	}
}

func TestDirResolutionAndCapability(t *testing.T) {
	if got := DirBesideExecutable(filepath.Join("C:", "tools", "legado-tui.exe")); got != filepath.Join("C:", "tools", "source") {
		t.Fatalf("dir = %q", got)
	}
	// The default directory must follow the executable, not the working
	// directory from which the tool was launched.
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if resolvedExec, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolvedExec
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		t.Fatal(err)
	}
	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(originalDir) }()
	resolved, err := ResolveDir("")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(executable), "source"); resolved != want {
		t.Fatalf("default source dir = %q, want executable-relative %q", resolved, want)
	}
	override := filepath.Join(t.TempDir(), "sources")
	resolved, err = ResolveDir(override)
	if err != nil || !filepath.IsAbs(resolved) {
		t.Fatalf("resolve override = %q, %v", resolved, err)
	}
	js := "@js:result.trim()"
	c := AnalyzeCapability(&BookSource{SearchURL: "/s?q={{key}}", RuleContent: &ContentRule{Content: js}})
	if c.Level != SupportNeedsJS {
		t.Fatalf("js capability = %+v", c)
	}
	c = AnalyzeCapability(&BookSource{MainJS: "function search(){}"})
	if c.Level != SupportUnsupported {
		t.Fatalf("mainJs capability = %+v", c)
	}
	c = AnalyzeCapability(&BookSource{SearchURL: `https://x.test/?a=1,{"webView":true}`})
	if c.Level != SupportUnsupported {
		t.Fatalf("webView capability = %+v", c)
	}
	c = AnalyzeCapability(&BookSource{LoginURL: "https://x.test/login", LoginCheckJS: "if(!cookie) return 'login'"})
	if c.Level != SupportUnsupported || !strings.Contains(strings.Join(c.Reasons, "；"), "登录") {
		t.Fatalf("login capability = %+v", c)
	}
}
