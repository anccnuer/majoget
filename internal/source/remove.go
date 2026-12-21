package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// RemoveReport summarizes a source-directory cleanup.
type RemoveReport struct {
	Removed      int      // book source entries removed
	FilesChanged []string // files rewritten because only some entries were removed
	FilesDeleted []string // files deleted because no entries were left
	Issues       []Issue  // files that could not be read or rewritten
}

// RemoveFromDir deletes every book source whose bookSourceUrl is in urls from
// the top-level .json files of dir. A file holding only those sources is
// deleted; a file holding others is rewritten without the removed entries.
// Unreadable files are reported as issues and left untouched.
func RemoveFromDir(dir string, urls map[string]bool) (RemoveReport, error) {
	report := RemoveReport{}
	if len(urls) == 0 {
		return report, nil
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return report, err
	}
	entries, err := os.ReadDir(absolute)
	if err != nil {
		return report, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		path := filepath.Join(absolute, entry.Name())
		data, err := readFileLimited(path, maxSourceFileBytes)
		if err != nil {
			report.Issues = append(report.Issues, Issue{
				File: entry.Name(), Index: -1, Kind: IssueFile, Message: err.Error(),
			})
			continue
		}
		data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
		items, err := splitSourceDocument(data)
		if err != nil {
			report.Issues = append(report.Issues, Issue{
				File: entry.Name(), Index: -1, Kind: IssueFile, Message: err.Error(),
			})
			continue
		}
		arrayDocument := isJSONArray(data)
		kept := make([]json.RawMessage, 0, len(items))
		removed := 0
		for i, item := range items {
			var probe struct {
				BookSourceURL string `json:"bookSourceUrl"`
			}
			if err := json.Unmarshal(item, &probe); err != nil {
				index := i
				if !arrayDocument {
					index = -1
				}
				report.Issues = append(report.Issues, Issue{
					File: entry.Name(), Index: index, Kind: IssueEntry,
					Message: fmt.Sprintf("JSON 解析失败: %v", err),
				})
				kept = append(kept, item)
				continue
			}
			if urls[strings.TrimSpace(probe.BookSourceURL)] {
				removed++
				continue
			}
			kept = append(kept, item)
		}
		if removed == 0 {
			continue
		}
		if len(kept) == 0 {
			if err := os.Remove(path); err != nil {
				report.Issues = append(report.Issues, Issue{
					File: entry.Name(), Index: -1, Kind: IssueFile,
					Message: fmt.Sprintf("删除文件失败: %v", err),
				})
				continue
			}
			report.Removed += removed
			report.FilesDeleted = append(report.FilesDeleted, entry.Name())
			continue
		}
		var output []byte
		if arrayDocument {
			output, err = json.MarshalIndent(kept, "", "  ")
			if err == nil {
				output = append(output, '\n')
			}
		} else {
			output = append(kept[0], '\n')
		}
		if err == nil {
			err = writeFileAtomic(path, output, entry)
		}
		if err != nil {
			report.Issues = append(report.Issues, Issue{
				File: entry.Name(), Index: -1, Kind: IssueFile,
				Message: fmt.Sprintf("改写文件失败: %v", err),
			})
			continue
		}
		report.Removed += removed
		report.FilesChanged = append(report.FilesChanged, entry.Name())
	}
	return report, nil
}

// writeFileAtomic writes through a temporary file in the same directory so a
// failed write cannot leave a half-written source file behind.
func writeFileAtomic(path string, data []byte, entry fs.DirEntry) error {
	info, err := entry.Info()
	mode := fs.FileMode(0o644)
	if err == nil {
		mode = info.Mode().Perm()
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".legado-remove-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Chmod(mode); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
