package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFixDryRunAndApply(t *testing.T) {
	tmp := t.TempDir()
	pluginDir := filepath.Join(tmp, "demo-plugin")

	// 刻意建立多項可自動修復的問題
	mustWrite(t, filepath.Join(pluginDir, "plugin.json"), `{
		// 含有未知欄位、缺 description、超過 3 筆 prompts
		"name": "demo-plugin",
		"unknownExperimentalFlag": 123,
		"suggestedPrompts": ["p1", "p2", "p3", "p4", "p5"]
	}`)
	mustWrite(t, filepath.Join(pluginDir, "hooks", "hooks.json"), `{"hooks":{}}`)
	mustWrite(t, filepath.Join(pluginDir, "mcp_config.json"), `{
		"mcpServers": {
			"demo-plugin-srv": {
				"command": "${PLUGIN_ROOT}/bin/demo",
				"args": ["serve"]
			}
		}
	}`)
	mustWrite(t, filepath.Join(pluginDir, "skills", "my-skill", "SKILL.md"), "# My Demo Skill\n\nBody text.\n")

	// 1. 先跑 DryRun：確認回報預計動作但完全不修改任何檔案
	dryRes, err := Fix(FixOptions{
		DryRun:    true,
		PluginDir: pluginDir,
	})
	if err != nil {
		t.Fatalf("DryRun Fix failed: %v", err)
	}
	if len(dryRes.Applied) < 5 {
		t.Fatalf("expected >=5 dry-run actions, got %d: %+v", len(dryRes.Applied), dryRes.Applied)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "hooks", "hooks.json")); err != nil {
		t.Fatal("DryRun must not move hooks/hooks.json")
	}

	// 2. 實際執行修復：確認所有可自動修問題一次歸零、分數回到 100
	res, err := Fix(FixOptions{
		DryRun:    false,
		PluginDir: pluginDir,
	})
	if err != nil {
		t.Fatalf("Apply Fix failed: %v", err)
	}
	if res.BeforeScore >= 100 {
		t.Fatalf("expected BeforeScore < 100, got %d", res.BeforeScore)
	}
	if res.AfterScore != 100 {
		t.Fatalf("expected AfterScore == 100 after fix, got %d (remaining findings: %+v)", res.AfterScore, res.AfterReport.Findings)
	}

	// 驗證 hooks.json 已搬到根目錄，且空的 hooks/ 已移除
	if _, err := os.Stat(filepath.Join(pluginDir, "hooks.json")); err != nil {
		t.Fatalf("expected hooks.json at plugin root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "hooks")); !os.IsNotExist(err) {
		t.Fatalf("expected empty hooks/ dir to be removed")
	}

	// 驗證 mcp_config.json 已改寫成 ./bin/demo + cwd: ${PLUGIN_ROOT}
	mcpRaw, err := os.ReadFile(filepath.Join(pluginDir, "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	mcpStr := string(mcpRaw)
	if !strings.Contains(mcpStr, `"./bin/demo"`) || !strings.Contains(mcpStr, `"cwd": "${PLUGIN_ROOT}"`) {
		t.Fatalf("unexpected mcp_config.json after fix:\n%s", mcpStr)
	}

	// 驗證 SKILL.md 檔頭已補上 frontmatter
	skillRaw, err := os.ReadFile(filepath.Join(pluginDir, "skills", "my-skill", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(skillRaw), "---\nname: my-skill\n") {
		t.Fatalf("unexpected SKILL.md after fix:\n%s", string(skillRaw))
	}
}
