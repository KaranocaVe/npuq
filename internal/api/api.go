// Package api defines the local CLI and scheduler protocol.
package api

import "time"

const DefaultSocket = "/run/npuq/npuq.sock"

// WatchHeartbeat is the maximum time between snapshots on a healthy idle stream.
const WatchHeartbeat = 10 * time.Second

const (
	Queued    = "queued"
	Starting  = "starting"
	Running   = "running"
	Succeeded = "succeeded"
	Failed    = "failed"
	Cancelled = "cancelled"
	TimedOut  = "timed_out"
	Lost      = "lost"
)

func Terminal(state string) bool {
	switch state {
	case Succeeded, Failed, Cancelled, TimedOut, Lost:
		return true
	}
	return false
}

type Submit struct {
	Cards     int           `json:"cards,omitempty"`
	Devices   []int         `json:"devices,omitempty"`
	Mode      string        `json:"device_mode"`
	TimeLimit time.Duration `json:"time_limit_ns"`
	RequestID string        `json:"request_id,omitempty"`
	EnvScript string        `json:"env_script,omitempty"`
	NoEnv     bool          `json:"no_env,omitempty"`
	Dir       string        `json:"directory"`
	Argv      []string      `json:"argv"`
}

type Request struct {
	Op           string        `json:"op"`
	JobID        int64         `json:"job_id,omitempty"`
	Tail         int           `json:"tail,omitempty"`
	Submit       *Submit       `json:"submit,omitempty"`
	IncludeStats bool          `json:"include_stats,omitempty"`
	History      *HistoryQuery `json:"history,omitempty"`
	Trend        *StatsWindow  `json:"trend,omitempty"`
	CardStats    *StatsWindow  `json:"card_stats,omitempty"`
}

type HistoryQuery struct {
	State    string `json:"state,omitempty"`
	Mine     bool   `json:"mine,omitempty"`
	BeforeID int64  `json:"before_id,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

type HistoryPage struct {
	Jobs   []Job `json:"jobs"`
	NextID int64 `json:"next_id,omitempty"`
}

type StatsWindow struct {
	Days int  `json:"days"`
	Mine bool `json:"mine,omitempty"`
}

type OutcomeCounts struct {
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
	TimedOut  int `json:"timed_out"`
	Lost      int `json:"lost"`
}

type OutcomeBucket struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	OutcomeCounts
}

type OutcomeTrend struct {
	Buckets []OutcomeBucket `json:"buckets"`
}

// DeviceStats counts finished jobs assigned to a logical device and sums the
// scheduler-recorded run intervals that overlap the requested window.
type DeviceStats struct {
	ID      int           `json:"id"`
	Runtime time.Duration `json:"runtime_ns"`
	OutcomeCounts
}

type CardStats struct {
	Devices []DeviceStats `json:"devices"`
}

type Job struct {
	ID          int64      `json:"id"`
	UID         uint32     `json:"uid"`
	Owner       string     `json:"owner"`
	State       string     `json:"state"`
	Cards       int        `json:"cards"`
	Requested   []int      `json:"requested_devices,omitempty"`
	Devices     []int      `json:"devices,omitempty"`
	SubmittedAt time.Time  `json:"submitted_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	ExitCode    *int       `json:"exit_code,omitempty"`
	Message     string     `json:"message,omitempty"`
	WaitReason  string     `json:"wait_reason,omitempty"`
	Spec        *Submit    `json:"spec,omitempty"`
}

type Card struct {
	ID                  int            `json:"id"`
	Health              string         `json:"health,omitempty"`
	State               string         `json:"state"`
	JobID               int64          `json:"job_id,omitempty"`
	BackgroundProcesses int            `json:"background_processes,omitempty"`
	Telemetry           *CardTelemetry `json:"telemetry,omitempty"`
}

type CardTelemetry struct {
	CorePercent *int       `json:"core_percent,omitempty"`
	Temperature *int       `json:"temperature_c,omitempty"`
	HBM         *HBMMemory `json:"hbm,omitempty"`
}

type HBMMemory struct {
	UsedMiB  int `json:"used_mib"`
	TotalMiB int `json:"total_mib"`
}

type Queue struct {
	Jobs  []Job       `json:"jobs"`
	Cards []Card      `json:"cards"`
	Stats *QueueStats `json:"stats,omitempty"`
}

// QueueStats describes outcomes and queue wait times over the past 24 hours.
type QueueStats struct {
	Succeeded int           `json:"succeeded"`
	Failed    int           `json:"failed"`
	Cancelled int           `json:"cancelled"`
	TimedOut  int           `json:"timed_out"`
	Lost      int           `json:"lost"`
	Started   int           `json:"started"`
	MeanWait  time.Duration `json:"mean_wait_ns"`
}

type Response struct {
	Job       *Job          `json:"job,omitempty"`
	Queue     *Queue        `json:"queue,omitempty"`
	Log       string        `json:"log,omitempty"`
	History   *HistoryPage  `json:"history,omitempty"`
	Trend     *OutcomeTrend `json:"trend,omitempty"`
	CardStats *CardStats    `json:"card_stats,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	Error     string        `json:"error,omitempty"`
}
