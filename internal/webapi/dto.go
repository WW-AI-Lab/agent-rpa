package webapi

import "time"

type CreateRunRequest struct {
	Mode     string         `json:"mode"`
	SkillRef string         `json:"skill_ref"`
	Inputs   map[string]any `json:"inputs,omitempty"`
	Tier     string         `json:"tier,omitempty"`
	Identity string         `json:"identity,omitempty"`
	Domain   string         `json:"domain"`
	HighRisk bool           `json:"high_risk,omitempty"`
}

type RunListQuery struct {
	Status   string
	Mode     string
	SkillRef string
	Since    time.Time
	Until    time.Time
	Limit    int
	Cursor   string
}

type DecisionRequest struct {
	Decision string `json:"decision"`
}

type SkillTransitionRequest struct {
	To       string `json:"to"`
	Evidence *struct {
		RunRef        string `json:"run_ref"`
		AllAssertions bool   `json:"all_assertions"`
		Summary       string `json:"summary,omitempty"`
	} `json:"evidence,omitempty"`
}

type PolicyUpdateRequest struct {
	RatePerSec     float64  `json:"rate_per_sec"`
	MaxConcurrency int      `json:"max_concurrency"`
	ForbiddenZones []string `json:"forbidden_zones,omitempty"`
	AllowHighRisk  bool     `json:"allow_high_risk"`
	BudgetTokens   int64    `json:"budget_tokens"`
}

type SchedulePatchRequest struct {
	Enabled *bool `json:"enabled"`
}

type BatchCreateRequest struct {
	SkillRef         string   `json:"skill_ref"`
	DryRunRows       int      `json:"dry_run_rows,omitempty"`
	KeyColumns       []string `json:"key_columns,omitempty"`
	Identities       []string `json:"identities,omitempty"`
	HealBudgetTokens int64    `json:"heal_budget_tokens,omitempty"`
}
