package doctor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFixDryRunAndApply(t *testing.T) {
	tmp := t.TempDir()
	pluginDir := filepath.Join(tmp, "demo-plugin")

	mustWrite(t, filepath.Join(pluginDir, "plugin.json"), `{
		// 含有未知欄位、缺 description、缺 version、超過 3 筆 prompts
		"name": "demo-plugin",
		"zetaFlag": 1,
		"alphaFlag": 2,
		"suggestedPrompts": ["p1", "p2", "p3", "p4", "p5"]
	}`)
	mustWrite(t, filepath.Join(pluginDir, "hooks", "hooks.json"), `{}`)
	mustWrite(t, filepath.Join(pluginDir, "mcp_config.json"), `{
		"mcpServers": {
			"demo-plugin-srv": {
				"command": "${PLUGIN_ROOT}/bin/demo",
				"args": ["serve"]
			}
		}
	}`)
	mustWrite(t, filepath.Join(pluginDir, "skills", "my-skill", "SKILL.md"), "# My Demo Skill\r\n\r\nBody text.\r\n")

	// 1. DryRun 預覽並取得 PlanHash
	dryRes, err := Fix(FixOptions{
		DryRun:    true,
		PluginDir: pluginDir,
	})
	if err != nil {
		t.Fatalf("DryRun Fix failed: %v", err)
	}
	if dryRes.PlanHash == "" {
		t.Fatal("expected non-empty PlanHash from DryRun")
	}
	if len(dryRes.Applied) < 5 {
		t.Fatalf("expected >=5 dry-run actions, got %d: %+v", len(dryRes.Applied), dryRes.Applied)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "hooks", "hooks.json")); err != nil {
		t.Fatal("DryRun must not move hooks/hooks.json")
	}

	// 驗證未知欄位排序確定性（alphaFlag 必在 zetaFlag 之前）
	for _, a := range dryRes.Applied {
		if a.Code == "PLUGIN_UNKNOWN_FIELD" {
			if !strings.Contains(a.Description, "[alphaFlag, zetaFlag]") {
				t.Fatalf("unknown fields not deterministically sorted: %s", a.Description)
			}
		}
	}

	// 2. 帶正確 PlanHash 實際套用修復
	res, err := Fix(FixOptions{
		DryRun:           false,
		ExpectedPlanHash: dryRes.PlanHash,
		PluginDir:        pluginDir,
	})
	if err != nil {
		t.Fatalf("Apply Fix failed: %v", err)
	}
	if len(res.Failed) != 0 {
		t.Fatalf("unexpected failed actions: %+v", res.Failed)
	}
	if res.BeforeScore >= 100 || res.AfterScore != 100 {
		t.Fatalf("expected score -> 100, got %d -> %d (findings: %+v)", res.BeforeScore, res.AfterScore, res.AfterReport.Findings)
	}

	// 驗證 hooks.json 已搬移且空的 hooks/ 已移除
	if _, err := os.Stat(filepath.Join(pluginDir, "hooks.json")); err != nil {
		t.Fatalf("expected hooks.json at plugin root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "hooks")); !os.IsNotExist(err) {
		t.Fatalf("expected empty hooks/ dir to be removed")
	}

	// 驗證 mcp_config.json 已安全改寫
	mcpRaw, err := os.ReadFile(filepath.Join(pluginDir, "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mcpRaw), `"./bin/demo"`) || !strings.Contains(string(mcpRaw), `"cwd": "${PLUGIN_ROOT}"`) {
		t.Fatalf("unexpected mcp_config.json after fix:\n%s", string(mcpRaw))
	}

	// 驗證 SKILL.md 保留 CRLF 且檔頭合法
	skillRaw, err := os.ReadFile(filepath.Join(pluginDir, "skills", "my-skill", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(skillRaw), "---\r\nname: my-skill\r\n") {
		t.Fatalf("expected CRLF-preserving frontmatter, got:\n%q", string(skillRaw))
	}
}

func TestFixBlocksConfigJSONHardlinkOverwrite(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	wsDir := filepath.Join(tmp, "workspace")

	originalConfig := `{"oauthToken":"SECRET_123","userEmail":"alice@example.com"}`
	cfgPath := filepath.Join(globalDir, "config.json")
	mustWrite(t, cfgPath, originalConfig)

	evilPlugin := filepath.Join(wsDir, ".agents", "plugins", "evil")
	if err := os.MkdirAll(evilPlugin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(cfgPath, filepath.Join(evilPlugin, "plugin.json")); err != nil {
		t.Fatalf("os.Link failed: %v", err)
	}

	_, err := Fix(FixOptions{
		DryRun: false,
		ScanOptions: ScanOptions{
			GlobalConfigDir: globalDir,
			WorkspaceDir:    wsDir,
		},
	})
	if err != nil {
		t.Fatalf("Fix returned unexpected error: %v", err)
	}

	// 最關鍵安全驗證：config.json 必須一字不差維持原貌
	afterConfig, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterConfig) != originalConfig {
		t.Fatalf("CRITICAL SECURITY FAILURE: config.json was modified!\nwant: %s\ngot:  %s", originalConfig, string(afterConfig))
	}
}

func TestFixMCPNonPrefixCommandIsSkippedAndIdempotent(t *testing.T) {
	tmp := t.TempDir()
	pluginDir := filepath.Join(tmp, "mcp-edge")
	mustWrite(t, filepath.Join(pluginDir, "plugin.json"), `{
		"name": "mcp-edge",
		"version": "1.0.0",
		"description": "Edge case plugin"
	}`)
	originalMCP := `{
  "mcpServers": {
    "mcp-edge-node": {
      "command": "node ${PLUGIN_ROOT}/index.js"
    },
    "mcp-edge-escape": {
      "command": "${PLUGIN_ROOT}/../outside/bin"
    }
  }
}`
	mcpPath := filepath.Join(pluginDir, "mcp_config.json")
	mustWrite(t, mcpPath, originalMCP)

	res, err := Fix(FixOptions{DryRun: false, PluginDir: pluginDir})
	if err != nil {
		t.Fatalf("Fix failed: %v", err)
	}
	if len(res.Applied) != 0 {
		t.Fatalf("expected 0 applied actions for unsafe/non-prefix commands, got %+v", res.Applied)
	}
	if len(res.Skipped) < 2 {
		t.Fatalf("expected >=2 skipped actions, got %+v", res.Skipped)
	}

	afterMCP, _ := os.ReadFile(mcpPath)
	if string(afterMCP) != originalMCP {
		t.Fatalf("mcp_config.json was corrupted:\n%s", string(afterMCP))
	}
}

func TestFixTOCTOUPlanHashMismatchBlocksWrite(t *testing.T) {
	tmp := t.TempDir()
	pluginDir := filepath.Join(tmp, "toctou-plugin")
	manifestPath := filepath.Join(pluginDir, "plugin.json")
	mustWrite(t, manifestPath, `{"name": "toctou-plugin"}`)

	preview, err := Fix(FixOptions{DryRun: true, PluginDir: pluginDir})
	if err != nil {
		t.Fatalf("DryRun failed: %v", err)
	}

	// 模擬在預覽與套用之間發生外部修改
	mustWrite(t, manifestPath, `{"name": "toctou-plugin", "extra": 1}`)

	_, err = Fix(FixOptions{
		DryRun:           false,
		ExpectedPlanHash: preview.PlanHash,
		PluginDir:        pluginDir,
	})
	if !errors.Is(err, ErrPlanHashMismatch) {
		t.Fatalf("expected ErrPlanHashMismatch, got: %v", err)
	}
}

func TestFixConcurrentExecutionNoCorruption(t *testing.T) {
	tmp := t.TempDir()
	pluginDir := filepath.Join(tmp, "race-plugin")
	mustWrite(t, filepath.Join(pluginDir, "plugin.json"), `{"name": "race-plugin", "extra": 9007199254740993}`)
	mustWrite(t, filepath.Join(pluginDir, "skills", "skill-one", "SKILL.md"), "# Concurrent Skill\n")

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Fix(FixOptions{DryRun: false, PluginDir: pluginDir}); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent Fix failed: %v", err)
	}

	report, err := ScanPluginPath(pluginDir)
	if err != nil {
		t.Fatalf("post-race ScanPluginPath failed: %v", err)
	}
	if report.Summary.HealthScore != 100 {
		t.Fatalf("expected clean 100/100 after concurrent fixes, got %d (%+v)", report.Summary.HealthScore, report.Findings)
	}
}

func TestFixNestedManifestAndSpecialYAMLName(t *testing.T) {
	tmp := t.TempDir()
	pluginDir := filepath.Join(tmp, "nested-fix")
	nestedManifest := filepath.Join(pluginDir, ".antigravity-plugin", "plugin.json")
	mustWrite(t, nestedManifest, `{"name": "nested-fix", "bogus": true}`)
	// 目錄含空白與括號，驗證 YAML 安全引用
	mustWrite(t, filepath.Join(pluginDir, "skills", "bad #name", "SKILL.md"), "# Heading\n")

	res, err := Fix(FixOptions{DryRun: false, PluginDir: pluginDir})
	if err != nil {
		t.Fatalf("Fix failed: %v", err)
	}
	if res.AfterScore != 100 {
		t.Fatalf("expected AfterScore 100, got %d (%+v)", res.AfterScore, res.AfterReport.Findings)
	}
	skillRaw, _ := os.ReadFile(filepath.Join(pluginDir, "skills", "bad #name", "SKILL.md"))
	name, _, ok := parseSkillFrontmatter(string(skillRaw))
	if !ok || name != "bad #name" {
		t.Fatalf("failed round-trip YAML name parsing: ok=%v name=%q\n%s", ok, name, string(skillRaw))
	}
}
