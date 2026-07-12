// Package webapi 提供本地 Web Management API 的 HTTP adapter。
//
// 本包只拥有 transport DTO、路由和安全边界；领域状态、持久化、队列、
// 重试与浏览器资源继续由既有 capability 拥有。
package webapi

import "time"

const (
	APIPrefix       = "/api/v1"
	RequestIDHeader = "X-Request-ID"
	DefaultLimit    = 50
	MaxLimit        = 200
)

// ErrorCode 是稳定、可编程的管理 API 错误码。
type ErrorCode string

const (
	CodeInvalidRequest         ErrorCode = "INVALID_REQUEST"
	CodeInvalidCursor          ErrorCode = "INVALID_CURSOR"
	CodeForbidden              ErrorCode = "FORBIDDEN"
	CodeCSRFInvalid            ErrorCode = "CSRF_INVALID"
	CodeNotFound               ErrorCode = "NOT_FOUND"
	CodeRunNotFound            ErrorCode = "RUN_NOT_FOUND"
	CodeSkillNotFound          ErrorCode = "SKILL_NOT_FOUND"
	CodeBatchNotFound          ErrorCode = "BATCH_NOT_FOUND"
	CodeArtifactNotFound       ErrorCode = "ARTIFACT_NOT_FOUND"
	CodeInvalidArtifactRef     ErrorCode = "INVALID_ARTIFACT_REF"
	CodeArtifactForbidden      ErrorCode = "ARTIFACT_FORBIDDEN"
	CodeArtifactNotPreviewable ErrorCode = "ARTIFACT_NOT_PREVIEWABLE"
	CodeInvalidSkillID         ErrorCode = "INVALID_SKILL_ID"
	CodeReportNotFound         ErrorCode = "REPORT_NOT_FOUND"
	CodeReportUnavailable      ErrorCode = "REPORT_UNAVAILABLE"
	CodeCapabilityUnavailable  ErrorCode = "CAPABILITY_UNAVAILABLE"
	CodeConflict               ErrorCode = "CONFLICT"
	CodePreconditionFailed     ErrorCode = "PRECONDITION_FAILED"
	CodePayloadTooLarge        ErrorCode = "PAYLOAD_TOO_LARGE"
	CodeUnsupportedBatchFile   ErrorCode = "UNSUPPORTED_BATCH_FILE"
	CodeInternal               ErrorCode = "INTERNAL_ERROR"
)

type APIError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Details any       `json:"details,omitempty"`
}

type Meta struct {
	RequestID  string `json:"request_id"`
	NextCursor string `json:"next_cursor,omitempty"`
}

type Envelope struct {
	Data  any       `json:"data"`
	Error *APIError `json:"error"`
	Meta  Meta      `json:"meta"`
}

type Availability string

const (
	AvailabilityAvailable   Availability = "available"
	AvailabilityUnavailable Availability = "unavailable"
)

type CapabilityStatus struct {
	Status Availability `json:"status"`
	Reason string       `json:"reason,omitempty"`
}

// SystemSnapshot 只承载可公开的运行状态，禁止放入配置原文、DSN 或路径。
type SystemSnapshot struct {
	APIVersion         string                      `json:"api_version"`
	ManagementAPIReady bool                        `json:"management_api_ready"`
	Version            string                      `json:"version"`
	StartedAt          time.Time                   `json:"started_at"`
	UptimeSeconds      int64                       `json:"uptime_seconds"`
	Ready              bool                        `json:"ready"`
	Components         map[string]string           `json:"components"`
	DataSources        map[string]CapabilityStatus `json:"data_sources"`
	Capabilities       map[string]CapabilityStatus `json:"capabilities"`
	Cognition          CognitionStatus             `json:"cognition"`
}

type CognitionStatus struct {
	Configured bool `json:"configured"`
}
