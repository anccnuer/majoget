package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"legado-tui/internal/netx"
	"legado-tui/internal/source"
)

var ErrNotFound = errors.New("记录不存在")

type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS manual_sources (
	url TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	raw TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS source_state (
	source_url TEXT PRIMARY KEY,
	enabled INTEGER,
	cookies TEXT NOT NULL DEFAULT '[]',
	variable TEXT NOT NULL DEFAULT '',
	source_kv TEXT NOT NULL DEFAULT '{}',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS tasks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	source_url TEXT NOT NULL,
	source_json TEXT NOT NULL,
	book_json TEXT NOT NULL,
	chapters_json TEXT NOT NULL,
	formats_txt INTEGER NOT NULL DEFAULT 0,
	formats_epub INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL,
	error TEXT NOT NULL DEFAULT '',
	output_txt TEXT NOT NULL DEFAULT '',
	output_epub TEXT NOT NULL DEFAULT '',
	warnings_json TEXT NOT NULL DEFAULT '[]',
	export_options_json TEXT NOT NULL DEFAULT '',
	attempted_sources_json TEXT NOT NULL DEFAULT '[]',
	activity_json TEXT NOT NULL DEFAULT '{}',
	chapter_count INTEGER NOT NULL DEFAULT 0,
	done_count INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status, id);
CREATE TABLE IF NOT EXISTS search_history (
	query TEXT PRIMARY KEY,
	used_at INTEGER NOT NULL
);
`

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
		"PRAGMA foreign_keys = ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("初始化数据库失败: %w", err)
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化数据表失败: %w", err)
	}
	if err := ensureColumn(db, "tasks", "export_options_json", "TEXT NOT NULL DEFAULT ''"); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "tasks", "attempted_sources_json", "TEXT NOT NULL DEFAULT '[]'"); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "tasks", "activity_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "source_state", "source_kv", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// ensureColumn applies additive migrations for databases created by older
// versions. SQLite has no ADD COLUMN IF NOT EXISTS, so inspect table_info first.
func ensureColumn(db *sql.DB, table, column, definition string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return fmt.Errorf("读取数据表结构失败: %w", err)
	}
	found := false
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if found {
		return nil
	}
	if _, err := db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition); err != nil {
		return fmt.Errorf("升级数据表 %s 失败: %w", table, err)
	}
	return nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func unixMilli(t time.Time) int64 { return t.UnixMilli() }

func fromUnixMilli(value int64) time.Time { return time.UnixMilli(value) }

type ManualSource struct {
	URL       string
	Name      string
	Source    *source.BookSource
	Raw       []byte
	UpdatedAt time.Time
}

type SourceState struct {
	SourceURL string
	Enabled   *bool
	Cookies   []netx.CookieRecord
	Variable  string
	SourceKV  map[string]string
}
