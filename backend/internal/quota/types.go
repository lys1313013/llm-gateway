package quota

import (
	"crypto/sha256"
	"time"
)

// DisplayType identifies how the frontend should render a snapshot.
const (
	DisplayTypeModelRemains  = "model_remains"
	DisplayTypeBalance       = "balance"
	DisplayTypeOpenAIBilling = "openai_billing"
)

// Format identifiers (the value stored in provider.quota_format).
const (
	FormatMiniMax    = "minimax"
	FormatDeepSeek   = "deepseek"
	FormatKimi       = "kimi"
	FormatOpenCodeGo = "opencode_go"
	FormatChatGPT    = "chatgpt"
)

// Snapshot is the unified envelope returned by the cache to handlers.
// The payload field is chosen by DisplayType.
type Snapshot struct {
	DisplayType   string                 `json:"display_type"`
	Models        []ModelQuota           `json:"models,omitempty"`
	Balance       *BalanceSnapshot       `json:"balance,omitempty"`
	OpenAIBilling *OpenAIBillingSnapshot `json:"openai_billing,omitempty"`
	LastError     string                 `json:"last_error,omitempty"`
	FetchedAt     time.Time              `json:"fetched_at"`

	openAIKeyDigest [sha256.Size]byte
}

type OpenAIBillingSnapshot struct {
	MonthUTC   string             `json:"month_utc"`
	Costs      map[string]float64 `json:"costs,omitempty"`
	Limit      *OpenAISpendLimit  `json:"limit,omitempty"`
	CostError  string             `json:"cost_error,omitempty"`
	LimitError string             `json:"limit_error,omitempty"`
}

type OpenAISpendLimit struct {
	Currency       string `json:"currency"`
	ThresholdCents int64  `json:"threshold_cents"`
	Enforcement    string `json:"enforcement"`
}

// ModelQuota captures MiniMax-style per-model quota. Two parallel cycles
// (interval / weekly) are exposed separately because they have different
// reset cadences.
type ModelQuota struct {
	ModelName  string `json:"model_name"`
	Status     int    `json:"status"`
	StatusText string `json:"status_text"`

	IntervalUsageCount *int64     `json:"interval_usage_count,omitempty"`
	IntervalTotalCount *int64     `json:"interval_total_count,omitempty"`
	IntervalUsedPct    int        `json:"interval_used_percent"`
	IntervalRemainsMs  int64      `json:"interval_remains_ms,omitempty"`
	IntervalStartTime  *time.Time `json:"interval_start_time,omitempty"`
	IntervalEndTime    *time.Time `json:"interval_end_time,omitempty"`
	// IntervalWindowSeconds is the upstream's declared window length (e.g.
	// ChatGPT primary_window.limit_window_seconds) so the UI can label the
	// cycle truthfully instead of hardcoding "5h" — Pro plans use longer
	// windows.
	IntervalWindowSeconds *int64 `json:"interval_window_seconds,omitempty"`

	WeeklyUsageCount    *int64     `json:"weekly_usage_count,omitempty"`
	WeeklyTotalCount    *int64     `json:"weekly_total_count,omitempty"`
	WeeklyUsedPct       int        `json:"weekly_used_percent"`
	WeeklyRemainsMs     int64      `json:"weekly_remains_ms,omitempty"`
	WeeklyStartTime     *time.Time `json:"weekly_start_time,omitempty"`
	WeeklyEndTime       *time.Time `json:"weekly_end_time,omitempty"`
	WeeklyWindowSeconds *int64     `json:"weekly_window_seconds,omitempty"`
	// WeeklyPresent marks whether the upstream actually reported a weekly
	// window. nil = unknown (older parsers — UI assumes present), non-nil
	// = explicit (chatgpt sets it from secondary_window != null). The
	// frontend hides the weekly row only when this is explicitly false.
	WeeklyPresent *bool `json:"weekly_present,omitempty"`

	// Monthly cycle is optional — only OpenCode Go exposes one. UsedPct is a
	// pointer so a genuine 0% is distinguishable from "window absent".
	MonthlyUsedPct   *int       `json:"monthly_used_percent,omitempty"`
	MonthlyRemainsMs int64      `json:"monthly_remains_ms,omitempty"`
	MonthlyEndTime   *time.Time `json:"monthly_end_time,omitempty"`
}

// BalanceSnapshot captures DeepSeek-style single-account balance.
type BalanceSnapshot struct {
	IsAvailable bool   `json:"is_available"`
	Currency    string `json:"currency"`
	Total       string `json:"total"`
	Granted     string `json:"granted"`
	ToppedUp    string `json:"topped_up"`
}
