package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const taskColumns = `id, source_url, source_json, book_json, chapters_json, formats_txt, formats_epub,
	status, error, output_txt, output_epub, warnings_json, export_options_json, attempted_sources_json, activity_json,
	chapter_count, done_count, created_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTask(scanner rowScanner) (*Task, error) {
	var (
		task                                                                Task
		sourceJSON, bookJSON, chaptersJSON, warningsJSON, exportOptionsJSON string
		attemptedSourcesJSON, activityJSON                                  string
		txt, epub, chapterCount, doneCount                                  int
		createdAt, updatedAt                                                int64
	)
	err := scanner.Scan(
		&task.ID, &task.SourceURL, &sourceJSON, &bookJSON, &chaptersJSON,
		&txt, &epub, &task.Status, &task.Error, &task.OutputTXT, &task.OutputEPUB,
		&warningsJSON, &exportOptionsJSON, &attemptedSourcesJSON, &activityJSON,
		&chapterCount, &doneCount, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	task.SourceJSON = []byte(sourceJSON)
	if err := json.Unmarshal([]byte(bookJSON), &task.Book); err != nil {
		return nil, fmt.Errorf("任务 %d 的书籍数据损坏: %w", task.ID, err)
	}
	if err := json.Unmarshal([]byte(chaptersJSON), &task.Chapters); err != nil {
		return nil, fmt.Errorf("任务 %d 的章节数据损坏: %w", task.ID, err)
	}
	if warningsJSON != "" {
		_ = json.Unmarshal([]byte(warningsJSON), &task.Warnings)
	}
	if attemptedSourcesJSON != "" {
		_ = json.Unmarshal([]byte(attemptedSourcesJSON), &task.AttemptedSources)
	}
	if activityJSON != "" {
		_ = json.Unmarshal([]byte(activityJSON), &task.Activity)
	}
	if exportOptionsJSON != "" {
		var options ExportOptions
		if err := json.Unmarshal([]byte(exportOptionsJSON), &options); err != nil {
			return nil, fmt.Errorf("任务 %d 的导出参数损坏: %w", task.ID, err)
		}
		task.ExportOptions = &options
	}
	task.Formats = Formats{TXT: txt != 0, EPUB: epub != 0}
	task.ChapterCount = chapterCount
	task.DoneCount = doneCount
	task.CreatedAt = fromUnixMilli(createdAt)
	task.UpdatedAt = fromUnixMilli(updatedAt)
	return &task, nil
}

func (s *Store) InsertTask(task *Task) error {
	if task == nil {
		return errors.New("空任务")
	}
	if task.Status == "" {
		task.Status = TaskQueued
	}
	for i := range task.Chapters {
		if task.Chapters[i].Status == "" {
			task.Chapters[i].Status = ChapterPending
		}
	}
	task.RefreshCounts()
	now := time.Now()
	task.CreatedAt, task.UpdatedAt = now, now
	bookJSON, err := json.Marshal(task.Book)
	if err != nil {
		return err
	}
	chaptersJSON, err := json.Marshal(task.Chapters)
	if err != nil {
		return err
	}
	warningsJSON, err := json.Marshal(nonNilWarnings(task.Warnings))
	if err != nil {
		return err
	}
	exportOptionsJSON, err := encodeExportOptions(task.ExportOptions)
	if err != nil {
		return err
	}
	attemptedSourcesJSON, err := json.Marshal(nonNilStrings(task.AttemptedSources))
	if err != nil {
		return fmt.Errorf("序列化换源记录失败: %w", err)
	}
	activityJSON, err := json.Marshal(task.Activity)
	if err != nil {
		return fmt.Errorf("序列化任务活动失败: %w", err)
	}
	result, err := s.db.Exec(`
		INSERT INTO tasks(source_url, source_json, book_json, chapters_json, formats_txt, formats_epub,
			status, error, output_txt, output_epub, warnings_json, export_options_json, attempted_sources_json, activity_json,
			chapter_count, done_count, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		task.SourceURL, string(task.SourceJSON), string(bookJSON), string(chaptersJSON),
		boolInt(task.Formats.TXT), boolInt(task.Formats.EPUB), task.Status, task.Error,
		task.OutputTXT, task.OutputEPUB, string(warningsJSON), exportOptionsJSON, string(attemptedSourcesJSON), string(activityJSON),
		task.ChapterCount, task.DoneCount, unixMilli(task.CreatedAt), unixMilli(task.UpdatedAt))
	if err != nil {
		return fmt.Errorf("创建任务失败: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	task.ID = id
	return nil
}

func (s *Store) UpdateTask(task *Task) error {
	if task == nil || task.ID == 0 {
		return errors.New("任务尚未保存")
	}
	task.RefreshCounts()
	task.UpdatedAt = time.Now()
	bookJSON, err := json.Marshal(task.Book)
	if err != nil {
		return err
	}
	chaptersJSON, err := json.Marshal(task.Chapters)
	if err != nil {
		return err
	}
	warningsJSON, err := json.Marshal(nonNilWarnings(task.Warnings))
	if err != nil {
		return err
	}
	exportOptionsJSON, err := encodeExportOptions(task.ExportOptions)
	if err != nil {
		return err
	}
	attemptedSourcesJSON, err := json.Marshal(nonNilStrings(task.AttemptedSources))
	if err != nil {
		return fmt.Errorf("序列化换源记录失败: %w", err)
	}
	activityJSON, err := json.Marshal(task.Activity)
	if err != nil {
		return fmt.Errorf("序列化任务活动失败: %w", err)
	}
	result, err := s.db.Exec(`
		UPDATE tasks SET source_url=?, source_json=?, book_json=?, chapters_json=?, status=?, error=?, output_txt=?, output_epub=?,
			warnings_json=?, export_options_json=?, attempted_sources_json=?, activity_json=?, chapter_count=?, done_count=?, updated_at=? WHERE id=?`,
		task.SourceURL, string(task.SourceJSON), string(bookJSON),
		string(chaptersJSON), task.Status, task.Error, task.OutputTXT, task.OutputEPUB,
		string(warningsJSON), exportOptionsJSON, string(attemptedSourcesJSON), string(activityJSON), task.ChapterCount, task.DoneCount,
		unixMilli(task.UpdatedAt), task.ID)
	if err != nil {
		return fmt.Errorf("更新任务失败: %w", err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetTask(id int64) (*Task, error) {
	task, err := scanTask(s.db.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return task, err
}

func (s *Store) ListTasks() ([]Task, error) {
	rows, err := s.db.Query(`SELECT ` + taskColumns + ` FROM tasks ORDER BY id DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []Task
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, *task)
	}
	return tasks, rows.Err()
}

func (s *Store) NextQueuedTask() (*Task, error) {
	task, err := scanTask(s.db.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE status = ? ORDER BY id ASC LIMIT 1`, TaskQueued))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return task, err
}

func (s *Store) DeleteTask(id int64) error {
	_, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	return err
}

// RecoverInterrupted turns tasks that were active when the process stopped
// into paused tasks, so a restart never silently drops or automatically
// resumes them.
func (s *Store) RecoverInterrupted() (int, error) {
	tasks, err := s.ListTasks()
	if err != nil {
		return 0, err
	}
	recovered := 0
	for i := range tasks {
		task := &tasks[i]
		if task.Status != TaskRunning && task.Status != TaskQueued {
			continue
		}
		task.Status = TaskPaused
		task.Error = "上次退出时中断，可继续下载"
		task.Activity = TaskActivity{}
		for j := range task.Chapters {
			if task.Chapters[j].Status == ChapterRunning {
				task.Chapters[j].Status = ChapterPending
			}
		}
		if err := s.UpdateTask(task); err != nil {
			return recovered, err
		}
		recovered++
	}
	return recovered, nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func nonNilWarnings(warnings []string) []string {
	if warnings == nil {
		return []string{}
	}
	return warnings
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func encodeExportOptions(options *ExportOptions) (string, error) {
	if options == nil {
		return "", nil
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		return "", fmt.Errorf("序列化导出参数失败: %w", err)
	}
	return string(encoded), nil
}
