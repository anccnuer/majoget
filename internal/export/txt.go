package export

import (
	"fmt"
	"path/filepath"
	"strings"

	"legado-tui/internal/dom"
	"legado-tui/internal/engine"
)

type ChapterText struct {
	Chapter engine.Chapter
	Content engine.Content
}

type TXTOptions struct {
	BOM bool
}

// WriteTXT assembles the complete book from already downloaded chapters and
// writes a UTF-8 text file atomically.
func WriteTXT(dir string, book engine.Book, items []ChapterText, opts TXTOptions) (Report, error) {
	if err := ensureChapters(items); err != nil {
		return Report{}, err
	}
	var b strings.Builder
	title := strings.TrimSpace(book.Name)
	if title == "" {
		title = "未命名书籍"
	}
	b.WriteString(title)
	b.WriteString("\n")
	if author := strings.TrimSpace(book.Author); author != "" {
		b.WriteString("作者：")
		b.WriteString(author)
		b.WriteString("\n")
	}
	b.WriteString("\n")
	for _, item := range items {
		chapterTitle := strings.TrimSpace(item.Content.Title)
		if chapterTitle == "" {
			chapterTitle = strings.TrimSpace(item.Chapter.Title)
		}
		if chapterTitle == "" {
			chapterTitle = fmt.Sprintf("第%d章", item.Chapter.Index+1)
		}
		b.WriteString(chapterTitle)
		b.WriteString("\n\n")
		wrote := false
		for _, page := range item.Content.Pages {
			text := strings.TrimSpace(dom.ParagraphText(page.HTML, page.BaseURL))
			if text == "" {
				continue
			}
			for _, line := range strings.Split(text, "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				b.WriteString("\u3000\u3000")
				b.WriteString(line)
				b.WriteString("\n")
			}
			wrote = true
		}
		if !wrote {
			return Report{}, fmt.Errorf("章节《%s》没有可导出的文字", chapterTitle)
		}
		b.WriteString("\n")
	}
	content := []byte(b.String())
	content = []byte(strings.ReplaceAll(string(content), "\r\n", "\n"))
	if opts.BOM {
		content = append([]byte{0xEF, 0xBB, 0xBF}, content...)
	}
	path := filepath.Join(dir, BookFileName(book, ".txt"))
	if err := WriteFileAtomic(path, content); err != nil {
		return Report{}, err
	}
	report, err := reportFromFile(path, len(items))
	if err != nil {
		return Report{}, err
	}
	return report, nil
}
