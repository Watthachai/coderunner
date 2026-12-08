package domain

import "time"

// StatsToday is one day's build figures for a small display (GET
// /internal/stats/today): what finished in the day, how long the builds that
// finished done or failed took, what every finished build cost, and what is
// building or waiting now. The json names are the display's contract.
type StatsToday struct {
	Date        string    `json:"date"`
	TZ          string    `json:"tz"`
	GeneratedAt time.Time `json:"generated_at"`

	Done      int `json:"done"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
	Building  int `json:"building"`
	Queued    int `json:"queued"`

	// BuildSecondsTotal / BuildSecondsAvg are over the builds that finished
	// done or failed in the day (started to finished).
	BuildSecondsTotal int64 `json:"build_seconds_total"`
	BuildSecondsAvg   int64 `json:"build_seconds_avg"`
	// CostUSDTotal is every build that finished in the day, as Claude Code
	// reported each run's cost (job_traces.cost_usd).
	CostUSDTotal float64 `json:"cost_usd_total"`

	// Recent is the day's finished builds, newest first, at most 5.
	Recent []StatsBuild `json:"recent"`
	// BuildingNow is what is building, newest first, at most 3.
	BuildingNow []StatsBuilding `json:"building_now"`
}

// StatsBuild is one finished build in StatsToday.Recent.
type StatsBuild struct {
	Project    string    `json:"project"`
	Outcome    string    `json:"outcome"`
	Seconds    int64     `json:"seconds"`
	CostUSD    float64   `json:"cost_usd"`
	FinishedAt time.Time `json:"finished_at"`
}

// StatsBuilding is one build in StatsToday.BuildingNow.
type StatsBuilding struct {
	Project   string    `json:"project"`
	StartedAt time.Time `json:"started_at"`
}
