package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"legado-tui/internal/netx"
	"legado-tui/internal/source"
)

func (s *Store) SaveManualSource(raw []byte, src *source.BookSource) error {
	if src == nil || src.BookSourceURL == "" {
		return errors.New("书源缺少 bookSourceUrl")
	}
	_, err := s.db.Exec(`
		INSERT INTO manual_sources(url, name, raw, updated_at) VALUES(?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET name=excluded.name, raw=excluded.raw, updated_at=excluded.updated_at`,
		src.BookSourceURL, src.BookSourceName, string(raw), unixMilli(time.Now()))
	if err != nil {
		return fmt.Errorf("保存书源失败: %w", err)
	}
	return nil
}

func (s *Store) DeleteManualSource(url string) error {
	_, err := s.db.Exec(`DELETE FROM manual_sources WHERE url = ?`, url)
	if err != nil {
		return fmt.Errorf("删除书源失败: %w", err)
	}
	return nil
}

func (s *Store) ListManualSources() ([]ManualSource, error) {
	rows, err := s.db.Query(`SELECT url, name, raw, updated_at FROM manual_sources ORDER BY name, url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ManualSource
	for rows.Next() {
		var item ManualSource
		var raw string
		var updated int64
		if err := rows.Scan(&item.URL, &item.Name, &raw, &updated); err != nil {
			return nil, err
		}
		parsed, parseErr := source.ParseSingleObject([]byte(raw))
		if parseErr != nil {
			continue
		}
		item.Source = parsed
		item.Raw = []byte(raw)
		item.UpdatedAt = fromUnixMilli(updated)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) SetSourceEnabled(sourceURL string, enabled *bool) error {
	var value any
	if enabled != nil {
		if *enabled {
			value = 1
		} else {
			value = 0
		}
	}
	_, err := s.db.Exec(`
		INSERT INTO source_state(source_url, enabled, cookies, variable, updated_at) VALUES(?, ?, '[]', '', ?)
		ON CONFLICT(source_url) DO UPDATE SET enabled=excluded.enabled, updated_at=excluded.updated_at`,
		sourceURL, value, unixMilli(time.Now()))
	if err != nil {
		return fmt.Errorf("保存启用状态失败: %w", err)
	}
	return nil
}

func (s *Store) SaveCookies(sourceURL string, cookies []netx.CookieRecord) error {
	if cookies == nil {
		cookies = []netx.CookieRecord{}
	}
	encoded, err := json.Marshal(cookies)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO source_state(source_url, enabled, cookies, variable, updated_at) VALUES(?, NULL, ?, '', ?)
		ON CONFLICT(source_url) DO UPDATE SET cookies=excluded.cookies, updated_at=excluded.updated_at`,
		sourceURL, string(encoded), unixMilli(time.Now()))
	if err != nil {
		return fmt.Errorf("保存 Cookie 失败: %w", err)
	}
	return nil
}

func (s *Store) SaveVariable(sourceURL, variable string) error {
	_, err := s.db.Exec(`
		INSERT INTO source_state(source_url, enabled, cookies, variable, updated_at) VALUES(?, NULL, '[]', ?, ?)
		ON CONFLICT(source_url) DO UPDATE SET variable=excluded.variable, updated_at=excluded.updated_at`,
		sourceURL, variable, unixMilli(time.Now()))
	if err != nil {
		return fmt.Errorf("保存书源变量失败: %w", err)
	}
	return nil
}

func (s *Store) SaveSourceKV(sourceURL string, values map[string]string) error {
	if values == nil {
		values = map[string]string{}
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO source_state(source_url, enabled, cookies, variable, source_kv, updated_at) VALUES(?, NULL, '[]', '', ?, ?)
		ON CONFLICT(source_url) DO UPDATE SET source_kv=excluded.source_kv, updated_at=excluded.updated_at`,
		sourceURL, string(encoded), unixMilli(time.Now()))
	if err != nil {
		return fmt.Errorf("保存书源键值变量失败: %w", err)
	}
	return nil
}

func (s *Store) GetSourceState(sourceURL string) (SourceState, error) {
	state := SourceState{SourceURL: sourceURL, Cookies: []netx.CookieRecord{}, SourceKV: map[string]string{}}
	var enabled sql.NullBool
	var cookiesJSON, variable, sourceKV string
	err := s.db.QueryRow(`SELECT enabled, cookies, variable, source_kv FROM source_state WHERE source_url = ?`, sourceURL).
		Scan(&enabled, &cookiesJSON, &variable, &sourceKV)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if enabled.Valid {
		value := enabled.Bool
		state.Enabled = &value
	}
	state.Variable = variable
	if cookiesJSON != "" {
		_ = json.Unmarshal([]byte(cookiesJSON), &state.Cookies)
	}
	if sourceKV != "" {
		_ = json.Unmarshal([]byte(sourceKV), &state.SourceKV)
	}
	if state.SourceKV == nil {
		state.SourceKV = map[string]string{}
	}
	return state, nil
}

func (s *Store) ListSourceStates() (map[string]SourceState, error) {
	rows, err := s.db.Query(`SELECT source_url, enabled, cookies, variable, source_kv FROM source_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SourceState{}
	for rows.Next() {
		var state SourceState
		var enabled sql.NullBool
		var cookiesJSON, sourceKV string
		if err := rows.Scan(&state.SourceURL, &enabled, &cookiesJSON, &state.Variable, &sourceKV); err != nil {
			return nil, err
		}
		if enabled.Valid {
			value := enabled.Bool
			state.Enabled = &value
		}
		state.Cookies = []netx.CookieRecord{}
		if cookiesJSON != "" {
			_ = json.Unmarshal([]byte(cookiesJSON), &state.Cookies)
		}
		state.SourceKV = map[string]string{}
		if sourceKV != "" {
			_ = json.Unmarshal([]byte(sourceKV), &state.SourceKV)
		}
		out[state.SourceURL] = state
	}
	return out, rows.Err()
}
