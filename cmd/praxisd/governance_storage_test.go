package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareGovernanceDSNUsesPrivateDataRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	t.Setenv("PRAXIS_DATA_DIR", root)
	dsn, err := prepareGovernanceDSN()
	if err != nil {
		t.Fatalf("prepareGovernanceDSN: %v", err)
	}
	if dsn != filepath.Join(root, "praxis.db") {
		t.Fatalf("dsn = %q", dsn)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("mode = %o", got)
	}
}
