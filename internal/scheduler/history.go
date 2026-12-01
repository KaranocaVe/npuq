package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

const (
	finishedAtSQL = "unixepoch(json_extract(CAST(record AS TEXT), '$.finished_at'), 'subsec')"
	startedAtSQL  = "unixepoch(json_extract(CAST(record AS TEXT), '$.started_at'), 'subsec')"
	terminalSQL   = "state IN ('succeeded','failed','cancelled','timed_out','lost')"
)

func (s *store) history(ctx context.Context, uid uint32, query *api.HistoryQuery) (*api.HistoryPage, error) {
	if query == nil {
		query = &api.HistoryQuery{}
	}
	if query.State != "" && !api.Terminal(query.State) {
		return nil, errors.New("history state must be a terminal job state")
	}
	if query.BeforeID < 0 || query.Limit < 0 || query.Limit > 100 {
		return nil, errors.New("invalid history cursor or page size")
	}
	limit := query.Limit
	if limit == 0 {
		limit = 25
	}

	statement := "SELECT record FROM jobs WHERE " + terminalSQL + " AND " + finishedAtSQL + " IS NOT NULL"
	var args []any
	if query.State != "" {
		statement += " AND state = ?"
		args = append(args, query.State)
	}
	if query.Mine {
		statement += " AND uid = ?"
		args = append(args, uid)
	}
	if query.BeforeID > 0 {
		statement += " AND (" + finishedAtSQL + ", id) < ((SELECT " + finishedAtSQL + " FROM jobs WHERE id = ?), ?)"
		args = append(args, query.BeforeID, query.BeforeID)
	}
	statement += " ORDER BY " + finishedAtSQL + " DESC, id DESC LIMIT ?"
	rows, err := s.QueryContext(ctx, statement, append(args, limit+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := &api.HistoryPage{Jobs: make([]api.Job, 0, limit)}
	for rows.Next() {
		if len(page.Jobs) == limit {
			page.NextID = page.Jobs[limit-1].ID
			break
		}
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		r.Spec, r.Message = nil, ""
		page.Jobs = append(page.Jobs, r.Job)
	}
	return page, rows.Err()
}

func statsBounds(query *api.StatsWindow, now time.Time) (time.Time, time.Time, error) {
	if query == nil || query.Days != 1 && query.Days != 7 {
		return time.Time{}, time.Time{}, errors.New("stats window must be 1 or 7 days")
	}
	now = now.UTC().Truncate(time.Millisecond)
	return now.Add(-time.Duration(query.Days) * 24 * time.Hour), now, nil
}

func epochMillisAsSeconds(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

const outcomeCountsSQL = `count(*) FILTER (WHERE state = 'succeeded'),
	count(*) FILTER (WHERE state = 'failed'),
	count(*) FILTER (WHERE state = 'cancelled'),
	count(*) FILTER (WHERE state = 'timed_out'),
	count(*) FILTER (WHERE state = 'lost')`

func (s *store) outcomeTrend(ctx context.Context, uid uint32, query *api.StatsWindow, now time.Time) (*api.OutcomeTrend, error) {
	start, now, err := statsBounds(query, now)
	if err != nil {
		return nil, err
	}
	count, step := 6, 4*time.Hour
	if query.Days == 7 {
		count, step = 7, 24*time.Hour
	}
	trend := &api.OutcomeTrend{Buckets: make([]api.OutcomeBucket, count)}
	for i := range trend.Buckets {
		from := start.Add(time.Duration(i) * step)
		trend.Buckets[i] = api.OutcomeBucket{Start: from, End: from.Add(step)}
	}
	statement := `
		SELECT min(?, CAST(round((` + finishedAtSQL + ` - ?) * 1000) AS INTEGER) / ?) AS bucket,
		       ` + outcomeCountsSQL + `
		FROM jobs
		WHERE ` + finishedAtSQL + ` BETWEEN ? AND ? AND ` + terminalSQL
	args := []any{count - 1, epochMillisAsSeconds(start), step.Milliseconds(), epochMillisAsSeconds(start), epochMillisAsSeconds(now)}
	if query.Mine {
		statement += " AND uid = ?"
		args = append(args, uid)
	}
	rows, err := s.QueryContext(ctx, statement+" GROUP BY bucket", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var counts api.OutcomeCounts
		if err := rows.Scan(&i, &counts.Succeeded, &counts.Failed, &counts.Cancelled, &counts.TimedOut, &counts.Lost); err != nil {
			return nil, err
		}
		trend.Buckets[i].OutcomeCounts = counts
	}
	return trend, rows.Err()
}
