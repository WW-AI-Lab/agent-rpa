package webapi

import (
	"errors"
	"net/url"
	"strings"
)

var ErrInvalidCanonicalLink = errors.New("webapi: invalid canonical link input")

type ArtifactDescriptor struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Previewable bool   `json:"previewable"`
	PreviewURL  string `json:"preview_url,omitempty"`
	DownloadURL string `json:"download_url"`
}

type SkillLinks struct {
	Detail     string `json:"detail"`
	Versions   string `json:"versions"`
	Diff       string `json:"diff"`
	Transition string `json:"transition,omitempty"`
}

func ArtifactLinks(runID, name string, previewable bool) (ArtifactDescriptor, error) {
	if !ValidIdentifier(runID) || runID == "" || !safePathAtom(name) {
		return ArtifactDescriptor{}, ErrInvalidCanonicalLink
	}
	base := APIPrefix + "/runs/" + url.PathEscape(runID) + "/artifacts/" + url.PathEscape(name)
	d := ArtifactDescriptor{Name: name, Previewable: previewable, DownloadURL: base + "?disposition=attachment"}
	if previewable {
		d.PreviewURL = base + "?disposition=inline"
	}
	return d, nil
}

func CanonicalSkillLinks(skillID, version string) (SkillLinks, error) {
	if _, err := DecodeSkillID(skillID); err != nil || version != "" && !ValidIdentifier(version) {
		return SkillLinks{}, ErrInvalidCanonicalLink
	}
	base := APIPrefix + "/skills/by-id/" + url.PathEscape(skillID)
	links := SkillLinks{Detail: base, Versions: base + "/versions", Diff: base + "/diff"}
	if version != "" {
		links.Transition = base + "/versions/" + url.PathEscape(version) + "/transition"
	}
	return links, nil
}

func ValidationReportDownloadURL(reportID string) (string, error) {
	if !safePathAtom(reportID) || !strings.HasPrefix(reportID, "vr1.") {
		return "", ErrInvalidCanonicalLink
	}
	return APIPrefix + "/batch-validation-reports/" + url.PathEscape(reportID), nil
}

func safePathAtom(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, "/\\%?#\r\n")
}
