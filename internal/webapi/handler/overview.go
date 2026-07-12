package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

const (
	defaultOverviewWindow = 24 * time.Hour
	recentRunLimit        = 10
)

type overviewDTO struct {
	Metrics              overviewMetricsSection    `json:"metrics"`
	TerminalDistribution overviewTerminalSection   `json:"terminal_distribution"`
	TokenAccounting      overviewTokenSection      `json:"token_accounting"`
	PendingEscalations   overviewCountSection      `json:"pending_escalations"`
	RecentRuns           overviewRunsSection       `json:"recent_runs"`
	Trend                webapi.CapabilityStatus   `json:"trend"`
	ComponentHealth      overviewComponentsSection `json:"component_health"`
}

type overviewMetricsSection struct {
	Status               webapi.Availability `json:"status"`
	Reason               string              `json:"reason,omitempty"`
	Runs                 *int                `json:"runs,omitempty"`
	Succeeded            *int                `json:"succeeded,omitempty"`
	Failed               *int                `json:"failed,omitempty"`
	SuccessRate          *float64            `json:"success_rate,omitempty"`
	RunsWithHeal         *int                `json:"runs_with_heal,omitempty"`
	HealRate             *float64            `json:"heal_rate,omitempty"`
	ReplayTokenAnomalies *int                `json:"replay_token_anomalies,omitempty"`
	TotalTokens          *int64              `json:"total_tokens,omitempty"`
	TotalDurationMS      *int64              `json:"total_duration_ms,omitempty"`
	AverageDurationMS    *int64              `json:"average_duration_ms,omitempty"`
}

type overviewCountSection struct {
	Status webapi.Availability `json:"status"`
	Reason string              `json:"reason,omitempty"`
	Count  *int                `json:"count,omitempty"`
}

type overviewRunsSection struct {
	Status webapi.Availability `json:"status"`
	Reason string              `json:"reason,omitempty"`
	Items  *[]runSummaryDTO    `json:"items,omitempty"`
}

type overviewTerminalSection struct {
	Status    webapi.Availability `json:"status"`
	Reason    string              `json:"reason,omitempty"`
	Succeeded *int                `json:"succeeded,omitempty"`
	Failed    *int                `json:"failed,omitempty"`
	Rejected  *int                `json:"rejected,omitempty"`
}

type overviewTokenSection struct {
	Replay overviewTokenValue `json:"replay"`
	Heal   overviewTokenValue `json:"heal"`
}

type overviewTokenValue struct {
	Status webapi.Availability `json:"status"`
	Reason string              `json:"reason,omitempty"`
	Tokens *int64              `json:"tokens,omitempty"`
}

type overviewComponentsSection struct {
	Status webapi.Availability `json:"status"`
	Reason string              `json:"reason,omitempty"`
	Ready  *bool               `json:"ready,omitempty"`
	Items  map[string]string   `json:"items,omitempty"`
}

func overviewHandler(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		since, until, err := parseOverviewWindow(c, time.Now().UTC())
		if err != nil {
			writeReadError(c, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid time window")
			return
		}
		result := overviewDTO{
			Metrics:              overviewMetricsSection{Status: webapi.AvailabilityUnavailable, Reason: "NOT_ASSEMBLED"},
			TerminalDistribution: overviewTerminalSection{Status: webapi.AvailabilityUnavailable, Reason: "NOT_ASSEMBLED"},
			TokenAccounting: overviewTokenSection{
				Replay: overviewTokenValue{Status: webapi.AvailabilityUnavailable, Reason: "NOT_ASSEMBLED"},
				Heal:   overviewTokenValue{Status: webapi.AvailabilityUnavailable, Reason: "NO_AGGREGATE_SOURCE"},
			},
			PendingEscalations: overviewCountSection{Status: webapi.AvailabilityUnavailable, Reason: "NOT_ASSEMBLED"},
			RecentRuns:         overviewRunsSection{Status: webapi.AvailabilityUnavailable, Reason: "NOT_ASSEMBLED"},
			Trend:              webapi.CapabilityStatus{Status: webapi.AvailabilityUnavailable, Reason: "NO_TIME_SERIES_SOURCE"},
			ComponentHealth:    overviewComponentsSection{Status: webapi.AvailabilityUnavailable, Reason: "NOT_ASSEMBLED"},
		}
		if deps.Metrics != nil {
			summary, err := deps.Metrics.Summary(c.Request.Context(), observability.MetricsFilter{Since: since, Until: until})
			if err != nil {
				writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
				return
			}
			result.Metrics = overviewMetrics(summary)
			result.TerminalDistribution = overviewTerminalDistribution(summary)

			replay, err := deps.Metrics.Summary(c.Request.Context(), observability.MetricsFilter{Mode: runmodel.ModeReplay, Since: since, Until: until})
			if err != nil {
				writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
				return
			}
			result.TokenAccounting.Replay = overviewTokenValue{Status: webapi.AvailabilityAvailable, Tokens: &replay.TotalTokens}
		}
		if deps.RunOverview != nil {
			overview, err := deps.RunOverview.RunManagementOverview(c.Request.Context(), runmodel.RunFilter{Since: since, Until: until})
			if err != nil {
				writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
				return
			}
			result.TokenAccounting.Heal = overviewTokenValue{Status: webapi.AvailabilityAvailable, Tokens: &overview.HealTokenCost}
		}
		if deps.Approvals != nil {
			count, err := deps.Approvals.CountEscalations(c.Request.Context(), runmodel.EscalationFilter{Disposition: runmodel.DispositionPending})
			if err != nil {
				writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
				return
			}
			result.PendingEscalations = overviewCountSection{Status: webapi.AvailabilityAvailable, Count: &count}
		}
		if deps.RunManagement != nil || deps.Runs != nil {
			items, _, _, err := listRunSummaries(c, deps, runmodel.RunPageFilter{
				RunFilter: runmodel.RunFilter{Since: since, Until: until},
				Limit:     recentRunLimit, Descending: true,
			})
			if err != nil {
				writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
				return
			}
			result.RecentRuns = overviewRunsSection{Status: webapi.AvailabilityAvailable, Items: &items}
		}
		if deps.System != nil {
			snapshot, err := deps.System.Snapshot(c.Request.Context())
			if err != nil {
				writeReadError(c, http.StatusInternalServerError, webapi.CodeInternal, "internal error")
				return
			}
			components := make(map[string]string, len(snapshot.Components))
			for name, state := range snapshot.Components {
				components[name] = state
			}
			result.ComponentHealth = overviewComponentsSection{
				Status: webapi.AvailabilityAvailable, Ready: &snapshot.Ready, Items: components,
			}
		}
		writeConditionalRead(c, deps, result, webapi.Meta{RequestID: readRequestID(c)})
	}
}

func overviewTerminalDistribution(summary observability.MetricsSummary) overviewTerminalSection {
	rejected := summary.Runs - summary.Succeeded - summary.Failed
	if rejected < 0 {
		rejected = 0
	}
	return overviewTerminalSection{
		Status: webapi.AvailabilityAvailable, Succeeded: &summary.Succeeded, Failed: &summary.Failed, Rejected: &rejected,
	}
}

func parseOverviewWindow(c *gin.Context, now time.Time) (time.Time, time.Time, error) {
	values := c.Request.URL.Query()
	for key, entries := range values {
		if (key != "since" && key != "until") || len(entries) != 1 || entries[0] == "" {
			return time.Time{}, time.Time{}, errors.New("invalid query")
		}
	}
	until := now
	since := until.Add(-defaultOverviewWindow)
	var err error
	if raw := values.Get("until"); raw != "" {
		until, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if raw := values.Get("since"); raw != "" {
		since, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	} else {
		since = until.Add(-defaultOverviewWindow)
	}
	if until.Before(since) {
		return time.Time{}, time.Time{}, errors.New("invalid range")
	}
	return since.UTC(), until.UTC(), nil
}

func overviewMetrics(summary observability.MetricsSummary) overviewMetricsSection {
	totalDurationMS := summary.TotalDuration.Milliseconds()
	averageDurationMS := summary.AvgDuration.Milliseconds()
	return overviewMetricsSection{
		Status: webapi.AvailabilityAvailable,
		Runs:   &summary.Runs, Succeeded: &summary.Succeeded, Failed: &summary.Failed,
		SuccessRate: &summary.SuccessRate, RunsWithHeal: &summary.RunsWithHeal, HealRate: &summary.HealRate,
		ReplayTokenAnomalies: &summary.ReplayTokenAnomalies, TotalTokens: &summary.TotalTokens,
		TotalDurationMS: &totalDurationMS, AverageDurationMS: &averageDurationMS,
	}
}
