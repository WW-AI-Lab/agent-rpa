package webapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestConsoleContractFixtureManifestIsSafe(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "test", "contracts", "webapi", "v1")
	raw, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		APIVersion string `json:"api_version"`
		Fixtures   []struct {
			ID            string `json:"id"`
			Method        string `json:"method"`
			RouteTemplate string `json:"route_template"`
			FixtureFile   string `json:"fixture_file"`
			Status        int    `json:"status"`
		} `json:"fixtures"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.APIVersion != "v1" || len(manifest.Fixtures) < 10 {
		t.Fatalf("incomplete manifest: %+v", manifest)
	}
	for _, fixture := range manifest.Fixtures {
		if fixture.ID == "" || fixture.Method == "" || !strings.HasPrefix(fixture.RouteTemplate, APIPrefix+"/") || fixture.Status < 200 {
			t.Errorf("invalid fixture entry: %+v", fixture)
		}
		fixtureRaw, err := os.ReadFile(filepath.Join(root, fixture.FixtureFile))
		if err != nil {
			t.Fatal(err)
		}
		lower := strings.ToLower(string(fixtureRaw))
		for _, forbidden := range []string{"bearer ", "/users/", "cookie", "api_key", "file://"} {
			if strings.Contains(lower, forbidden) {
				t.Errorf("fixture %s contains %q", fixture.FixtureFile, forbidden)
			}
		}
	}
}

func TestConsoleEnvelopeFixturesMatchRuntimeContracts(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "test", "contracts", "webapi", "v1")
	cases := map[string]Envelope{
		"success.json": {
			Data: CapabilityStatus{Status: AvailabilityAvailable}, Error: nil,
			Meta: Meta{RequestID: "req_fixture"},
		},
		"unavailable.json": {
			Data: nil, Error: &APIError{Code: CodeCapabilityUnavailable, Message: "capability unavailable"},
			Meta: Meta{RequestID: "req_fixture"},
		},
		"error.json": {
			Data: nil, Error: &APIError{Code: CodeInvalidRequest, Message: "request is invalid"},
			Meta: Meta{RequestID: "req_fixture"},
		},
	}
	for name, want := range cases {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		var got Envelope
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("%s drifted: got %s want %s", name, gotJSON, wantJSON)
		}
	}
}
