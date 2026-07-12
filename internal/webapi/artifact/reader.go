// Package artifact implements the Web Management API's controlled artifact
// resolver. It deliberately accepts only the URI and filesystem layout emitted
// by sensing; it is not a general-purpose file server.
package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
)

const artifactPrefix = "artifact://"

var (
	runIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	stepPattern  = regexp.MustCompile(`^step[0-9]+\.png$`)
)

// ErrorKind is intentionally small and transport-neutral. Error never retains
// an underlying filesystem error, so an HTTP mapper cannot accidentally expose
// the configured root or host path.
type ErrorKind string

const (
	InvalidRef     ErrorKind = "INVALID_ARTIFACT_REF"
	Forbidden      ErrorKind = "ARTIFACT_FORBIDDEN"
	NotFound       ErrorKind = "ARTIFACT_NOT_FOUND"
	NotPreviewable ErrorKind = "ARTIFACT_NOT_PREVIEWABLE"
)

type Error struct {
	Kind ErrorKind
	Ref  string
}

func (e *Error) Error() string {
	if e == nil {
		return "artifact error"
	}
	return fmt.Sprintf("artifact %s: %q", e.Kind, e.Ref)
}

func KindOf(err error) (ErrorKind, bool) {
	var artifactErr *Error
	if !errors.As(err, &artifactErr) {
		return "", false
	}
	return artifactErr.Kind, true
}

func RefOf(err error) string {
	var artifactErr *Error
	if !errors.As(err, &artifactErr) {
		return ""
	}
	return artifactErr.Ref
}

// FSReader maps the frozen artifact URI contract to a configured artifact root.
// The root is stored as a clean absolute path but is never returned in Open
// errors. The directory may be absent on a fresh install; Open then reports the
// requested artifact as not found.
type FSReader struct {
	root string
}

var _ webapi.ArtifactReader = (*FSReader)(nil)

// IsVerifiedPNG reports whether artifact is the unchanged PNG projection
// produced by this package's FSReader. Keeping this check in the resolver
// package prevents an arbitrary ArtifactReader from opting into browser inline
// rendering by copying ContentType metadata or implementing a public marker.
func IsVerifiedPNG(artifact *webapi.Artifact) bool {
	if artifact == nil || artifact.Body == nil || artifact.ContentType != "image/png" {
		return false
	}
	body, ok := artifact.Body.(*validatedFile)
	if !ok || body.ref != artifact.Ref || body.opened == nil || body.opened.Size() != artifact.Size {
		return false
	}
	_, name, err := parseRef(artifact.Ref)
	return err == nil && name == artifact.Name
}

// Descriptor validates the frozen artifact reference and returns only a
// relative transport locator. It does not open or pre-read the file; the
// preview endpoint performs the authoritative content validation.
func Descriptor(runID, ref string) (webapi.ArtifactDescriptor, error) {
	owner, name, err := parseRef(ref)
	if err != nil {
		return webapi.ArtifactDescriptor{}, err
	}
	if owner != runID {
		return webapi.ArtifactDescriptor{}, &Error{Kind: Forbidden, Ref: ref}
	}
	descriptor, err := webapi.ArtifactLinks(runID, name, true)
	if err != nil {
		return webapi.ArtifactDescriptor{}, &Error{Kind: InvalidRef, Ref: ref}
	}
	descriptor.ContentType = "image/png"
	return descriptor, nil
}

func NewFSReader(root string) (*FSReader, error) {
	if root == "" {
		return nil, errors.New("artifact: root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, errors.New("artifact: invalid root")
	}
	return &FSReader{root: filepath.Clean(abs)}, nil
}

func (r *FSReader) Open(ctx context.Context, runID, ref string) (*webapi.Artifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	owner, name, err := parseRef(ref)
	if err != nil {
		return nil, err
	}
	if !validRunID(runID) {
		return nil, &Error{Kind: InvalidRef, Ref: ref}
	}
	if owner != runID {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}

	path := filepath.Join(r.root, "run_"+owner, name)
	if !containedBy(r.root, path) {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	pre, err := validatePath(r.root, path, ref, nil)
	if err != nil {
		return nil, err
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, classifyOpenError(ref, err)
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = file.Close()
		}
	}()

	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(pre, opened) {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	contentType, err := sniffPNG(file)
	if err != nil {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	if contentType != "image/png" {
		return nil, &Error{Kind: NotPreviewable, Ref: ref}
	}

	hash := sha256.New()
	if _, err := io.Copy(hash, &contextReader{ctx: ctx, reader: file}); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	post, err := file.Stat()
	if err != nil || !sameSnapshot(opened, post) {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	// Revalidate the pathname after opening and hashing. This catches a final
	// symlink/replacement/cleanup race before a body is handed to the transport.
	if _, err := validatePath(r.root, path, ref, opened); err != nil {
		return nil, err
	}

	body := &validatedFile{file: file, root: r.root, path: path, ref: ref, opened: opened}
	closeOnError = false
	return &webapi.Artifact{
		Ref:         ref,
		Name:        name,
		ContentType: contentType,
		ETag:        `"` + hex.EncodeToString(hash.Sum(nil)) + `"`,
		Size:        opened.Size(),
		ModTime:     opened.ModTime(),
		Body:        body,
	}, nil
}

func parseRef(ref string) (runID, name string, err error) {
	// Producers never percent-encode the frozen reference. Rejecting '%' also
	// rejects single and double URL-decoding traversal instead of guessing how
	// many decoding passes an upstream component may apply.
	if !strings.HasPrefix(ref, artifactPrefix) || strings.ContainsAny(ref, "%\\\r\n?#") {
		return "", "", &Error{Kind: InvalidRef, Ref: ref}
	}
	rest := strings.TrimPrefix(ref, artifactPrefix)
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "run_") {
		return "", "", &Error{Kind: InvalidRef, Ref: ref}
	}
	runID = strings.TrimPrefix(parts[0], "run_")
	name = parts[1]
	if !validRunID(runID) || !stepPattern.MatchString(name) {
		return "", "", &Error{Kind: InvalidRef, Ref: ref}
	}
	return runID, name, nil
}

func validRunID(value string) bool {
	return value != "" && value != "." && value != ".." && runIDPattern.MatchString(value)
}

func containedBy(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validatePath(root, path, ref string, expected os.FileInfo) (os.FileInfo, error) {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return nil, classifyOpenError(ref, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	runDir := filepath.Dir(path)
	runInfo, err := os.Lstat(runDir)
	if err != nil {
		return nil, classifyOpenError(ref, err)
	}
	if runInfo.Mode()&os.ModeSymlink != 0 || !runInfo.IsDir() {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, classifyOpenError(ref, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	if expected != nil && !os.SameFile(expected, info) {
		return nil, &Error{Kind: Forbidden, Ref: ref}
	}
	return info, nil
}

func classifyOpenError(ref string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return &Error{Kind: NotFound, Ref: ref}
	}
	return &Error{Kind: Forbidden, Ref: ref}
}

func sniffPNG(file *os.File) (string, error) {
	var head [512]byte
	n, err := file.ReadAt(head[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return http.DetectContentType(head[:n]), nil
}

func sameSnapshot(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode()
}

type validatedFile struct {
	file   *os.File
	root   string
	path   string
	ref    string
	opened os.FileInfo
}

func (f *validatedFile) Read(p []byte) (int, error) {
	n, err := f.file.Read(p)
	if errors.Is(err, io.EOF) {
		if validateErr := f.Validate(); validateErr != nil {
			return n, validateErr
		}
	}
	return n, err
}

func (f *validatedFile) Close() error { return f.file.Close() }

// Validate allows the HTTP transport to perform a second pathname/descriptor
// check immediately before it writes response headers.
func (f *validatedFile) Validate() error {
	if _, err := validatePath(f.root, f.path, f.ref, f.opened); err != nil {
		return err
	}
	info, err := f.file.Stat()
	if err != nil || !sameSnapshot(f.opened, info) {
		return &Error{Kind: Forbidden, Ref: f.ref}
	}
	return nil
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
