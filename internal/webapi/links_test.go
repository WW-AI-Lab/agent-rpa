package webapi

import (
	"strings"
	"testing"
)

func TestCanonicalLinksStayRelativeAndVersioned(t *testing.T) {
	id, err := EncodeSkillID("folder/search@ecom-x")
	if err != nil {
		t.Fatal(err)
	}
	links, err := CanonicalSkillLinks(id, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := ArtifactLinks("run_1", "step3.png", true)
	if err != nil {
		t.Fatal(err)
	}
	report, err := ValidationReportDownloadURL("vr1.00112233445566778899aabbccddeeff.0123456789abcdef.csv")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{links.Detail, links.Versions, links.Diff, links.Transition, descriptor.PreviewURL, descriptor.DownloadURL, report} {
		if !strings.HasPrefix(value, "/api/v1/") || strings.Contains(value, "://") {
			t.Errorf("non-canonical link %q", value)
		}
	}
}

func TestCanonicalLinksRejectUnsafeAtoms(t *testing.T) {
	for _, tc := range [][2]string{{"../run", "step1.png"}, {"run_1", "../step1.png"}, {"run_1", "%252e.png"}} {
		if _, err := ArtifactLinks(tc[0], tc[1], true); err == nil {
			t.Errorf("ArtifactLinks(%q,%q) accepted", tc[0], tc[1])
		}
	}
	for _, id := range []string{"", "https://example.test/report", "vr1.%252e.csv"} {
		if _, err := ValidationReportDownloadURL(id); err == nil {
			t.Errorf("ValidationReportDownloadURL(%q) accepted", id)
		}
	}
}
