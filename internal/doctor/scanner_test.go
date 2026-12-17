package doctor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStripJSONC(t *testing.T) {
	in := "\xef\xbb\xbf" + `{
		// 單行註解：不應破壞網址
		"name": "demo-plugin",
		/* 區塊註解 */
		"homepage": "https://antigravity.google/docs",
		"suggestedPrompts": [
			"Run diagnostics",
		],
	}`
	got := string(StripJSONC([]byte(in)))
	if got == "" {
		t.Fatal("expected non-empty stripped JSON")
	}
	if !contains(got, `"https://antigravity.google/docs"`) {
		t.Fatalf("URL inside string was corrupted: %s", got)
	}
}

func TestScanDetectsRealPluginAndSkillIssues(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	wsDir := filepath.Join(tmp, "workspace")

	// 建立 config.json 放入敏感假資料，確認掃描器完全不碰它
	mustWrite(t, filepath.Join(globalDir, "config.json"), `{"secret":"DO_NOT_READ"}`)

	// 外掛 1（正常但有未知欄位與過多 prompts + 通用 MCP 名稱）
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

	// 外掛 2（刻意與外掛 1 同名，觸發 PLUGIN_NAME_COLLISION）
	p2 := filepath.Join(wsDir, ".agents", "plugins", "beta")
	mustWrite(t, filepath.Join(p2, "plugin.json"), `{
		"name": "shared-name",
		"description": "Colliding workspace plugin"
	}`)

	// 缺少 frontmatter 的 Skill
	mustWrite(t, filepath.Join(wsDir, ".agents", "skills", "raw-skill", "SKILL.md"), "# No frontmatter here\n")

	// 正常帶多行 description 的 Skill
	mustWrite(t, filepath.Join(globalDir, "skills", "good-skill", "SKILL.md"), `---
name: good-skill
description: >-
  A well-formed skill
  with multiline description.
---
# Body
`)

	// 工作區 GEMINI.md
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

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexStr(s, sub) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
