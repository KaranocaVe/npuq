package scheduler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	_ "modernc.org/sqlite"
)

type identity struct {
	BootID    string
	PID       int
	StartTime uint64
}

type record struct {
	api.Job
	Dir             string
	Process         identity
	CancelRequested bool
	Quiescent       bool
}

type store struct{ *sql.DB }

func openStore(dir string) (*store, error) {
	db, err := sql.Open("sqlite", filepath.Join(dir, "queue.sqlite"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA synchronous=FULL;
		PRAGMA foreign_keys=ON;
		CREATE TABLE IF NOT EXISTS jobs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			uid INTEGER NOT NULL,
			request_id TEXT,
			state TEXT NOT NULL,
			record BLOB NOT NULL,
			UNIQUE(uid, request_id)
		);
		CREATE INDEX IF NOT EXISTS jobs_state_id ON jobs(state, id);
		CREATE INDEX IF NOT EXISTS jobs_finished_at ON jobs(unixepoch(json_extract(CAST(record AS TEXT), '$.finished_at'), 'subsec'));
		CREATE INDEX IF NOT EXISTS jobs_started_at ON jobs(unixepoch(json_extract(CAST(record AS TEXT), '$.started_at'), 'subsec'));
		CREATE TABLE IF NOT EXISTS reservations (
			card INTEGER PRIMARY KEY,
			job INTEGER NOT NULL REFERENCES jobs(id)
		);
		CREATE INDEX IF NOT EXISTS reservations_job ON reservations(job);`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize queue database: %w", err)
	}
	return &store{db}, nil
}

func scanRecord(row interface{ Scan(...any) error }) (record, error) {
	var data []byte
	if err := row.Scan(&data); err != nil {
		return record{}, err
	}
	var r record
	err := json.Unmarshal(data, &r)
	return r, err
}

func (s *store) insert(uid uint32, owner string, spec api.Submit) (record, error) {
	tx, err := s.Begin()
	if err != nil {
		return record{}, err
	}
	defer tx.Rollback()
	var requestID any
	if spec.RequestID != "" {
		requestID = spec.RequestID
		prior, err := scanRecord(tx.QueryRow("SELECT record FROM jobs WHERE uid=? AND request_id=?", uid, requestID))
		switch {
		case err == nil:
			old := prior.Spec
			if old.Cards != spec.Cards || !slices.Equal(old.Devices, spec.Devices) ||
				old.Mode != spec.Mode || old.TimeLimit != spec.TimeLimit || old.EnvScript != spec.EnvScript ||
				old.NoEnv != spec.NoEnv || old.Dir != spec.Dir || !slices.Equal(old.Argv, spec.Argv) {
				return record{}, errors.New("request ID already used with different job parameters")
			}
			return prior, nil
		case !errors.Is(err, sql.ErrNoRows):
			return record{}, err
		}
	}
	result, err := tx.Exec("INSERT INTO jobs(uid,request_id,state,record) VALUES(?,?,?,?)", uid, requestID, api.Queued, []byte("{}"))
	if err != nil {
		return record{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return record{}, err
	}
	cards := spec.Cards
	if len(spec.Devices) > 0 {
		cards = len(spec.Devices)
	}
	r := record{Job: api.Job{ID: id, UID: uid, Owner: owner, State: api.Queued, Cards: cards, Requested: spec.Devices, SubmittedAt: time.Now().UTC(), Spec: &spec}}
	if err := writeRecord(tx, r); err != nil {
		return record{}, err
	}
	return r, tx.Commit()
}

func (s *store) get(id int64) (record, error) {
	return scanRecord(s.QueryRow("SELECT record FROM jobs WHERE id=?", id))
}

func (s *store) head() (record, error) {
	return scanRecord(s.QueryRow("SELECT record FROM jobs WHERE state='queued' ORDER BY id LIMIT 1"))
}

func (s *store) list(query string) ([]record, error) {
	items := []record{}
	rows, err := s.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	return items, rows.Err()
}

func (s *store) queue() ([]record, error) {
	return s.list("SELECT record FROM jobs WHERE state IN ('queued','starting','running') OR id IN (SELECT job FROM reservations) ORDER BY id")
}

func (s *store) queueStats(now time.Time) (*api.QueueStats, error) {
	since := float64(now.Add(-24*time.Hour).UnixMilli()) / 1000
	until := float64(now.UnixMilli()) / 1000
	var stats api.QueueStats
	err := s.QueryRow(`
		SELECT count(*) FILTER (WHERE state = 'succeeded'),
		       count(*) FILTER (WHERE state = 'failed'),
		       count(*) FILTER (WHERE state = 'cancelled'),
		       count(*) FILTER (WHERE state = 'timed_out'),
		       count(*) FILTER (WHERE state = 'lost')
		FROM jobs
		WHERE unixepoch(json_extract(CAST(record AS TEXT), '$.finished_at'), 'subsec') BETWEEN ? AND ?`,
		since, until,
	).Scan(&stats.Succeeded, &stats.Failed, &stats.Cancelled, &stats.TimedOut, &stats.Lost)
	if err != nil {
		return nil, err
	}
	var waitSeconds float64
	err = s.QueryRow(`
		WITH starts AS (
			SELECT unixepoch(json_extract(CAST(record AS TEXT), '$.started_at'), 'subsec') AS started,
			       unixepoch(json_extract(CAST(record AS TEXT), '$.submitted_at'), 'subsec') AS submitted
			FROM jobs
			WHERE unixepoch(json_extract(CAST(record AS TEXT), '$.started_at'), 'subsec') BETWEEN ? AND ?
		)
		SELECT count(*), coalesce(avg(started - submitted), 0)
		FROM starts WHERE started >= submitted`, since, until,
	).Scan(&stats.Started, &waitSeconds)
	if err != nil {
		return nil, err
	}
	stats.MeanWait = (time.Duration(waitSeconds * float64(time.Second))).Round(time.Millisecond)
	return &stats, nil
}

func (s *store) held() ([]record, error) {
	return s.list("SELECT record FROM jobs WHERE id IN (SELECT job FROM reservations) ORDER BY id")
}

func (s *store) reservations() (map[int]int64, error) {
	result := make(map[int]int64)
	rows, err := s.Query("SELECT card, job FROM reservations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var card int
		var job int64
		if err := rows.Scan(&card, &job); err != nil {
			return nil, err
		}
		result[card] = job
	}
	return result, rows.Err()
}

func writeRecord(db interface {
	Exec(string, ...any) (sql.Result, error)
}, r record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = db.Exec("UPDATE jobs SET state=?, record=? WHERE id=?", r.State, data, r.ID)
	return err
}

func (s *store) save(r record) error { return writeRecord(s, r) }

func (s *store) reserve(r record) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, card := range r.Devices {
		if _, err := tx.Exec("INSERT INTO reservations(card,job) VALUES(?,?)", card, r.ID); err != nil {
			return err
		}
	}
	if err := writeRecord(tx, r); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) finish(r record, release bool) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeRecord(tx, r); err != nil {
		return err
	}
	if release {
		if _, err := tx.Exec("DELETE FROM reservations WHERE job=?", r.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
