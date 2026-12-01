package scheduler

import (
	"context"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

func (s *store) cardStats(ctx context.Context, uid uint32, query *api.StatsWindow, now time.Time) (*api.CardStats, error) {
	start, end, err := statsBounds(query, now)
	if err != nil {
		return nil, err
	}
	from, until := epochMillisAsSeconds(start), epochMillisAsSeconds(end)

	// A finished multi-device job contributes once to each assigned device.
	// Running jobs contribute time up to the end of the window.
	statement := `
		WITH activity AS (
			SELECT state, ` + startedAtSQL + ` AS started, ` + finishedAtSQL + ` AS ended, record
			FROM jobs
			WHERE ` + terminalSQL + ` AND ` + finishedAtSQL + ` BETWEEN ?1 AND ?2
			  AND (?3 = 0 OR uid = ?4)
			UNION ALL
			SELECT state, ` + startedAtSQL + ` AS started, ?2 AS ended, record
			FROM jobs
			WHERE state = 'running' AND (?3 = 0 OR uid = ?4)
		)
		SELECT device.value, ` + outcomeCountsSQL + `,
		       CAST(coalesce(sum(round(max(0, ended - max(?1, started)) * 1000)), 0) AS INTEGER)
		FROM activity
		JOIN json_each(CAST(record AS TEXT), '$.devices') AS device
		WHERE device.type = 'integer'
		GROUP BY device.value
		ORDER BY device.value`
	rows, err := s.QueryContext(ctx, statement, from, until, query.Mine, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	stats := &api.CardStats{Devices: []api.DeviceStats{}}
	for rows.Next() {
		var card api.DeviceStats
		var runtimeMillis int64
		if err := rows.Scan(&card.ID, &card.Succeeded, &card.Failed, &card.Cancelled, &card.TimedOut, &card.Lost, &runtimeMillis); err != nil {
			return nil, err
		}
		card.Runtime = time.Duration(runtimeMillis) * time.Millisecond
		stats.Devices = append(stats.Devices, card)
	}
	return stats, rows.Err()
}
