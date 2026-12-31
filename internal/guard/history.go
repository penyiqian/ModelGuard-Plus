package guard

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
)

// History is independent from the control journal. Failure to write analytics
// must never prevent recording a pause, a recovery or a request reservation.
type history struct {
	db      *sql.DB
	windows map[int]*window
	cached  json.RawMessage
	hour    int64
	failed  bool
}

type summary struct {
	Total   int   `json:"total"`
	Passed  int   `json:"passed"`
	Latency int64 `json:"latency_ms"`
}

type window struct {
	Trend    []summary          `json:"trend"`
	Accounts map[int64]*summary `json:"accounts"`
	Causes   map[string]int     `json:"causes"`
	Models   map[string]int     `json:"models"`
}

func (s *Store) openHistory() error {
	h := &s.history
	if h.db != nil {
		return nil
	}
	uri := url.URL{Scheme: "file", Path: filepath.Join(s.dir, "history.db")}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS rounds (
 hour INTEGER, account INTEGER, cause TEXT, model TEXT, rounds INTEGER, latency INTEGER,
 PRIMARY KEY(hour,account,cause,model)) WITHOUT ROWID`)
	if err != nil {
		db.Close()
		return err
	}
	h.db = db
	return nil
}

func (s *Store) logRound(r *Record, start time.Time) {
	h := &s.history
	h.cached = nil
	r.Latency = time.Since(start).Milliseconds()
	model := ""
	if r.Analysis != nil && r.Analysis.Used >= 3 {
		model = r.Analysis.Predicted
	}
	if err := s.openHistory(); err != nil {
		h.failed = true
		return
	}
	hour := time.Now().Unix() / 3600
	_, err := h.db.Exec(`INSERT INTO rounds VALUES(?,?,?,?,1,?)
 ON CONFLICT(hour,account,cause,model) DO UPDATE SET rounds=rounds+1, latency=latency+excluded.latency`, hour, r.AccountID, r.Category, model, r.Latency)
	h.failed = err != nil
	if err == nil && h.hour == hour {
		for _, w := range h.windows {
			w.add(len(w.Trend)-1, r.AccountID, r.Category, model, 1, r.Latency)
		}
	} else {
		h.windows = nil
	}
}

func (s *Store) analytics(now time.Time) json.RawMessage {
	h := &s.history
	hour := now.Unix() / 3600
	if h.windows != nil && h.hour == hour {
		if h.cached == nil {
			h.cached, _ = json.Marshal(h.windows)
		}
		return h.cached
	}
	unavailable := json.RawMessage(`{"error":"历史统计不可用，请检查数据目录和磁盘空间"}`)
	if s.lock == nil || h.failed || s.openHistory() != nil {
		return unavailable
	}
	if h.hour != hour {
		if _, err := h.db.Exec("DELETE FROM rounds WHERE hour < ?", hour-719); err != nil {
			return unavailable
		}
	}
	rows, err := h.db.Query("SELECT hour,account,cause,model,rounds,latency FROM rounds WHERE hour BETWEEN ? AND ?", hour-719, hour)
	if err != nil {
		return unavailable
	}
	defer rows.Close()
	windows := map[int]*window{}
	for _, hours := range []int{24, 168, 720} {
		size := hours / 24
		if hours == 24 {
			size = 24
		}
		windows[hours] = &window{make([]summary, size), map[int64]*summary{}, map[string]int{}, map[string]int{}}
	}
	for rows.Next() {
		var at, id, latency int64
		var count int
		var cause, model string
		if rows.Scan(&at, &id, &cause, &model, &count, &latency) != nil {
			return unavailable
		}
		for hours, w := range windows {
			offset := hours - 1 - int(hour-at)
			if offset < 0 {
				continue
			}
			if hours != 24 {
				offset /= 24
			}
			w.add(offset, id, cause, model, count, latency)
		}
	}
	if rows.Err() != nil {
		return unavailable
	}
	h.windows = windows
	h.hour = hour
	h.cached, _ = json.Marshal(windows)
	return h.cached
}

func (w *window) add(offset int, id int64, cause, model string, count int, latency int64) {
	if w.Accounts[id] == nil {
		w.Accounts[id] = &summary{}
	}
	for _, item := range []*summary{w.Accounts[id], &w.Trend[offset]} {
		item.Total += count
		item.Latency += latency
		if cause == "" {
			item.Passed += count
		}
	}
	if cause != "" {
		w.Causes[cause] += count
	}
	if model != "" {
		w.Models[model] += count
	}
}
