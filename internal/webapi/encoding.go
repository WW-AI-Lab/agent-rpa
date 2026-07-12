package webapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/gin-gonic/gin"
)

const DefaultJSONBodyLimit int64 = 1 << 20

var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,255}$`)

func ValidIdentifier(value string) bool {
	return identifierPattern.MatchString(value) && !strings.Contains(value, "..")
}

// DecodeStrictJSON 拒绝未知字段、尾随内容与超限 body。重复字段在解码前
// 由 token 扫描拦截，避免 encoding/json 的 last-value-wins 语义进入领域层。
func DecodeStrictJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) error {
	if limit <= 0 {
		limit = DefaultJSONBodyLimit
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(ct, "application/json") {
		return fmt.Errorf("content_type: %w", ErrInvalidJSON)
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return tooLarge
		}
		return fmt.Errorf("read body: %w", ErrInvalidJSON)
	}
	if err := rejectDuplicateJSONFields(raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("decode: %w", ErrInvalidJSON)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("trailing_content: %w", ErrInvalidJSON)
	}
	return nil
}

var ErrInvalidJSON = errors.New("webapi: invalid json")

func rejectDuplicateJSONFields(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("json token: %w", ErrInvalidJSON)
	}
	if err := scanJSONValue(dec, tok); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("trailing_content: %w", ErrInvalidJSON)
	}
	return nil
}

func scanJSONValue(dec *json.Decoder, tok json.Token) error {
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyToken, err := dec.Token()
			if err != nil {
				return fmt.Errorf("json object key: %w", ErrInvalidJSON)
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("json object key: %w", ErrInvalidJSON)
			}
			semanticKey := strings.ToLower(key)
			if _, exists := seen[semanticKey]; exists {
				return fmt.Errorf("duplicate_field.%s: %w", safeFieldName(key), ErrInvalidJSON)
			}
			seen[semanticKey] = struct{}{}
			valueToken, err := dec.Token()
			if err != nil {
				return fmt.Errorf("json object value: %w", ErrInvalidJSON)
			}
			if err := scanJSONValue(dec, valueToken); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		if err != nil {
			return fmt.Errorf("json object close: %w", ErrInvalidJSON)
		}
	case '[':
		for dec.More() {
			valueToken, err := dec.Token()
			if err != nil {
				return fmt.Errorf("json array value: %w", ErrInvalidJSON)
			}
			if err := scanJSONValue(dec, valueToken); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		if err != nil {
			return fmt.Errorf("json array close: %w", ErrInvalidJSON)
		}
	default:
		return fmt.Errorf("json delimiter: %w", ErrInvalidJSON)
	}
	return nil
}

func safeFieldName(value string) string {
	if regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`).MatchString(value) {
		return value
	}
	return "field"
}

// WriteData and WriteAPIError are the only JSON egress helpers endpoint families
// need. The response middleware additionally covers legacy direct c.JSON calls.
func WriteData(c *gin.Context, status int, data any, meta Meta, redactor Redactor) {
	writeSuccess(c, status, data, meta, redactor)
}

func WriteAPIError(c *gin.Context, err error, redactor Redactor) {
	status, apiErr := MapError(err)
	writeFailure(c, status, apiErr.Code, apiErr.Message, apiErr.Details, redactor)
}

func MapError(err error) (int, *APIError) {
	if err == nil {
		return http.StatusOK, nil
	}
	var maxBytes *http.MaxBytesError
	switch {
	case errors.As(err, &maxBytes):
		return http.StatusRequestEntityTooLarge, &APIError{Code: CodePayloadTooLarge, Message: "request body is too large"}
	case errors.Is(err, ErrInvalidJSON):
		return http.StatusBadRequest, &APIError{Code: CodeInvalidRequest, Message: "request is invalid", Details: invalidJSONDetails(err)}
	case errors.Is(err, policy.ErrInvalidPolicy), errors.Is(err, runmodel.ErrInvalidRecord), errors.Is(err, batch.ErrInvalidRecord):
		return http.StatusBadRequest, &APIError{Code: CodeInvalidRequest, Message: "request is invalid"}
	case errors.Is(err, runmodel.ErrRunNotFound):
		return http.StatusNotFound, &APIError{Code: CodeRunNotFound, Message: "run not found"}
	case errors.Is(err, registry.ErrSkillNotFound), errors.Is(err, registry.ErrVersionNotFound):
		return http.StatusNotFound, &APIError{Code: CodeSkillNotFound, Message: "skill not found"}
	case errors.Is(err, batch.ErrBatchNotFound):
		return http.StatusNotFound, &APIError{Code: CodeBatchNotFound, Message: "batch not found"}
	case errors.Is(err, policy.ErrPolicyNotFound), errors.Is(err, orchestrator.ErrTriggerNotFound):
		return http.StatusNotFound, &APIError{Code: CodeNotFound, Message: "resource not found"}
	case errors.Is(err, runmodel.ErrRunExists), errors.Is(err, runmodel.ErrIllegalTransition), errors.Is(err, orchestrator.ErrRunNotPaused), errors.Is(err, registry.ErrVersionConflict), errors.Is(err, registry.ErrIllegalTransition), errors.Is(err, registry.ErrEvidenceRequired), errors.Is(err, registry.ErrEvidenceFailed):
		return http.StatusConflict, &APIError{Code: CodeConflict, Message: "resource state conflict"}
	default:
		return http.StatusInternalServerError, &APIError{Code: CodeInternal, Message: "internal error"}
	}
}

var (
	duplicateFieldPattern = regexp.MustCompile(`duplicate_field\.([A-Za-z0-9_.-]{1,64})`)
	unknownFieldPattern   = regexp.MustCompile(`unknown field "([A-Za-z0-9_.-]{1,64})"`)
)

func invalidJSONDetails(err error) any {
	if match := duplicateFieldPattern.FindStringSubmatch(err.Error()); len(match) == 2 {
		return map[string]any{"field": match[1], "reason": "duplicate"}
	}
	if match := unknownFieldPattern.FindStringSubmatch(err.Error()); len(match) == 2 {
		return map[string]any{"field": match[1], "reason": "unknown"}
	}
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) && safeFieldName(mismatch.Field) == mismatch.Field {
		return map[string]any{"field": mismatch.Field, "reason": "type"}
	}
	return nil
}

func writeSuccess(c *gin.Context, status int, data any, meta Meta, redactor Redactor) {
	meta.RequestID = requestID(c)
	c.JSON(status, sanitizeValue(redactor, Envelope{Data: data, Error: nil, Meta: meta}))
}

func writeFailure(c *gin.Context, status int, code ErrorCode, message string, details any, redactor Redactor) {
	c.JSON(status, sanitizeValue(redactor, Envelope{
		Data: nil, Error: &APIError{Code: code, Message: message, Details: details},
		Meta: Meta{RequestID: requestID(c)},
	}))
}

func requestID(c *gin.Context) string {
	return c.Request.Header.Get(RequestIDHeader)
}

func sanitizeValue(redactor Redactor, value any) any {
	if redactor == nil {
		redactor = conservativeRedactor{}
	}
	return redactor.RedactValue(value)
}

type conservativeRedactor struct{}

var (
	bearerPattern = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`)
	dsnPattern    = regexp.MustCompile(`(?i)(?:postgres(?:ql)?|mysql|sqlite|mongodb)://[^\s"']+`)
	pathPattern   = regexp.MustCompile(`(?:/Users|/home|/var|/private|/etc)/[^\s"']+`)
	secretField   = regexp.MustCompile(`(?i)^(password|passwd|token|secret|authorization|cookie|dsn|api[_-]?(?:key|token))$`)
)

type outputRedactor struct {
	primary      Redactor
	conservative conservativeRedactor
}

// NewOutputRedactor 把 Vault 已登记明文替换与通用 Bearer/DSN/宿主路径防线
// 组合成单一出口闸。返回值支持 struct/map/slice 深度处理且保留 token_cost。
func NewOutputRedactor(primary Redactor) Redactor {
	return outputRedactor{primary: primary}
}

func (r outputRedactor) Redact(value string) string {
	if r.primary != nil {
		value = r.primary.Redact(value)
	}
	return r.conservative.Redact(value)
}

func (r outputRedactor) RedactValue(value any) any {
	value = r.conservative.RedactValue(value)
	if r.primary != nil {
		value = r.primary.RedactValue(value)
	}
	return value
}

func (conservativeRedactor) Redact(value string) string {
	value = bearerPattern.ReplaceAllString(value, "Bearer [REDACTED]")
	value = dsnPattern.ReplaceAllString(value, "[REDACTED_DSN]")
	return pathPattern.ReplaceAllString(value, "[REDACTED_PATH]")
}

func (r conservativeRedactor) RedactValue(value any) any {
	switch typed := value.(type) {
	case string:
		return r.Redact(typed)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if key == "csrf_token" {
				out[key] = item
			} else if secretField.MatchString(key) {
				out[key] = "[REDACTED]"
			} else {
				out[key] = r.RedactValue(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i := range typed {
			out[i] = r.RedactValue(typed[i])
		}
		return out
	case nil, bool, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return value
	default:
		// Round-trip structs so key-aware redaction applies to their JSON fields.
		raw, err := json.Marshal(value)
		if err != nil {
			return nil
		}
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			return nil
		}
		return r.RedactValue(generic)
	}
}

type MultipartOptions struct {
	TempDir        string
	FieldName      string
	MaxBytes       int64
	MaxFiles       int
	AllowedFormats map[string][]string // extension -> allowed sniffed MIME types
	Timeout        time.Duration
}

type UploadedFile struct {
	Path        string
	Format      string
	ContentType string
	Size        int64
}

func (f *UploadedFile) Cleanup() error {
	if f == nil || f.Path == "" {
		return nil
	}
	err := os.Remove(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ReceiveMultipartFile streams one allowlisted file to a random 0600 temporary
// name. Every error path removes the file; callers must defer Cleanup after success.
func ReceiveMultipartFile(w http.ResponseWriter, r *http.Request, options MultipartOptions) (_ *UploadedFile, err error) {
	if options.MaxBytes <= 0 {
		return nil, fmt.Errorf("multipart limit: %w", ErrInvalidJSON)
	}
	if options.TempDir == "" {
		return nil, fmt.Errorf("multipart temp dir: %w", ErrInvalidJSON)
	}
	if options.MaxFiles <= 0 {
		options.MaxFiles = 1
	}
	ctx := r.Context()
	if options.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, options.Timeout)
		defer cancel()
	}
	r.Body = http.MaxBytesReader(w, r.Body, options.MaxBytes+(64<<10))
	stopClose := context.AfterFunc(ctx, func() { _ = r.Body.Close() })
	defer stopClose()
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, fmt.Errorf("multipart boundary: %w", ErrInvalidJSON)
	}
	var uploaded *UploadedFile
	fileCount := 0
	defer func() {
		if err != nil && uploaded != nil {
			_ = uploaded.Cleanup()
		}
	}()
	for {
		part, nextErr := reader.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return nil, nextErr
		}
		if part.FileName() == "" {
			if _, copyErr := io.Copy(io.Discard, io.LimitReader(part, 64<<10)); copyErr != nil {
				_ = part.Close()
				return nil, copyErr
			}
			_ = part.Close()
			continue
		}
		fileCount++
		if fileCount > options.MaxFiles || (options.FieldName != "" && part.FormName() != options.FieldName) {
			_ = part.Close()
			return nil, fmt.Errorf("multipart file count: %w", ErrInvalidJSON)
		}
		clientName := rawMultipartFilename(part.Header.Get("Content-Disposition"))
		if clientName == "" {
			clientName = part.FileName()
		}
		if filepath.Base(clientName) != clientName || strings.ContainsAny(clientName, `/\\`) {
			_ = part.Close()
			return nil, fmt.Errorf("multipart filename: %w", ErrInvalidJSON)
		}
		ext := strings.ToLower(filepath.Ext(clientName))
		allowedMIMEs, ok := options.AllowedFormats[ext]
		if !ok {
			_ = part.Close()
			return nil, fmt.Errorf("multipart format: %w", ErrUnsupportedUploadFormat)
		}
		file, createErr := os.CreateTemp(options.TempDir, "upload-*")
		if createErr != nil {
			_ = part.Close()
			return nil, createErr
		}
		path := file.Name()
		uploaded = &UploadedFile{Path: path, Format: strings.TrimPrefix(ext, ".")}
		if chmodErr := file.Chmod(0o600); chmodErr != nil {
			_ = file.Close()
			_ = part.Close()
			return nil, chmodErr
		}
		limited := &io.LimitedReader{R: &contextReader{ctx: ctx, reader: part}, N: options.MaxBytes + 1}
		first := make([]byte, 512)
		n, readErr := io.ReadFull(limited, first)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			_ = file.Close()
			_ = part.Close()
			return nil, readErr
		}
		first = first[:n]
		contentType := http.DetectContentType(first)
		if !mimeAllowed(contentType, allowedMIMEs) {
			_ = file.Close()
			_ = part.Close()
			return nil, fmt.Errorf("multipart content type: %w", ErrUnsupportedUploadFormat)
		}
		written, copyErr := io.Copy(file, io.MultiReader(bytes.NewReader(first), limited))
		closeErr := file.Close()
		_ = part.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if written > options.MaxBytes {
			return nil, &http.MaxBytesError{Limit: options.MaxBytes}
		}
		uploaded.ContentType = contentType
		uploaded.Size = written
	}
	if uploaded == nil {
		return nil, fmt.Errorf("multipart file missing: %w", ErrInvalidJSON)
	}
	return uploaded, nil
}

var ErrUnsupportedUploadFormat = errors.New("webapi: unsupported upload format")

func mimeAllowed(got string, allowed []string) bool {
	got, _, _ = mime.ParseMediaType(got)
	for _, candidate := range allowed {
		if strings.EqualFold(got, candidate) {
			return true
		}
	}
	return false
}

func rawMultipartFilename(disposition string) string {
	_, params, err := mime.ParseMediaType(disposition)
	if err != nil {
		return ""
	}
	return params["filename"]
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	default:
		return r.reader.Read(p)
	}
}
