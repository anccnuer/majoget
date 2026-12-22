package jobs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"legado-tui/internal/config"
	"legado-tui/internal/netx"
	"legado-tui/internal/sourceclient"
	"legado-tui/internal/store"
)

// Manager runs a single download worker. Multiple tasks can be queued; the
// worker takes them in creation order. A single worker keeps chapter
// concurrency predictable and makes pause/cancel deterministic.
type Manager struct {
	store     *store.Store
	cacheDir  string
	sourceDir string
	limiter   *netx.Limiter

	mu           sync.Mutex
	settings     config.Settings
	queue        chan struct{}
	stop         chan struct{}
	done         chan struct{}
	activeID     int64
	activeCancel context.CancelFunc
	desired      map[int64]string
	closed       bool
	started      bool
}

func NewManager(st *store.Store, cacheDir, sourceDir string, settings config.Settings, limiter *netx.Limiter) *Manager {
	return &Manager{
		store: st, cacheDir: cacheDir, sourceDir: sourceDir, limiter: limiter, settings: settings,
		queue: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}), desired: map[int64]string{},
	}
}

func (m *Manager) Start() {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()
	go m.loop()
}

func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	if m.activeID != 0 && m.activeCancel != nil {
		m.desired[m.activeID] = store.TaskPaused
		m.activeCancel()
	}
	started := m.started
	m.mu.Unlock()
	if started {
		close(m.stop)
		<-m.done
	}
}

func (m *Manager) SetSettings(settings config.Settings) {
	m.mu.Lock()
	m.settings = settings
	m.mu.Unlock()
	sourceclient.ApplyLimiterPolicy(m.limiter, settings)
}

func (m *Manager) Settings() config.Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

func (m *Manager) notify() {
	select {
	case m.queue <- struct{}{}:
	default:
	}
}

// Enqueue wakes the worker for a task already persisted with status queued.
func (m *Manager) Enqueue(id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("下载管理器已关闭")
	}
	task, err := m.store.GetTask(id)
	if err != nil {
		return err
	}
	if task.Status != store.TaskQueued {
		return fmt.Errorf("任务当前状态为 %s，不能入队", task.Status)
	}
	m.notify()
	return nil
}

func (m *Manager) Pause(id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activeID == id {
		m.desired[id] = store.TaskPaused
		if m.activeCancel != nil {
			m.activeCancel()
		}
		return nil
	}
	task, err := m.store.GetTask(id)
	if err != nil {
		return err
	}
	switch task.Status {
	case store.TaskPaused:
		return nil
	case store.TaskQueued:
		task.Status = store.TaskPaused
		task.Error = "已暂停"
		task.Activity = store.TaskActivity{}
		resetRunningChapters(task)
		return m.store.UpdateTask(task)
	default:
		return fmt.Errorf("任务当前状态为 %s，不能暂停", task.Status)
	}
}

// Resume puts a paused, canceled or failed task back in the queue. Failed
// chapters and interrupted runs are retried; completed chapter caches remain.
func (m *Manager) Resume(id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("下载管理器已关闭")
	}
	var task *store.Task
	var err error
	if m.activeID == id {
		// A task is recorded as failed at the end of execute, just before the
		// worker clears activeID. Allow an immediate retry in that window; the
		// worker will pick the re-queued task on its next loop iteration.
		task, err = m.store.GetTask(id)
		if err != nil {
			return err
		}
		if task.Status != store.TaskFailed {
			return errors.New("任务正在停止，请稍候再试")
		}
	} else {
		task, err = m.store.GetTask(id)
		if err != nil {
			return err
		}
	}
	switch task.Status {
	case store.TaskDone:
		return errors.New("任务已完成")
	case store.TaskRunning, store.TaskQueued:
		return errors.New("任务已在运行或排队")
	}
	for i := range task.Chapters {
		if task.Chapters[i].Status == store.ChapterFailed || task.Chapters[i].Status == store.ChapterRunning {
			task.Chapters[i].Status = store.ChapterPending
			task.Chapters[i].Error = ""
			task.Chapters[i].ErrorKind = ""
			task.Chapters[i].Attempts = 0
		}
	}
	task.Status = store.TaskQueued
	task.Error = ""
	task.Activity = store.TaskActivity{}
	if err := m.store.UpdateTask(task); err != nil {
		return err
	}
	m.notify()
	return nil
}

func (m *Manager) Cancel(id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activeID == id {
		m.desired[id] = store.TaskCanceled
		if m.activeCancel != nil {
			m.activeCancel()
		}
		return nil
	}
	task, err := m.store.GetTask(id)
	if err != nil {
		return err
	}
	switch task.Status {
	case store.TaskCanceled:
		return nil
	case store.TaskDone:
		return errors.New("任务已完成，不能取消")
	}
	task.Status = store.TaskCanceled
	task.Error = "已取消，可继续"
	task.Activity = store.TaskActivity{}
	resetRunningChapters(task)
	return m.store.UpdateTask(task)
}

// DeleteTask removes a finished, failed or canceled task and its chapter
// cache. Exported TXT/EPUB files are never touched. Active, queued and paused
// tasks cannot be removed because they may still be resumed.
func (m *Manager) DeleteTask(id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activeID == id {
		return errors.New("任务仍在收尾，请稍候再试")
	}
	task, err := m.store.GetTask(id)
	if err != nil {
		return err
	}
	switch task.Status {
	case store.TaskRunning, store.TaskQueued, store.TaskPaused:
		return fmt.Errorf("任务当前状态为 %s，请先取消或等待完成", taskStatusText(task.Status))
	}
	if err := m.store.DeleteTask(id); err != nil {
		return fmt.Errorf("删除任务记录失败: %w", err)
	}
	cacheDir := filepath.Join(m.cacheDir, "tasks", strconv.FormatInt(id, 10))
	if err := os.RemoveAll(cacheDir); err != nil {
		return fmt.Errorf("任务记录已删除，但清理章节缓存失败: %w", err)
	}
	return nil
}

func taskStatusText(status string) string {
	switch status {
	case store.TaskQueued:
		return "排队中"
	case store.TaskRunning:
		return "运行中"
	case store.TaskPaused:
		return "已暂停"
	case store.TaskDone:
		return "已完成"
	case store.TaskFailed:
		return "失败"
	case store.TaskCanceled:
		return "已取消"
	default:
		return status
	}
}

func resetRunningChapters(task *store.Task) {
	for i := range task.Chapters {
		if task.Chapters[i].Status == store.ChapterRunning {
			task.Chapters[i].Status = store.ChapterPending
			task.Chapters[i].Error = ""
			task.Chapters[i].ErrorKind = ""
		}
	}
}

func (m *Manager) loop() {
	defer close(m.done)
	for {
		select {
		case <-m.stop:
			return
		case <-m.queue:
		}
		for {
			m.mu.Lock()
			if m.closed {
				m.mu.Unlock()
				return
			}
			task, err := m.store.NextQueuedTask()
			if err != nil {
				m.mu.Unlock()
				break
			}
			ctx, cancel := context.WithCancel(context.Background())
			m.activeID = task.ID
			m.activeCancel = cancel
			m.desired[task.ID] = ""
			settings := m.settings
			m.mu.Unlock()

			task.Status = store.TaskRunning
			task.Error = ""
			task.Activity = store.TaskActivity{}
			_ = m.store.UpdateTask(task)

			runErr := m.execute(ctx, task, settings)
			interrupted := ctx.Err() != nil
			cancel()

			m.mu.Lock()
			desired := m.desired[task.ID]
			delete(m.desired, task.ID)
			m.activeID = 0
			m.activeCancel = nil
			closed := m.closed
			m.mu.Unlock()

			if interrupted || desired != "" {
				if desired == "" && closed {
					desired = store.TaskPaused
				}
				m.finalizeInterrupted(task, desired)
			} else if runErr != nil {
				_ = markTaskFailed(m.store, task, runErr.Error())
			}
			if closed {
				return
			}
		}
	}
}

func (m *Manager) finalizeInterrupted(task *store.Task, desired string) {
	if task.Status == store.TaskDone {
		return
	}
	resetRunningChapters(task)
	task.Activity = store.TaskActivity{}
	if desired == store.TaskCanceled {
		task.Status = store.TaskCanceled
		task.Error = "已取消，可继续"
	} else {
		task.Status = store.TaskPaused
		task.Error = "已暂停，可继续"
	}
	_ = m.store.UpdateTask(task)
}
