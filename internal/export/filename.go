package export

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"legado-tui/internal/engine"
)

type Report struct {
	Path           string   `json:"path"`
	Bytes          int64    `json:"bytes"`
	Chapters       int      `json:"chapters"`
	ImagesEmbedded int      `json:"imagesEmbedded,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
}

func BookFileName(book engine.Book, ext string) string {
	name := SafeFileName(book.Name)
	if name == "" {
		name = "未命名书籍"
	}
	if author := SafeFileName(book.Author); author != "" {
		name += " - " + author
	}
	if utf8.RuneCountInString(name) > 120 {
		runes := []rune(name)
		name = string(runes[:120])
	}
	return name + ext
}

// SafeFileName removes characters that are invalid on Windows and reserved
// device names, so the same output name works on every target platform.
func SafeFileName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f:
			continue
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		case unicode.IsSpace(r):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	cleaned = strings.TrimRight(cleaned, ". ")
	if cleaned == "" {
		return ""
	}
	base := strings.ToUpper(strings.TrimSuffix(cleaned, filepath.Ext(cleaned)))
	reserved := map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}
	if reserved[base] {
		cleaned = "_" + cleaned
	}
	return cleaned
}

// WriteFileAtomic writes to a temporary file in the destination directory and
// renames it only after a successful write.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建输出目录失败: %w", err)
	}
	temp, err := os.CreateTemp(dir, ".legado-tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tempName := temp.Name()
	success := false
	defer func() {
		if !success {
			_ = temp.Close()
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temp.Write(data); err != nil {
		return fmt.Errorf("写入文件失败: %w", err)
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("刷新文件失败: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("关闭文件失败: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		return fmt.Errorf("替换输出文件失败: %w", err)
	}
	success = true
	return nil
}

func ensureChapters(items []ChapterText) error {
	if len(items) == 0 {
		return errors.New("没有可导出的章节")
	}
	return nil
}

func reportFromFile(path string, chapters int) (Report, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Report{}, err
	}
	return Report{Path: path, Bytes: info.Size(), Chapters: chapters}, nil
}
