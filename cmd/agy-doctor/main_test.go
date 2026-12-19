package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLISubcommandsAndPositionalRejection(t *testing.T) {
	t.Run("version and help exit 0", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		if code := runCLI([]string{"version"}, &out, &errBuf); code != 0 {
			t.Fatalf("expected exit 0, got %d", code)
		}
		if !strings.Contains(out.String(), "agy-doctor") {
			t.Fatalf("unexpected version output: %s", out.String())
		}
		out.Reset()
		if code := runCLI([]string{"help"}, &out, &errBuf); code != 0 {
			t.Fatalf("expected exit 0, got %d", code)
		}
	})

	t.Run("rejects unexpected positional argument instead of silently scanning global", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := runCLI([]string{"scan", "./plugin", "--json"}, &out, &errBuf)
		if code != 2 {
			t.Fatalf("expected exit 2 for unexpected positional arg, got %d (stdout=%s stderr=%s)", code, out.String(), errBuf.String())
		}
		if !strings.Contains(errBuf.String(), "unexpected positional argument") {
			t.Fatalf("expected clear error message, got: %s", errBuf.String())
		}
	})

	t.Run("scan and fix single plugin with --plan-hash", func(t *testing.T) {
		tmp := t.TempDir()
		pDir := filepath.Join(tmp, "cli-plugin")
		if err := os.MkdirAll(pDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pDir, "plugin.json"), []byte(`{"name":"cli-plugin","bogus":1}`), 0o644); err != nil {
			t.Fatal(err)
		}

		// Dry-run JSON to capture planHash
		var out, errBuf bytes.Buffer
		code := runCLI([]string{"fix", "--plugin", pDir, "--dry-run", "--json"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected dry-run exit 0 (non-strict), got %d (stderr=%s)", code, errBuf.String())
		}
		var fixOut struct {
			PlanHash string `json:"planHash"`
		}
		if err := json.Unmarshal(out.Bytes(), &fixOut); err != nil || fixOut.PlanHash == "" {
			t.Fatalf("failed to decode planHash: err=%v raw=%s", err, out.String())
		}

		// Apply with matching planHash and strict check -> exit 0 (score 100)
		out.Reset()
		errBuf.Reset()
		code = runCLI([]string{"fix", "--plugin", pDir, "--plan-hash", fixOut.PlanHash, "--strict"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected apply+strict exit 0, got %d (stdout=%s stderr=%s)", code, out.String(), errBuf.String())
		}

		// Verify strict scan exits 0
		out.Reset()
		errBuf.Reset()
		code = runCLI([]string{"scan", "--plugin", pDir, "--strict"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected clean strict scan exit 0, got %d (stdout=%s)", code, out.String())
		}
	})
}
