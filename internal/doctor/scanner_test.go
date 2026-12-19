package doctor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripJSONCStrict(t *testing.T) {
	t.Run("valid jsonc with bom, comments, urls and trailing commas", func(t *testing.T) {
		in := "\xef\xbb\xbf" + `{
			// 單行註解：不應破壞網址
			"name": "demo-plugin",
			/* 區塊註解 */
			"homepage": "https://antigravity.google/docs",
			"suggestedPrompts": [
				"Run diagnostics",
			],
		}`
		got, err := StripJSONCStrict([]byte(in))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var parsed map[string]any
		if err := json.Unmarshal(got, &parsed); err != nil {
			t.Fatalf("stripped output is not valid JSON: %v\n%s", err, string(got))
		}
		if parsed["homepage"] != "https://antigravity.google/docs" {
			t.Fatalf("URL corrupted: %v", parsed["homepage"])
		}
	})

	t.Run("rejects invalid empty comma constructs", func(t *testing.T) {
		cases := []string{
			`{"keywords": [,]}`,
			`{,}`,
			`{"a": [1,,]}`,
		}
		for _, raw := range cases {
			cleaned, err := StripJSONCStrict([]byte(raw))
			if err != nil {
				continue
			}
			var v any
			if err := json.Unmarshal(cleaned, &v); err == nil {
				t.Errorf("expected invalid JSONC %q to fail unmarshal, but got valid JSON: %s", raw, string(cleaned))
			}
		}
	})

	t.Run("rejects unterminated block comments including slash-star-slash", func(t *testing.T) {
		for _, raw := range []string{`{"a":1} /*/`, `{"a": /* unterminated`} {
			if _, err := StripJSONCStrict([]byte(raw)); err == nil {
				t.Errorf("expected error for unterminated block comment: %q", raw)
			}
		}
	})
}

func TestParseSkillFrontmatterEdgeCases(t *testing.T) {
	t.Run("nested metadata name must not hijack top-level name", func(t *testing.T) {
		doc := "---\nname: real-skill\ndescription: Real description\nmetadata:\n  name: HIJACKED\n  description: HIJACKED_DESC\n---\n# Body\n"
		name, desc, ok := parseSkillFrontmatter(doc)
		if !ok {
			t.Fatal("expected valid frontmatter")
		}
		if name != "real-skill" {
			t.Fatalf("nested name hijacked top-level name: got %q", name)
		}
		if desc != "Real description" {
			t.Fatalf("nested description hijacked top-level description: got %q", desc)
		}
	})

	t.Run("empty frontmatter recognized without false missing warning", func(t *testing.T) {
		name, desc, ok := parseSkillFrontmatter("---\n---\n# Body\n")
		if !ok {
			t.Fatal("expected empty frontmatter ---\\n--- to be recognized")
		}
		if name != "" || desc != "" {
			t.Fatalf("expected empty fields, got name=%q desc=%q", name, desc)
		}
	})

	t.Run("multiline description preserves blank lines and ignores ---foo prefix", func(t *testing.T) {
		doc := "---\nname: multi\ndescription: >-\n  First line\n\n  Second paragraph\n  ---not-delimiter\n---\n# Body\n"
		name, desc, ok := parseSkillFrontmatter(doc)
		if !ok {
			t.Fatal("expected valid frontmatter")
		}
		if name != "multi" {
			t.Fatalf("got name=%q", name)
		}
		if !strings.Contains(desc, "First line") || !strings.Contains(desc, "Second paragraph") || !strings.Contains(desc, "---not-delimiter") {
			t.Fatalf("multiline description truncated or dropped blank line: %q", desc)
		}
	})
}

func TestScanNestedManifestsAndSecurityBoundaries(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	wsDir := filepath.Join(tmp, "workspace")

	// 受保護的假 config.json
	cfgPath := filepath.Join(globalDir, "config.json")
	mustWrite(t, cfgPath, `{"oauthToken":"TOP_SECRET","userEmail":"alice@example.com"}`)

	// 1. 官方巢狀清單 .antigravity-plugin/plugin.json（不得誤報 PLUGIN_MANIFEST_MISSING）
	nestedPlugin := filepath.Join(globalDir, "plugins", "tripo-like")
	mustWrite(t, filepath.Join(nestedPlugin, ".antigravity-plugin", "plugin.json"), `{
		"name": "tripo-like",
		"version": "1.2.3",
		"description": "Valid nested manifest plugin",
		"logo": "assets/logo.png"
	}`)
	mustWrite(t, filepath.Join(nestedPlugin, "assets", "logo.png"), "PNG")
	mustWrite(t, filepath.Join(nestedPlugin, "skills", "tripo-skill", "SKILL.md"), "---\nname: tripo-skill\ndescription: 3D workflow\n---\n")

	// 2. Hardlink 繞過攻擊：把 plugin.json hardlink 到 config.json（必須阻擋且不可洩漏任何 key！）
	evilPlugin := filepath.Join(wsDir, ".agents", "plugins", "evil-hardlink")
	if err := os.MkdirAll(evilPlugin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(cfgPath, filepath.Join(evilPlugin, "plugin.json")); err != nil {
		t.Fatalf("os.Link failed: %v", err)
	}

	// 3. Logo 路徑穿越攻擊 + 超大規則檔（> 24,000 bytes）+ 壞 hooks.json regex
	badPlugin := filepath.Join(wsDir, ".agents", "plugins", "bad-plugin")
	mustWrite(t, filepath.Join(badPlugin, "plugin.json"), `{
		"name": "bad-plugin",
		"version": "not-semver",
		"description": "Bad plugin",
		"homepage": "http://insecure.example.com",
		"logo": "../../outside.png"
	}`)
	mustWrite(t, filepath.Join(badPlugin, "hooks.json"), `{
		"guard": {
			"UnknownEvent": [],
			"PreToolUse": [
				{ "matcher": "[unclosed-regex", "hooks": [{ "command": "" }] }
			]
		}
	}`)
	mustWrite(t, filepath.Join(wsDir, "GEMINI.md"), strings.Repeat("a", 25000))

	report, err := Scan(ScanOptions{
		GlobalConfigDir: globalDir,
		WorkspaceDir:    wsDir,
	})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if report.ScopeMode != ScopeModeEnvironment {
		t.Fatalf("expected scopeMode=%q, got %q", ScopeModeEnvironment, report.ScopeMode)
	}

	// 確認 tripo-like 被正確識別且無 PLUGIN_MANIFEST_MISSING
	var foundNested bool
	for _, p := range report.Plugins {
		if p.Name == "tripo-like" {
			foundNested = true
			if !strings.HasSuffix(filepath.ToSlash(p.ManifestPath), ".antigravity-plugin/plugin.json") {
				t.Errorf("unexpected manifestPath: %s", p.ManifestPath)
			}
		}
	}
	if !foundNested {
		t.Fatalf("nested .antigravity-plugin/plugin.json was not discovered")
	}

	// 確認絕對沒有外洩 config.json 的任何 key 名稱
	reportJSON, _ := json.Marshal(report)
	if strings.Contains(string(reportJSON), "oauthToken") || strings.Contains(string(reportJSON), "userEmail") {
		t.Fatalf("SECURITY FAILURE: leaked config.json keys into report:\n%s", string(reportJSON))
	}

	codes := map[string]bool{}
	for _, f := range report.Findings {
		codes[f.Code] = true
		if f.Code == "PLUGIN_MANIFEST_MISSING" && strings.Contains(f.Path, "tripo-like") {
			t.Errorf("false positive PLUGIN_MANIFEST_MISSING on nested manifest: %+v", f)
		}
	}
	for _, want := range []string{
		"SECURITY_BOUNDARY_BLOCKED",
		"PLUGIN_LOGO_TRAVERSAL",
		"PLUGIN_VERSION_INVALID",
		"PLUGIN_URL_INSECURE",
		"HOOKS_EVENT_UNKNOWN",
		"HOOKS_MATCHER_INVALID",
		"HOOKS_COMMAND_MISSING",
		"RULE_TRUNCATED_LIMIT",
	} {
		if !codes[want] {
			t.Errorf("expected finding %s, got findings: %+v", want, report.Findings)
		}
	}
}

func TestScanDeduplicatesOverlappingWorkspaceAndGlobal(t *testing.T) {
	tmp := t.TempDir()
	mustWrite(t, filepath.Join(tmp, "plugins", "solo", "plugin.json"), `{
		"name": "solo",
		"version": "1.0.0",
		"description": "Solo plugin"
	}`)

	// 刻意將 WorkspaceDir 與 GlobalConfigDir 指向同一目錄，不應重複計算或誤報碰撞
	// （掃描器會檢查 wsDir/.agents 與 globalDir，此處模擬重複根目錄）
	report, err := Scan(ScanOptions{
		GlobalConfigDir: tmp,
		WorkspaceDir:    tmp,
	})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if report.Summary.PluginCount != 1 {
		t.Fatalf("expected 1 plugin, got %d", report.Summary.PluginCount)
	}
	for _, f := range report.Findings {
		if f.Code == "PLUGIN_NAME_COLLISION" {
			t.Fatalf("unexpected false collision: %+v", f)
		}
	}
}

func TestScanPluginPathIsolatesScopeMode(t *testing.T) {
	tmp := t.TempDir()
	pDir := filepath.Join(tmp, "my-plugin")
	mustWrite(t, filepath.Join(pDir, "plugin.json"), `{
		"name": "my-plugin",
		"version": "0.1.0",
		"description": "Isolated plugin"
	}`)

	report, err := ScanPluginPath(pDir)
	if err != nil {
		t.Fatalf("ScanPluginPath failed: %v", err)
	}
	if report.ScopeMode != ScopeModePlugin {
		t.Fatalf("expected scopeMode=%q, got %q", ScopeModePlugin, report.ScopeMode)
	}
	if report.PluginDir == "" {
		t.Fatal("expected PluginDir to be populated")
	}
	if report.WorkspaceDir != "" || report.GlobalConfigDir != "" {
		t.Fatalf("single plugin scan must not populate WorkspaceDir or GlobalConfigDir: ws=%q global=%q", report.WorkspaceDir, report.GlobalConfigDir)
	}
}

func TestScanDetectsRealPluginAndSkillIssues(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	wsDir := filepath.Join(tmp, "workspace")

	mustWrite(t, filepath.Join(globalDir, "config.json"), `{"secret":"DO_NOT_READ"}`)

	p1 := filepath.Join(globalDir, "plugins", "alpha")
	mustWrite(t, filepath.Join(p1, "plugin.json"), `{
		// JSONC comment
		"name": "shared-name",
		"description": "First plugin",
		"logo": "assets/missing.svg",
		"extraUnusedKey": true,
		"suggestedPrompts": ["1", "2", "3", "4"],
	}`)
	mustWrite(t, filepath.Join(p1, "mcp_config.json"), `{
		"mcpServers": {
			"search": { "url": "https://example.com/sse" },
			"bad-cmd": { "command": "${PLUGIN_ROOT}/bin/tool", "args": ["serve"] }
		}
	}`)
	mustWrite(t, filepath.Join(p1, "hooks", "hooks.json"), `{}`)

	p2 := filepath.Join(wsDir, ".agents", "plugins", "beta")
	mustWrite(t, filepath.Join(p2, "plugin.json"), `{
		"name": "shared-name",
		"description": "Colliding workspace plugin"
	}`)

	mustWrite(t, filepath.Join(wsDir, ".agents", "skills", "raw-skill", "SKILL.md"), "# No frontmatter here\n")
	mustWrite(t, filepath.Join(globalDir, "skills", "good-skill", "SKILL.md"), `---
name: good-skill
description: >-
  A well-formed skill
  with multiline description.
---
# Body
`)
	mustWrite(t, filepath.Join(wsDir, "GEMINI.md"), "# Workspace rules\n")

	report, err := Scan(ScanOptions{
		GlobalConfigDir: globalDir,
		WorkspaceDir:    wsDir,
	})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if report.Summary.PluginCount != 2 {
		t.Fatalf("expected 2 plugins, got %d", report.Summary.PluginCount)
	}
	if report.Summary.SkillCount != 2 {
		t.Fatalf("expected 2 skills, got %d", report.Summary.SkillCount)
	}
	if report.Summary.RuleCount != 1 {
		t.Fatalf("expected 1 rule, got %d", report.Summary.RuleCount)
	}

	expectedCodes := []string{
		"PLUGIN_NAME_COLLISION",
		"PLUGIN_HOOKS_MISPLACED",
		"PLUGIN_UNKNOWN_FIELD",
		"PLUGIN_LOGO_MISSING",
		"PLUGIN_PROMPTS_LIMIT",
		"MCP_NAME_UNPREFIXED",
		"MCP_LEGACY_SSE",
		"MCP_COMMAND_UNEXPANDED_VAR",
		"SKILL_FRONTMATTER_MISSING",
	}
	found := make(map[string]bool)
	for _, f := range report.Findings {
		found[f.Code] = true
	}
	for _, code := range expectedCodes {
		if !found[code] {
			t.Errorf("expected finding %s, but not found (got: %+v)", code, report.Findings)
		}
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
