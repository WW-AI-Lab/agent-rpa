// Package reportstore persists already-redacted batch validation reports in a
// private, bounded directory below the daemon data root.
package reportstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
)

var (
	ErrInvalidReportID   = errors.New("validation report: invalid id")
	ErrReportNotFound    = errors.New("validation report: not found")
	ErrReportUnavailable = errors.New("validation report: unavailable")
)

const (
	reportSubdir     = "web/reports/batch-validation"
	reportHashPrefix = 16
	tempPrefix       = ".validation-report-"
	maxIDAttempts    = 8
)

var reportIDPattern = regexp.MustCompile(`^vr1\.([a-f0-9]{32})\.([a-f0-9]{16})\.(csv|xlsx)$`)

// ValidID validates only the frozen opaque transport grammar. It does not
// reveal whether a report exists.
func ValidID(reportID string) bool { return reportIDPattern.MatchString(reportID) }

type Store struct {
	mu           sync.Mutex
	root         string
	ttl          time.Duration
	fileLimit    int64
	totalLimit   int64
	cleanupLimit int
	now          func() time.Time
	random       io.Reader
}

var _ webapi.ValidationReportStore = (*Store)(nil)

// New creates the private report directory and performs one bounded startup
// cleanup. dataRoot is a trusted composition-root input, never an HTTP value.
func New(dataRoot string, cfg webapi.Config) (*Store, error) {
	return newStore(dataRoot, cfg, time.Now, rand.Reader)
}

func newStore(dataRoot string, cfg webapi.Config, now func() time.Time, random io.Reader) (*Store, error) {
	if strings.TrimSpace(dataRoot) == "" || cfg.ReportTTL <= 0 || cfg.UploadLimit <= 0 || cfg.ReportTotalLimit <= 0 || cfg.ReportCleanupLimit <= 0 || now == nil || random == nil {
		return nil, ErrReportUnavailable
	}
	absRoot, err := filepath.Abs(dataRoot)
	if err != nil {
		return nil, ErrReportUnavailable
	}
	root := filepath.Join(absRoot, filepath.FromSlash(reportSubdir))
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, ErrReportUnavailable
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, ErrReportUnavailable
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return nil, ErrReportUnavailable
	}
	fileLimit := cfg.UploadLimit
	if fileLimit > cfg.ReportTotalLimit {
		fileLimit = cfg.ReportTotalLimit
	}
	store := &Store{
		root: root, ttl: cfg.ReportTTL, fileLimit: fileLimit,
		totalLimit: cfg.ReportTotalLimit, cleanupLimit: cfg.ReportCleanupLimit,
		now: now, random: random,
	}
	store.mu.Lock()
	err = store.cleanupLocked(context.Background(), 0)
	store.mu.Unlock()
	if err != nil {
		return nil, ErrReportUnavailable
	}
	return store, nil
}

func (s *Store) Put(ctx context.Context, input webapi.ValidationReportInput) (*webapi.ValidationReportMetadata, error) {
	if s == nil {
		return nil, ErrReportUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ext, contentType, err := validateInput(input)
	if err != nil {
		return nil, err
	}
	size := int64(len(input.Body))
	if size <= 0 || size > s.fileLimit || size > s.totalLimit {
		return nil, ErrReportUnavailable
	}
	sum := sha256.Sum256(input.Body)
	hash := hex.EncodeToString(sum[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cleanupLocked(ctx, size); err != nil {
		return nil, normalizeContextError(ctx, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	reportID, finalPath, err := s.reserveIDLocked(ext, hash)
	if err != nil {
		return nil, err
	}
	temp, err := os.CreateTemp(s.root, tempPrefix)
	if err != nil {
		return nil, ErrReportUnavailable
	}
	tempPath := temp.Name()
	committed := false
	defer func() {
		_ = temp.Close()
		if !committed {
			_ = os.Remove(tempPath)
		}
	}()
	if err := temp.Chmod(0o600); err != nil {
		return nil, ErrReportUnavailable
	}
	if err := writeContext(ctx, temp, input.Body); err != nil {
		return nil, err
	}
	createdAt := s.now().UTC()
	if err := os.Chtimes(tempPath, createdAt, createdAt); err != nil {
		return nil, ErrReportUnavailable
	}
	if err := temp.Sync(); err != nil {
		return nil, ErrReportUnavailable
	}
	if err := temp.Close(); err != nil {
		return nil, ErrReportUnavailable
	}
	if err := verifyPath(tempPath, size, hash); err != nil {
		return nil, ErrReportUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.Rename(tempPath, finalPath); err != nil {
		return nil, ErrReportUnavailable
	}
	committed = true
	if err := syncDirectory(s.root); err != nil {
		_ = os.Remove(finalPath)
		_ = syncDirectory(s.root)
		return nil, ErrReportUnavailable
	}
	return &webapi.ValidationReportMetadata{
		ReportID:    reportID,
		Name:        "batch-validation-report." + ext,
		ContentType: contentType,
		ETag:        `"` + hash + `"`,
		Size:        size,
		CreatedAt:   createdAt,
		ExpiresAt:   createdAt.Add(s.ttl),
	}, nil
}

func (s *Store) Open(ctx context.Context, reportID string) (*webapi.Artifact, error) {
	if s == nil {
		return nil, ErrReportUnavailable
	}
	matches := reportIDPattern.FindStringSubmatch(reportID)
	if matches == nil {
		return nil, ErrInvalidReportID
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cleanupLocked(ctx, 0); err != nil {
		return nil, normalizeContextError(ctx, err)
	}
	path := filepath.Join(s.root, reportID)
	before, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrReportNotFound
		}
		return nil, ErrReportUnavailable
	}
	if !safeReportFile(before) || !s.now().UTC().Before(before.ModTime().UTC().Add(s.ttl)) {
		return nil, ErrReportNotFound
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrReportNotFound
		}
		return nil, ErrReportUnavailable
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) || !safeReportFile(opened) {
		_ = file.Close()
		return nil, ErrReportNotFound
	}
	hash, err := hashFile(file, opened.Size())
	if err != nil || !strings.HasPrefix(hash, matches[2]) {
		_ = file.Close()
		return nil, ErrReportNotFound
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		_ = file.Close()
		return nil, ErrReportUnavailable
	}
	contentType := reportContentType(matches[3])
	body := &validatedReader{file: file, path: path, size: opened.Size(), hash: hash}
	return &webapi.Artifact{
		Ref:         reportID,
		Name:        "batch-validation-report." + matches[3],
		ContentType: contentType,
		ETag:        `"` + hash + `"`,
		Size:        opened.Size(),
		ModTime:     opened.ModTime().UTC(),
		Body:        body,
	}, nil
}

func validateInput(input webapi.ValidationReportInput) (string, string, error) {
	ext := string(input.Format)
	contentType := reportContentType(ext)
	if contentType == "" {
		return "", "", ErrReportUnavailable
	}
	mediaType, _, err := mime.ParseMediaType(input.ContentType)
	if err != nil || !strings.EqualFold(mediaType, strings.Split(contentType, ";")[0]) {
		return "", "", ErrReportUnavailable
	}
	return ext, contentType, nil
}

func reportContentType(ext string) string {
	switch ext {
	case "csv":
		return "text/csv; charset=utf-8"
	case "xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	default:
		return ""
	}
}

func (s *Store) reserveIDLocked(ext, hash string) (string, string, error) {
	for attempt := 0; attempt < maxIDAttempts; attempt++ {
		var randomValue [16]byte
		if _, err := io.ReadFull(s.random, randomValue[:]); err != nil {
			return "", "", ErrReportUnavailable
		}
		id := fmt.Sprintf("vr1.%s.%s.%s", hex.EncodeToString(randomValue[:]), hash[:reportHashPrefix], ext)
		path := filepath.Join(s.root, id)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return id, path, nil
		} else if err != nil {
			return "", "", ErrReportUnavailable
		}
	}
	return "", "", ErrReportUnavailable
}

type reportEntry struct {
	name    string
	size    int64
	modTime time.Time
	temp    bool
	expired bool
}

// cleanupLocked bounds deletion work, while scanning the directory is required
// to enforce the hard total-byte ceiling before any new write becomes visible.
func (s *Store) cleanupLocked(ctx context.Context, incoming int64) error {
	dir, err := os.Open(s.root)
	if err != nil {
		return err
	}
	defer dir.Close()
	var entries []reportEntry
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch, readErr := dir.ReadDir(128)
		for _, entry := range batch {
			name := entry.Name()
			if strings.HasPrefix(name, tempPrefix) {
				info, statErr := entry.Info()
				if statErr == nil && info.Mode().IsRegular() {
					entries = append(entries, reportEntry{name: name, modTime: info.ModTime(), temp: true, expired: true})
				}
				continue
			}
			if !reportIDPattern.MatchString(name) {
				continue
			}
			info, statErr := entry.Info()
			if statErr != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			total += info.Size()
			entries = append(entries, reportEntry{
				name: name, size: info.Size(), modTime: info.ModTime(),
				expired: !safeReportFile(info) || !s.now().UTC().Before(info.ModTime().UTC().Add(s.ttl)),
			})
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].expired != entries[j].expired {
			return entries[i].expired
		}
		if !entries[i].modTime.Equal(entries[j].modTime) {
			return entries[i].modTime.Before(entries[j].modTime)
		}
		return entries[i].name < entries[j].name
	})
	removed := 0
	for _, entry := range entries {
		if removed >= s.cleanupLimit {
			break
		}
		mustRemove := entry.expired || total+incoming > s.totalLimit
		if !mustRemove {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(s.root, entry.name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		removed++
		if !entry.temp {
			total -= entry.size
		}
	}
	if total+incoming > s.totalLimit {
		return ErrReportUnavailable
	}
	if removed > 0 {
		return syncDirectory(s.root)
	}
	return nil
}

func safeReportFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm() == 0o600 && info.Size() >= 0
}

func writeContext(ctx context.Context, dst io.Writer, data []byte) error {
	for len(data) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := data
		if len(chunk) > 64<<10 {
			chunk = chunk[:64<<10]
		}
		n, err := dst.Write(chunk)
		if err != nil {
			return ErrReportUnavailable
		}
		if n <= 0 {
			return ErrReportUnavailable
		}
		data = data[n:]
	}
	return nil
}

func verifyPath(path string, expectedSize int64, expectedHash string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !safeReportFile(info) || info.Size() != expectedSize {
		return ErrReportUnavailable
	}
	hash, err := hashFile(file, expectedSize)
	if err != nil || hash != expectedHash {
		return ErrReportUnavailable
	}
	return nil
}

func hashFile(file *os.File, size int64) (string, error) {
	h := sha256.New()
	section := io.NewSectionReader(file, 0, size+1)
	n, err := io.Copy(h, section)
	if err != nil || n != size {
		return "", ErrReportUnavailable
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func normalizeContextError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return ErrReportUnavailable
}

type validatedReader struct {
	file *os.File
	path string
	size int64
	hash string
}

func (r *validatedReader) Read(p []byte) (int, error) { return r.file.Read(p) }
func (r *validatedReader) Close() error               { return r.file.Close() }

// Validate lets handler.ServeDownload perform its pre-header and post-stream
// integrity checks without learning the report store's host path.
func (r *validatedReader) Validate() error {
	before, err := os.Lstat(r.path)
	if err != nil || !safeReportFile(before) || before.Size() != r.size {
		return ErrReportNotFound
	}
	opened, err := r.file.Stat()
	if err != nil || !os.SameFile(before, opened) || opened.Size() != r.size {
		return ErrReportNotFound
	}
	hash, err := hashFile(r.file, r.size)
	if err != nil || hash != r.hash {
		return ErrReportNotFound
	}
	return nil
}
