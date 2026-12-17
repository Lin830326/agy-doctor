package doctor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FixOptions 控制自動修復行為。
type FixOptions struct {
	// DryRun 為 true 時只計算並回報預計動作，不實際寫入或搬移任何檔案。
	DryRun bool `json:"dryRun,omitempty"`
	// PluginDir 若指定，只對該單一外掛資料夾掃描與修復。
	PluginDir string `json:"pluginDir,omitempty"`
	// ScanOptions 用於全域／工作區掃描範圍（當 PluginDir 為空時生效）。
	ScanOptions
}

// FixAction 記錄單一修復動作的執行結果。
type FixAction struct {
	Code        string `json:"code"`
	Path        string `json:"path"`
	Description string `json:"description"`
	Status      string `json:"status"` // "applied", "dry_run", "skipped", "failed"
	Reason      string `json:"reason,omitempty"`
}

// FixResult 彙整修復前後的分數變化、所有動作與最新診斷報告。
type FixResult struct {
	DryRun      bool        `json:"dryRun"`
	BeforeScore int         `json:"beforeScore"`
	AfterScore  int         `json:"afterScore"`
	Applied     []FixAction `json:"applied"`
	Skipped     []FixAction `json:"skipped"`
	AfterReport *Report     `json:"afterReport"`
}

// autoFixableCodes 列出支援安全自動修復的診斷代碼。
var autoFixableCodes = map[string]bool{
	"PLUGIN_HOOKS_MISPLACED":     true,
	"PLUGIN_UNKNOWN_FIELD":       true,
	"PLUGIN_PROMPTS_LIMIT":       true,
	"PLUGIN_DESCRIPTION_MISSING": true,
	"PLUGIN_VERSION_MISSING":     true,
	"MCP_COMMAND_UNEXPANDED_VAR": true,
	"SKILL_FRONTMATTER_MISSING":  true,
}

// IsAutoFixable 回傳指定 Finding 代碼是否可被自動修復引擎安全處理。
func IsAutoFixable(code string) bool {
	return autoFixableCodes[code]
}

// Fix 執行掃描並針對所有支援安全修復的 Finding 進行修正（或 DryRun 預覽）。
// 安全邊界：絕不讀取或寫入任何 config.json，亦不會刪除使用者的程式碼或規則內容。
func Fix(opts FixOptions) (*FixResult, error) {
	before, err := runScopedScan(opts)
	if err != nil {
		return nil, err
	}

	res := &FixResult{
		DryRun:      opts.DryRun,
		BeforeScore: before.Summary.HealthScore,
		AfterScore:  before.Summary.HealthScore,
		Applied:     []FixAction{},
		Skipped:     []FixAction{},
		AfterReport: before,
	}

	// 針對同一檔案的多次 plugin.json 修復做去重，避免重複寫入
	fixedManifest := make(map[string]bool)
	fixedMCP := make(map[string]bool)

	for _, f := range before.Findings {
		// 雙重保險：確保任何路徑都不會碰觸 config.json
		if strings.EqualFold(filepath.Base(f.Path), "config.json") {
			res.Skipped = append(res.Skipped, FixAction{
				Code:        f.Code,
				Path:        f.Path,
				Description: "Skipped protected config file",
				Status:      "skipped",
				Reason:      "Security boundary forbids modifying config.json",
			})
			continue
		}

		switch f.Code {
		case "PLUGIN_HOOKS_MISPLACED":
			act := fixMisplacedHooks(f.Path, opts.DryRun)
			appendAction(res, act)

		case "PLUGIN_UNKNOWN_FIELD", "PLUGIN_PROMPTS_LIMIT", "PLUGIN_DESCRIPTION_MISSING", "PLUGIN_VERSION_MISSING":
			if fixedManifest[f.Path] {
				continue
			}
			fixedManifest[f.Path] = true
			actions := fixPluginManifest(f.Path, opts.DryRun)
			for _, act := range actions {
				appendAction(res, act)
			}

		case "MCP_COMMAND_UNEXPANDED_VAR":
			if fixedMCP[f.Path] {
				continue
			}
			fixedMCP[f.Path] = true
			actions := fixMCPConfig(f.Path, opts.DryRun)
			for _, act := range actions {
				appendAction(res, act)
			}

		case "SKILL_FRONTMATTER_MISSING":
			act := fixSkillFrontmatter(f.Path, opts.DryRun)
			appendAction(res, act)

		default:
			// 需要人工決策的問題（例如名稱碰撞、缺檔、舊版 SSE）一律安全略過
			res.Skipped = append(res.Skipped, FixAction{
				Code:        f.Code,
				Path:        f.Path,
				Description: f.Title,
				Status:      "skipped",
				Reason:      "Requires manual review (no unsafe guesses)",
			})
		}
	}

	if !opts.DryRun && len(res.Applied) > 0 {
		after, err := runScopedScan(opts)
		if err != nil {
			return nil, err
		}
		res.AfterReport = after
		res.AfterScore = after.Summary.HealthScore
	}

	return res, nil
}

func runScopedScan(opts FixOptions) (*Report, error) {
	if strings.TrimSpace(opts.PluginDir) != "" {
		return ScanPluginPath(opts.PluginDir)
	}
	return Scan(opts.ScanOptions)
}

func appendAction(res *FixResult, act FixAction) {
	if act.Status == "applied" || act.Status == "dry_run" {
		res.Applied = append(res.Applied, act)
	} else {
		res.Skipped = append(res.Skipped, act)
	}
}

// fixMisplacedHooks 將 <plugin>/hooks/hooks.json 搬移到 <plugin>/hooks.json。
func fixMisplacedHooks(nestedPath string, dryRun bool) FixAction {
	hooksDir := filepath.Dir(nestedPath)
	pluginDir := filepath.Dir(hooksDir)
	targetPath := filepath.Join(pluginDir, "hooks.json")

	if _, err := os.Stat(targetPath); err == nil {
		return FixAction{
			Code:        "PLUGIN_HOOKS_MISPLACED",
			Path:        nestedPath,
			Description: "Move hooks/hooks.json to plugin root",
			Status:      "skipped",
			Reason:      "Root hooks.json already exists; skipped to avoid overwrite",
		}
	}

	if dryRun {
		return FixAction{
			Code:        "PLUGIN_HOOKS_MISPLACED",
			Path:        nestedPath,
			Description: fmt.Sprintf("Move hooks/hooks.json -> %s", targetPath),
			Status:      "dry_run",
		}
	}

	if err := os.Rename(nestedPath, targetPath); err != nil {
		return FixAction{
			Code:        "PLUGIN_HOOKS_MISPLACED",
			Path:        nestedPath,
			Description: "Move hooks/hooks.json to plugin root",
			Status:      "failed",
			Reason:      err.Error(),
		}
	}

	// Remove empty hooks/ directory after moving
	if entries, err := os.ReadDir(hooksDir); err == nil && len(entries) == 0 {
		_ = os.Remove(hooksDir)
	}

	return FixAction{
		Code:        "PLUGIN_HOOKS_MISPLACED",
		Path:        targetPath,
		Description: "Moved hooks/hooks.json to plugin root hooks.json",
		Status:      "applied",
	}
}

// fixPluginManifest 一次安全整理 plugin.json 內的可修復問題：
// 移除未知頂層欄位、將 suggestedPrompts 裁切為最多 3 筆有效字串、補齊缺漏的 description。
func fixPluginManifest(manifestPath string, dryRun bool) []FixAction {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return []FixAction{{
			Code:   "PLUGIN_MANIFEST_READ_ERROR",
			Path:   manifestPath,
			Status: "failed",
			Reason: err.Error(),
		}}
	}

	var data map[string]any
	if err := json.Unmarshal(StripJSONC(raw), &data); err != nil {
		return []FixAction{{
			Code:   "PLUGIN_JSON_INVALID",
			Path:   manifestPath,
			Status: "skipped",
			Reason: "Invalid JSON syntax; requires manual fix",
		}}
	}

	var actions []FixAction
	changed := false

	// 1. Remove unknown top-level keys
	var removed []string
	for k := range data {
		if !allowedPluginKeys[k] {
			delete(data, k)
			removed = append(removed, k)
			changed = true
		}
	}
	if len(removed) > 0 {
		actions = append(actions, FixAction{
			Code:        "PLUGIN_UNKNOWN_FIELD",
			Path:        manifestPath,
			Description: fmt.Sprintf("Remove unsupported top-level field(s) [%s]", strings.Join(removed, ", ")),
			Status:      statusFor(dryRun),
		})
	}

	// 2. Fill missing description and version
	desc, _ := data["description"].(string)
	if strings.TrimSpace(desc) == "" {
		name, _ := data["name"].(string)
		if strings.TrimSpace(name) == "" {
			name = filepath.Base(filepath.Dir(manifestPath))
		}
		data["description"] = fmt.Sprintf("%s Antigravity plugin.", name)
		changed = true
		actions = append(actions, FixAction{
			Code:        "PLUGIN_DESCRIPTION_MISSING",
			Path:        manifestPath,
			Description: "Add default description field",
			Status:      statusFor(dryRun),
		})
	}

	ver, _ := data["version"].(string)
	if strings.TrimSpace(ver) == "" {
		data["version"] = "0.1.0"
		changed = true
		actions = append(actions, FixAction{
			Code:        "PLUGIN_VERSION_MISSING",
			Path:        manifestPath,
			Description: `Add semantic version "version": "0.1.0"`,
			Status:      statusFor(dryRun),
		})
	}

	// 3. Trim suggestedPrompts to max 3 non-empty items
	if rawPrompts, ok := data["suggestedPrompts"].([]any); ok && len(rawPrompts) > 3 {
		kept := make([]string, 0, 3)
		for _, item := range rawPrompts {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				kept = append(kept, s)
				if len(kept) == 3 {
					break
				}
			}
		}
		data["suggestedPrompts"] = kept
		changed = true
		actions = append(actions, FixAction{
			Code:        "PLUGIN_PROMPTS_LIMIT",
			Path:        manifestPath,
			Description: fmt.Sprintf("Trim suggestedPrompts from %d to 3 items", len(rawPrompts)),
			Status:      statusFor(dryRun),
		})
	}

	if changed && !dryRun {
		encoded, err := json.MarshalIndent(data, "", "  ")
		if err != nil {
			return []FixAction{{
				Code:   "PLUGIN_MANIFEST_WRITE_ERROR",
				Path:   manifestPath,
				Status: "failed",
				Reason: err.Error(),
			}}
		}
		encoded = append(encoded, '\n')
		if err := os.WriteFile(manifestPath, encoded, 0o644); err != nil {
			return []FixAction{{
				Code:   "PLUGIN_MANIFEST_WRITE_ERROR",
				Path:   manifestPath,
				Status: "failed",
				Reason: err.Error(),
			}}
		}
	}

	return actions
}

// fixMCPConfig 自動修正把 ${PLUGIN_ROOT}/... 誤寫在 command 中的設定，
// 改為合法且通過 `agy plugin validate --strict` 的 cwd + 相對路徑寫法。
func fixMCPConfig(mcpPath string, dryRun bool) []FixAction {
	raw, err := os.ReadFile(mcpPath)
	if err != nil {
		return []FixAction{{
			Code:   "MCP_COMMAND_UNEXPANDED_VAR",
			Path:   mcpPath,
			Status: "failed",
			Reason: err.Error(),
		}}
	}

	var doc map[string]any
	if err := json.Unmarshal(StripJSONC(raw), &doc); err != nil {
		return []FixAction{{
			Code:   "MCP_COMMAND_UNEXPANDED_VAR",
			Path:   mcpPath,
			Status: "skipped",
			Reason: "Failed to parse mcp_config.json",
		}}
	}

	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return nil
	}

	var actions []FixAction
	changed := false

	for name, val := range servers {
		entry, ok := val.(map[string]any)
		if !ok {
			continue
		}
		cmd, _ := entry["command"].(string)
		if !strings.Contains(cmd, "${PLUGIN_ROOT}") {
			if strings.Contains(cmd, "${PLUGIN_DATA}") {
				actions = append(actions, FixAction{
					Code:        "MCP_COMMAND_UNEXPANDED_VAR",
					Path:        mcpPath,
					Description: fmt.Sprintf("Server %q command contains ${PLUGIN_DATA}", name),
					Status:      "skipped",
					Reason:      "Move ${PLUGIN_DATA} to args or env manually",
				})
			}
			continue
		}

		existingCwd, hasCwd := entry["cwd"].(string)
		if hasCwd && strings.TrimSpace(existingCwd) != "" && strings.TrimSpace(existingCwd) != "${PLUGIN_ROOT}" {
			actions = append(actions, FixAction{
				Code:        "MCP_COMMAND_UNEXPANDED_VAR",
				Path:        mcpPath,
				Description: fmt.Sprintf("Server %q already sets a custom cwd (%s)", name, existingCwd),
				Status:      "skipped",
				Reason:      "Skipped to avoid overwriting custom cwd",
			})
			continue
		}

		rel := strings.TrimPrefix(cmd, "${PLUGIN_ROOT}")
		rel = strings.ReplaceAll(rel, "\\", "/")
		rel = strings.TrimLeft(rel, "/")
		if rel == "" {
			continue
		}
		entry["command"] = "./" + rel
		entry["cwd"] = "${PLUGIN_ROOT}"
		changed = true

		actions = append(actions, FixAction{
			Code:        "MCP_COMMAND_UNEXPANDED_VAR",
			Path:        mcpPath,
			Description: fmt.Sprintf(`Server %q: rewrite command to "./%s" and add "cwd": "${PLUGIN_ROOT}"`, name, rel),
			Status:      statusFor(dryRun),
		})
	}

	if changed && !dryRun {
		encoded, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return []FixAction{{
				Code:   "MCP_COMMAND_UNEXPANDED_VAR",
				Path:   mcpPath,
				Status: "failed",
				Reason: err.Error(),
			}}
		}
		encoded = append(encoded, '\n')
		if err := os.WriteFile(mcpPath, encoded, 0o644); err != nil {
			return []FixAction{{
				Code:   "MCP_COMMAND_UNEXPANDED_VAR",
				Path:   mcpPath,
				Status: "failed",
				Reason: err.Error(),
			}}
		}
	}

	return actions
}

// fixSkillFrontmatter 為缺少 YAML Frontmatter 的 SKILL.md 補上合法的 name 與 description 檔頭。
func fixSkillFrontmatter(skillPath string, dryRun bool) FixAction {
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		return FixAction{
			Code:   "SKILL_FRONTMATTER_MISSING",
			Path:   skillPath,
			Status: "failed",
			Reason: err.Error(),
		}
	}

	content := strings.TrimPrefix(string(raw), "\uFEFF") // 避免補上 frontmatter 時殘留 BOM 導致解析器忽略 ---
	if _, _, hasFM := parseSkillFrontmatter(content); hasFM {
		return FixAction{
			Code:   "SKILL_FRONTMATTER_MISSING",
			Path:   skillPath,
			Status: "skipped",
			Reason: "Frontmatter already present",
		}
	}

	skillName := filepath.Base(filepath.Dir(skillPath))
	inferredDesc := inferSkillDescription(content, skillName)
	header := fmt.Sprintf("---\nname: %s\ndescription: %q\n---\n\n", skillName, inferredDesc)

	if dryRun {
		return FixAction{
			Code:        "SKILL_FRONTMATTER_MISSING",
			Path:        skillPath,
			Description: fmt.Sprintf("Prepend YAML frontmatter (name: %s)", skillName),
			Status:      "dry_run",
		}
	}

	if err := os.WriteFile(skillPath, []byte(header+content), 0o644); err != nil {
		return FixAction{
			Code:   "SKILL_FRONTMATTER_MISSING",
			Path:   skillPath,
			Status: "failed",
			Reason: err.Error(),
		}
	}

	return FixAction{
		Code:        "SKILL_FRONTMATTER_MISSING",
		Path:        skillPath,
		Description: fmt.Sprintf("Prepended YAML frontmatter (name: %s)", skillName),
		Status:      "applied",
	}
}

func inferSkillDescription(content, fallbackName string) string {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		t = strings.TrimLeft(t, "# ")
		if t != "" {
			return t
		}
	}
	return fmt.Sprintf("Custom Antigravity skill for %s.", fallbackName)
}

func statusFor(dryRun bool) string {
	if dryRun {
		return "dry_run"
	}
	return "applied"
}
