package store

import (
	"strings"
	"time"
)

// AddSearchHistory records a keyword and moves it to the front of the history.
// The history is capped so the database cannot grow without bound.
func (s *Store) AddSearchHistory(query string) error {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	now := unixMilli(time.Now())
	if _, err := s.db.Exec(
		`INSERT INTO search_history(query, used_at) VALUES(?, ?)
		 ON CONFLICT(query) DO UPDATE SET used_at = excluded.used_at`,
		query, now,
	); err != nil {
		return err
	}
	_, err := s.db.Exec(
		`DELETE FROM search_history WHERE query NOT IN (
			SELECT query FROM search_history ORDER BY used_at DESC, query LIMIT 50
		)`,
	)
	return err
}

// SearchHistory returns recent search keywords, newest first.
func (s *Store) SearchHistory(limit int) ([]string, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT query FROM search_history ORDER BY used_at DESC, query LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var query string
		if err := rows.Scan(&query); err != nil {
			return nil, err
		}
		out = append(out, query)
	}
	return out, rows.Err()
}
