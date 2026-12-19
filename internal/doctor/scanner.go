package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"agy-doctor/internal/gate"
)

// allowedPluginKeys 對應 Antigravity 原生與 Agent Plugins 1.0 規格支援的頂層欄位。
// 未知的頂層欄位會被載入器靜默丟棄，因此需要主動提醒開發者。
var allowedPluginKeys = map[string]bool{
	"$schema":          true,
	"name":             true,
	"displayName":      true,
	"version":          true,
	"description":      true,
	"author":           true,
	"homepage":         true,
	"repository":       true,
	"license":          true,
	"keywords":         true,
	"logo":             true,
	"suggestedPrompts": true,
	"disabled":         true,
	"extensions":       true,
	"mcpServers":       true,
	"sidecars":         true,
	"skills":           true,
	"agents":           true,
	"rules":            true,
	"hooks":            true,
}

var allowedLogoExts = map[string]bool{
	".png":  true,
	".svg":  true,
	".jpg":  true,
	".jpeg": true,
	".webp": true,
}

var genericMCPNames = map[string]bool{
	"search":  true,
	"db":      true,
	"api":     true,
	"server":  true,
	"mcp":     true,
	"tools":   true,
	"default": true,
	"app":     true,
}

// Antigravity 原生外掛清單搜尋優先順序（對齊官方 plugins.md 規格）
var nativeManifestCandidates = []string{
	"plugin.json",
	filepath.Join(".antigravity-plugin", "plugin.json"),
	filepath.Join(".gemini-plugin", "plugin.json"),
}

// 匯入式外掛清單（需由 `agy plugin install` 轉譯暫存，非原生直接載入格式）
var extensionManifestCandidates = []string{
	filepath.Join(".claude-plugin", "plugin.json"),
	"gemini-extension.json",
}

var validHookEvents = map[string]bool{
	"enabled":        true,
	"SessionStart":   true,
	"PreToolUse":     true,
	"PostToolUse":    true,
	"PreInvocation":  true,
	"PostInvocation": true,
	"Stop":           true,
}

var semverPattern = regexp.MustCompile(`^v?\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

type scanState struct {
	ctx             context.Context
	guard           *configGuard
	seenRoots       map[string]bool
	seenPlugins     map[string]bool
	seenSkills      map[string]bool
	seenRules       map[string]bool
	alwaysOnRuleSum int64
}

func newScanState(ctx context.Context, guard *configGuard) *scanState {
	if ctx == nil {
		ctx = context.Background()
	}
	return &scanState{
		ctx:         ctx,
		guard:       guard,
		seenRoots:   make(map[string]bool),
		seenPlugins: make(map[string]bool),
		seenSkills:  make(map[string]bool),
		seenRules:   make(map[string]bool),
	}
}

// DefaultGlobalConfigDir 回傳本機預設的 ~/.gemini/config 目錄。
func DefaultGlobalConfigDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "config")
}

// Scan 執行唯讀健康檢查。
// 安全邊界：本掃描器絕對不會讀取 config.json（包含透過 symlink/hardlink 指向 config.json）。
func Scan(opts ScanOptions) (*Report, error) {
	return ScanContext(context.Background(), opts)
}

// ScanContext 支援取消訊號的唯讀健康檢查。
func ScanContext(ctx context.Context, opts ScanOptions) (*Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	globalDir := strings.TrimSpace(opts.GlobalConfigDir)
	if globalDir == "" {
		globalDir = DefaultGlobalConfigDir()
	}
	if globalDir != "" {
		if abs, err := filepath.Abs(globalDir); err == nil {
			globalDir = abs
		}
	}

	wsDir := strings.TrimSpace(opts.WorkspaceDir)
	if wsDir != "" {
		if abs, err := filepath.Abs(wsDir); err == nil {
			wsDir = abs
		}
	}

	guard := newConfigGuard(globalDir, wsDir)
	st := newScanState(ctx, guard)

	report := &Report{
		GeneratedAt:     time.Now().UTC(),
		ScopeMode:       ScopeModeEnvironment,
		GlobalConfigDir: globalDir,
		WorkspaceDir:    wsDir,
		Plugins:         []PluginInfo{},
		Skills:          []SkillInfo{},
		Rules:           []RuleInfo{},
		Findings:        []Finding{},
	}

	// 1. 掃描工作區客製化（優先權高於全域）
	if wsDir != "" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if info, err := os.Stat(wsDir); err != nil || !info.IsDir() {
			report.Findings = append(report.Findings, Finding{
				Code:     "WORKSPACE_NOT_FOUND",
				Severity: SeverityWarning,
				Title:    "Workspace directory not found",
				Message:  fmt.Sprintf("Specified workspaceDir cannot be accessed: %s", wsDir),
				Path:     wsDir,
				Hint:     "Verify the path or leave it empty to audit global config only.",
			})
		} else {
			if err := scanWorkspace(st, wsDir, report); err != nil {
				return nil, err
			}
		}
	}

	// 2. 掃描全域設定目錄 (~/.gemini/config)
	if globalDir != "" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if info, err := os.Stat(globalDir); err == nil && info.IsDir() {
			if err := scanRootCustomizations(st, globalDir, "global", report); err != nil {
				return nil, err
			}
		} else {
			report.Findings = append(report.Findings, Finding{
				Code:     "GLOBAL_CONFIG_MISSING",
				Severity: SeverityInfo,
				Title:    "Global config directory not found",
				Message:  fmt.Sprintf("Directory %s does not exist yet (normal on fresh installs).", globalDir),
				Path:     globalDir,
			})
		}
	}

	// 3. 檢查總體規則預算與跨範圍碰撞
	checkRuleBudget(st, report)
	checkCollisions(report)

	// 4. 確定性排序、A-Lang Z3 健康分計算與摘要
	finalizeSummary(report)
	return report, nil
}

// ScanPluginPath 針對單一外掛資料夾直接做快速檢查（例如開發中測試 ./plugin）。
func ScanPluginPath(pluginDir string) (*Report, error) {
	return ScanPluginPathContext(context.Background(), pluginDir)
}

// ScanPluginPathContext 支援取消訊號的單一外掛檢查。
func ScanPluginPathContext(ctx context.Context, pluginDir string) (*Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(strings.TrimSpace(pluginDir))
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("plugin directory does not exist or is not a directory: %s", abs)
	}

	guard := newConfigGuard()
	st := newScanState(ctx, guard)

	report := &Report{
		GeneratedAt: time.Now().UTC(),
		ScopeMode:   ScopeModePlugin,
		PluginDir:   abs,
		Plugins:     []PluginInfo{},
		Skills:      []SkillInfo{},
		Rules:       []RuleInfo{},
		Findings:    []Finding{},
	}

	if err := scanPluginDir(st, abs, filepath.Base(abs), "local-target", report); err != nil {
		return nil, err
	}
	checkRuleBudget(st, report)
	checkCollisions(report)
	finalizeSummary(report)
	return report, nil
}

// ShouldFailExit 透過 A-Lang Z3 證明之評分與退出閘門決定 CLI 是否應以非零碼結束。
func ShouldFailExit(r *Report, strict bool) bool {
	if r == nil {
		return false
	}
	res := gate.TransformComputeHealthScore(gate.ComputeHealthScoreInput{
		ErrorCount: clampForGate(r.Summary.ErrorCount),
		WarnCount:  clampForGate(r.Summary.WarnCount),
		InfoCount:  clampForGate(r.Summary.InfoCount),
		StrictMode: strict,
	})
	if !res.Ok {
		return true
	}
	return res.Value.ShouldFailExit
}

func scanWorkspace(st *scanState, wsDir string, report *Report) error {
	// 檢查根目錄的 GEMINI.md 與 AGENTS.md
	for _, fname := range []string{"GEMINI.md", "AGENTS.md"} {
		if err := st.ctx.Err(); err != nil {
			return err
		}
		p := filepath.Join(wsDir, fname)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			addRule(st, report, RuleInfo{
				Name:      fname,
				Scope:     "workspace",
				Path:      p,
				SizeBytes: info.Size(),
			}, true)
		}
	}

	// Antigravity 支援的四種工作區客製化目錄
	for _, folder := range []string{".agents", ".agent", "_agents", "_agent"} {
		if err := st.ctx.Err(); err != nil {
			return err
		}
		candidate := filepath.Join(wsDir, folder)
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			if err := scanRootCustomizations(st, candidate, "workspace", report); err != nil {
				return err
			}
		}
	}
	return nil
}

func scanRootCustomizations(st *scanState, root string, scope string, report *Report) error {
	rootKey := canonicalPathKey(root)
	if st.seenRoots[rootKey] {
		return nil
	}
	st.seenRoots[rootKey] = true

	// Plugins: <root>/plugins/* (含 symlink 指向目錄)
	pluginsDir := filepath.Join(root, "plugins")
	if entries, err := os.ReadDir(pluginsDir); err == nil {
		for _, entry := range entries {
			if err := st.ctx.Err(); err != nil {
				return err
			}
			if !isDirEntry(pluginsDir, entry) {
				continue
			}
			pluginDir := filepath.Join(pluginsDir, entry.Name())
			if err := scanPluginDir(st, pluginDir, entry.Name(), scope, report); err != nil {
				return err
			}
		}
	}

	// Standalone Skills: <root>/skills/*/SKILL.md (含 symlink 指向目錄)
	skillsDir := filepath.Join(root, "skills")
	if entries, err := os.ReadDir(skillsDir); err == nil {
		for _, entry := range entries {
			if err := st.ctx.Err(); err != nil {
				return err
			}
			if !isDirEntry(skillsDir, entry) {
				continue
			}
			skillDir := filepath.Join(skillsDir, entry.Name())
			skillFile := filepath.Join(skillDir, "SKILL.md")
			if info, err := os.Stat(skillFile); err == nil && !info.IsDir() {
				scanSkillFile(st, skillDir, skillFile, entry.Name(), scope, info.Size(), report)
			}
		}
	}

	// Standalone Rules: <root>/rules/*.md
	rulesDir := filepath.Join(root, "rules")
	if entries, err := os.ReadDir(rulesDir); err == nil {
		for _, entry := range entries {
			if err := st.ctx.Err(); err != nil {
				return err
			}
			if isDirEntry(rulesDir, entry) || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				continue
			}
			p := filepath.Join(rulesDir, entry.Name())
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				addRule(st, report, RuleInfo{
					Name:      entry.Name(),
					Scope:     scope,
					Path:      p,
					SizeBytes: info.Size(),
				}, true)
			}
		}
	}

	// 全域根目錄 GEMINI.md / AGENTS.md
	if scope == "global" {
		for _, fname := range []string{"GEMINI.md", "AGENTS.md"} {
			p := filepath.Join(root, fname)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				addRule(st, report, RuleInfo{
					Name:      fname,
					Scope:     "global",
					Path:      p,
					SizeBytes: info.Size(),
				}, true)
			}
		}
	}

	// 獨立的全域／工作區 mcp_config.json（原版本完全未掃描）
	mcpPath := filepath.Join(root, "mcp_config.json")
	if _, err := os.Lstat(mcpPath); err == nil {
		rawMCP, rerr := safeReadFileInRoot(root, mcpPath, maxManifestBytes, st.guard)
		if rerr != nil {
			recordReadSecurityOrIOFinding(report, mcpPath, "MCP_CONFIG_INVALID", rerr)
		} else {
			inspectMCPConfig(mcpPath, scope, false, rawMCP, report)
		}
	}

	// 獨立的全域／工作區 hooks.json（原版本完全未掃描）
	hooksPath := filepath.Join(root, "hooks.json")
	if _, err := os.Lstat(hooksPath); err == nil {
		rawHooks, rerr := safeReadFileInRoot(root, hooksPath, maxManifestBytes, st.guard)
		if rerr != nil {
			recordReadSecurityOrIOFinding(report, hooksPath, "HOOKS_JSON_INVALID", rerr)
		} else {
			inspectHooksConfig(hooksPath, scope, rawHooks, report)
		}
	}

	return nil
}

func isDirEntry(parentDir string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if entry.Type()&os.ModeSymlink != 0 {
		if info, err := os.Stat(filepath.Join(parentDir, entry.Name())); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

// locatePluginManifest 依 Antigravity 官方優先順序尋找原生清單與匯入式清單。
func locatePluginManifest(pluginDir string) (manifestPath string, isExtension bool) {
	for _, rel := range nativeManifestCandidates {
		p := filepath.Join(pluginDir, rel)
		if info, err := os.Lstat(p); err == nil && !info.IsDir() {
			return p, false
		}
	}
	for _, rel := range extensionManifestCandidates {
		p := filepath.Join(pluginDir, rel)
		if info, err := os.Lstat(p); err == nil && !info.IsDir() {
			return p, true
		}
	}
	return "", false
}

func scanPluginDir(st *scanState, pluginDir, dirName, scope string, report *Report) error {
	if err := st.ctx.Err(); err != nil {
		return err
	}

	pKey := canonicalPathKey(pluginDir)
	if st.seenPlugins[pKey] {
		return nil
	}
	st.seenPlugins[pKey] = true

	manifestPath, isExt := locatePluginManifest(pluginDir)
	if manifestPath == "" {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_MANIFEST_MISSING",
			Severity: SeverityError,
			Title:    "Missing plugin.json manifest",
			Message:  fmt.Sprintf("Folder %q is inside plugins/ without plugin.json (or .antigravity-plugin/plugin.json) and will be ignored by the loader.", dirName),
			Path:     pluginDir,
			Hint:     "Add a plugin.json file with at least name and description.",
		})
		return nil
	}

	if isExt {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_EXTENSION_FORMAT",
			Severity: SeverityInfo,
			Title:    "Non-native extension manifest detected",
			Message:  fmt.Sprintf("Folder %q uses %s; import it via `agy plugin install` so Antigravity stages it into native plugin layout.", dirName, filepath.Base(manifestPath)),
			Path:     manifestPath,
			Hint:     "For native Antigravity plugins, place plugin.json at the plugin root or under .antigravity-plugin/plugin.json.",
		})
	}

	raw, err := safeReadFileInRoot(pluginDir, manifestPath, maxManifestBytes, st.guard)
	if err != nil {
		recordReadSecurityOrIOFinding(report, manifestPath, "PLUGIN_JSON_INVALID", err)
		return nil
	}

	cleaned, err := StripJSONCStrict(raw)
	if err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_JSON_INVALID",
			Severity: SeverityError,
			Title:    "Invalid plugin.json JSONC syntax",
			Message:  fmt.Sprintf("Failed to parse %s: %v", manifestPath, err),
			Path:     manifestPath,
			Hint:     "Check for unterminated /* */ comments or malformed trailing commas, then run `agy plugin validate --strict`.",
		})
		return nil
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(cleaned, &rawMap); err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_JSON_INVALID",
			Severity: SeverityError,
			Title:    "Invalid plugin.json syntax",
			Message:  fmt.Sprintf("Failed to parse %s: %v", manifestPath, err),
			Path:     manifestPath,
			Hint:     "Check JSONC syntax or run `agy plugin validate --strict`.",
		})
		return nil
	}

	// 檢查未知的頂層欄位（僅針對原生 plugin.json；匯入式擴充有自有欄位）
	if !isExt {
		var unknownKeys []string
		for k := range rawMap {
			if !allowedPluginKeys[k] {
				unknownKeys = append(unknownKeys, k)
			}
		}
		sort.Strings(unknownKeys)
		if len(unknownKeys) > 0 {
			report.Findings = append(report.Findings, Finding{
				Code:     "PLUGIN_UNKNOWN_FIELD",
				Severity: SeverityWarning,
				Title:    "Unknown top-level field in plugin.json",
				Message:  fmt.Sprintf("Field(s) [%s] will be silently discarded by the Antigravity loader.", strings.Join(unknownKeys, ", ")),
				Path:     manifestPath,
				Hint:     "Use only documented top-level keys (name, displayName, version, description, author, homepage, repository, logo, suggestedPrompts, disabled).",
			})
		}
	}

	type pluginManifest struct {
		Name             string          `json:"name"`
		DisplayName      string          `json:"displayName"`
		Version          string          `json:"version"`
		Description      string          `json:"description"`
		Logo             string          `json:"logo"`
		Homepage         string          `json:"homepage"`
		Repository       json.RawMessage `json:"repository"`
		SuggestedPrompts []string        `json:"suggestedPrompts"`
		Disabled         bool            `json:"disabled"`
	}

	var m pluginManifest
	if err := json.Unmarshal(cleaned, &m); err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_FIELD_TYPE_INVALID",
			Severity: SeverityError,
			Title:    "Invalid field type in plugin.json",
			Message:  fmt.Sprintf("Failed to decode plugin manifest fields: %v", err),
			Path:     manifestPath,
		})
		return nil
	}

	effectiveName := strings.TrimSpace(m.Name)
	if effectiveName == "" {
		effectiveName = dirName
	}

	if !isExt {
		if strings.TrimSpace(m.Description) == "" {
			report.Findings = append(report.Findings, Finding{
				Code:     "PLUGIN_DESCRIPTION_MISSING",
				Severity: SeverityWarning,
				Title:    "Missing plugin description",
				Message:  fmt.Sprintf("Plugin %q has no description, which hurts Marketplace search and discoverability.", effectiveName),
				Path:     manifestPath,
				Hint:     "Add 1-2 sentences describing what the plugin does and who it is for.",
			})
		}

		if strings.TrimSpace(m.Version) == "" {
			report.Findings = append(report.Findings, Finding{
				Code:     "PLUGIN_VERSION_MISSING",
				Severity: SeverityWarning,
				Title:    "Missing plugin version",
				Message:  fmt.Sprintf("Plugin %q has no version; Antigravity Marketplace requires a semantic version.", effectiveName),
				Path:     manifestPath,
				Hint:     `Add a semantic version field, e.g. "version": "0.1.0".`,
			})
		} else if !semverPattern.MatchString(strings.TrimSpace(m.Version)) {
			report.Findings = append(report.Findings, Finding{
				Code:     "PLUGIN_VERSION_INVALID",
				Severity: SeverityWarning,
				Title:    "Non-semantic plugin version",
				Message:  fmt.Sprintf("Plugin %q declares version %q, which is not valid semver (MAJOR.MINOR.PATCH).", effectiveName, m.Version),
				Path:     manifestPath,
				Hint:     `Use a semantic version string such as "0.2.0".`,
			})
		}

		validateManifestURLs(manifestPath, effectiveName, m.Homepage, m.Repository, report)

		if m.Logo != "" {
			validateLogo(pluginDir, manifestPath, m.Logo, report)
		}

		if len(m.SuggestedPrompts) > 3 {
			report.Findings = append(report.Findings, Finding{
				Code:     "PLUGIN_PROMPTS_LIMIT",
				Severity: SeverityWarning,
				Title:    "suggestedPrompts exceeds 3-item limit",
				Message:  fmt.Sprintf("Plugin %q declares %d suggestedPrompts; prompts beyond the first 3 are ignored by the UI.", effectiveName, len(m.SuggestedPrompts)),
				Path:     manifestPath,
				Hint:     "Keep at most 3 high-signal starter prompts.",
			})
		}
	}

	pInfo := PluginInfo{
		Name:              effectiveName,
		DirName:           dirName,
		Scope:             scope,
		Path:              pluginDir,
		ManifestPath:      manifestPath,
		DisplayName:       m.DisplayName,
		Version:           m.Version,
		Description:       m.Description,
		DisabledByDefault: m.Disabled,
	}

	// 檢查 hooks.json 位置與內容語法（原生外掛必須放在根目錄）
	rootHooks := filepath.Join(pluginDir, "hooks.json")
	if _, err := os.Lstat(rootHooks); err == nil {
		pInfo.HasHooks = true
		rawHooks, rerr := safeReadFileInRoot(pluginDir, rootHooks, maxManifestBytes, st.guard)
		if rerr != nil {
			recordReadSecurityOrIOFinding(report, rootHooks, "HOOKS_JSON_INVALID", rerr)
		} else {
			inspectHooksConfig(rootHooks, effectiveName, rawHooks, report)
		}
	}
	nestedHooks := filepath.Join(pluginDir, "hooks", "hooks.json")
	if _, err := os.Lstat(nestedHooks); err == nil && !pInfo.HasHooks && !isExt {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_HOOKS_MISPLACED",
			Severity: SeverityError,
			Title:    "Misplaced hooks/hooks.json",
			Message:  fmt.Sprintf("Plugin %q places hooks.json under hooks/; native Antigravity plugins only load hooks.json at the plugin root.", effectiveName),
			Path:     nestedHooks,
			Hint:     "Move hooks/hooks.json to hooks.json at the plugin root.",
		})
	}

	// 檢查 mcp_config.json
	mcpPath := filepath.Join(pluginDir, "mcp_config.json")
	if _, err := os.Lstat(mcpPath); err == nil {
		pInfo.HasMCP = true
		rawMCP, rerr := safeReadFileInRoot(pluginDir, mcpPath, maxManifestBytes, st.guard)
		if rerr != nil {
			recordReadSecurityOrIOFinding(report, mcpPath, "MCP_CONFIG_INVALID", rerr)
		} else {
			pInfo.MCPServers = inspectMCPConfig(mcpPath, effectiveName, true, rawMCP, report)
		}
	}

	// 掃描外掛內建 Skills
	pluginSkillsDir := filepath.Join(pluginDir, "skills")
	if entries, err := os.ReadDir(pluginSkillsDir); err == nil {
		for _, entry := range entries {
			if err := st.ctx.Err(); err != nil {
				return err
			}
			if !isDirEntry(pluginSkillsDir, entry) {
				continue
			}
			skillDir := filepath.Join(pluginSkillsDir, entry.Name())
			skillFile := filepath.Join(skillDir, "SKILL.md")
			if info, err := os.Stat(skillFile); err == nil && !info.IsDir() {
				sName := scanSkillFile(st, pluginDir, skillFile, entry.Name(), "plugin:"+effectiveName, info.Size(), report)
				if sName != "" {
					pInfo.Skills = append(pInfo.Skills, sName)
				}
			}
		}
	}
	sort.Strings(pInfo.Skills)

	// 掃描外掛內建 Agents
	pluginAgentsDir := filepath.Join(pluginDir, "agents")
	if entries, err := os.ReadDir(pluginAgentsDir); err == nil {
		for _, entry := range entries {
			if isDirEntry(pluginAgentsDir, entry) || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				continue
			}
			pInfo.Agents = append(pInfo.Agents, strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())))
		}
	}
	sort.Strings(pInfo.Agents)

	// 掃描外掛內建 Rules
	pluginRulesDir := filepath.Join(pluginDir, "rules")
	if entries, err := os.ReadDir(pluginRulesDir); err == nil {
		for _, entry := range entries {
			if err := st.ctx.Err(); err != nil {
				return err
			}
			if isDirEntry(pluginRulesDir, entry) || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				continue
			}
			p := filepath.Join(pluginRulesDir, entry.Name())
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				addRule(st, report, RuleInfo{
					Name:      entry.Name(),
					Scope:     "plugin:" + effectiveName,
					Path:      p,
					SizeBytes: info.Size(),
				}, !m.Disabled)
				pInfo.Rules = append(pInfo.Rules, entry.Name())
			}
		}
	}
	sort.Strings(pInfo.Rules)

	report.Plugins = append(report.Plugins, pInfo)
	return nil
}

func recordReadSecurityOrIOFinding(report *Report, path, fallbackCode string, err error) {
	if errors.Is(err, ErrSecurityBoundary) {
		report.Findings = append(report.Findings, Finding{
			Code:     "SECURITY_BOUNDARY_BLOCKED",
			Severity: SeverityError,
			Title:    "Blocked unsafe file access",
			Message:  fmt.Sprintf("Refused to read %s: %v", path, err),
			Path:     path,
			Hint:     "Remove symlinks/hardlinks pointing to protected config.json or escaping the plugin/workspace root.",
		})
		return
	}
	report.Findings = append(report.Findings, Finding{
		Code:     fallbackCode,
		Severity: SeverityError,
		Title:    "Failed to read configuration file",
		Message:  fmt.Sprintf("Could not read %s: %v", path, err),
		Path:     path,
	})
}

func validateManifestURLs(manifestPath, pluginName, homepage string, repoRaw json.RawMessage, report *Report) {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(homepage)), "http://") {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_URL_INSECURE",
			Severity: SeverityWarning,
			Title:    "Insecure http:// homepage URL",
			Message:  fmt.Sprintf("Plugin %q declares an insecure http:// homepage (%s); use https://.", pluginName, homepage),
			Path:     manifestPath,
		})
	}
	if len(repoRaw) > 0 {
		var repoURL string
		if err := json.Unmarshal(repoRaw, &repoURL); err != nil {
			var repoObj struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(repoRaw, &repoObj); err == nil {
				repoURL = repoObj.URL
			}
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(repoURL)), "http://") {
			report.Findings = append(report.Findings, Finding{
				Code:     "PLUGIN_URL_INSECURE",
				Severity: SeverityWarning,
				Title:    "Insecure http:// repository URL",
				Message:  fmt.Sprintf("Plugin %q declares an insecure http:// repository URL (%s); use https://.", pluginName, repoURL),
				Path:     manifestPath,
			})
		}
	}
}

func validateLogo(pluginDir, manifestPath, logo string, report *Report) {
	trimmed := strings.TrimSpace(logo)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "https://") {
		return
	}
	if strings.HasPrefix(lower, "http://") || filepath.IsAbs(trimmed) {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_LOGO_INVALID",
			Severity: SeverityWarning,
			Title:    "Invalid logo path",
			Message:  fmt.Sprintf("Logo %q uses an absolute path or insecure http:// URL, which breaks portability.", logo),
			Path:     manifestPath,
			Hint:     "Bundle the logo inside the plugin (e.g., assets/logo.svg) and use a relative path.",
		})
		return
	}

	// 封堵 ../ 路徑穿越與逃逸 pluginDir 的 symlink
	target := filepath.Join(pluginDir, filepath.FromSlash(trimmed))
	rel, within := isWithinRoot(pluginDir, target)
	if !within {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_LOGO_TRAVERSAL",
			Severity: SeverityError,
			Title:    "Logo path escapes plugin directory",
			Message:  fmt.Sprintf("Logo path %q traverses outside the plugin root directory.", logo),
			Path:     manifestPath,
			Hint:     "Keep logo assets inside the plugin directory (e.g., assets/logo.svg).",
		})
		return
	}

	ext := strings.ToLower(filepath.Ext(trimmed))
	if !allowedLogoExts[ext] {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_LOGO_INVALID",
			Severity: SeverityWarning,
			Title:    "Unsupported logo file extension",
			Message:  fmt.Sprintf("Extension %q is not supported; use .svg, .png, .jpg, .jpeg, or .webp.", ext),
			Path:     manifestPath,
		})
		return
	}

	// 使用 os.OpenRoot 驗證檔案存在且不透過 symlink 逃逸外掛根目錄
	root, err := os.OpenRoot(pluginDir)
	if err != nil {
		return
	}
	defer root.Close()

	info, err := root.Stat(filepath.ToSlash(rel))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "escapes") {
			report.Findings = append(report.Findings, Finding{
				Code:     "PLUGIN_LOGO_TRAVERSAL",
				Severity: SeverityError,
				Title:    "Logo symlink escapes plugin directory",
				Message:  fmt.Sprintf("Logo %q resolves outside the plugin root via symlink.", logo),
				Path:     manifestPath,
			})
			return
		}
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_LOGO_MISSING",
			Severity: SeverityWarning,
			Title:    "Logo asset file missing",
			Message:  fmt.Sprintf("plugin.json references %q, but the file does not exist on disk.", logo),
			Path:     target,
		})
		return
	}
	if info.IsDir() {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_LOGO_MISSING",
			Severity: SeverityWarning,
			Title:    "Logo path points to a directory",
			Message:  fmt.Sprintf("plugin.json references %q, which is a directory rather than an image file.", logo),
			Path:     target,
		})
	}
}

func inspectHooksConfig(hooksPath, owner string, raw []byte, report *Report) {
	cleaned, err := StripJSONCStrict(raw)
	if err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "HOOKS_JSON_INVALID",
			Severity: SeverityError,
			Title:    "Invalid hooks.json syntax",
			Message:  fmt.Sprintf("Failed to parse %s: %v", hooksPath, err),
			Path:     hooksPath,
		})
		return
	}

	var doc map[string]map[string]json.RawMessage
	if err := json.Unmarshal(cleaned, &doc); err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "HOOKS_JSON_INVALID",
			Severity: SeverityError,
			Title:    "Invalid hooks.json structure",
			Message:  fmt.Sprintf("Failed to decode %s as named hook map: %v", hooksPath, err),
			Path:     hooksPath,
			Hint:     `Top-level keys in hooks.json should be named hook objects containing event arrays (PreToolUse, PostToolUse, SessionStart, PreInvocation, PostInvocation, Stop).`,
		})
		return
	}

	hookNames := make([]string, 0, len(doc))
	for k := range doc {
		hookNames = append(hookNames, k)
	}
	sort.Strings(hookNames)

	for _, hookName := range hookNames {
		events := doc[hookName]
		eventKeys := make([]string, 0, len(events))
		for ek := range events {
			eventKeys = append(eventKeys, ek)
		}
		sort.Strings(eventKeys)

		for _, ek := range eventKeys {
			if !validHookEvents[ek] {
				report.Findings = append(report.Findings, Finding{
					Code:     "HOOKS_EVENT_UNKNOWN",
					Severity: SeverityWarning,
					Title:    "Unknown hook event name",
					Message:  fmt.Sprintf("Hook %q (%s) declares unrecognized event %q.", hookName, owner, ek),
					Path:     hooksPath,
					Hint:     "Supported events: SessionStart, PreToolUse, PostToolUse, PreInvocation, PostInvocation, Stop.",
				})
				continue
			}

			if ek == "enabled" {
				continue
			}

			rawVal := events[ek]
			if ek == "PreToolUse" || ek == "PostToolUse" {
				var groups []struct {
					Matcher string `json:"matcher"`
					Hooks   []struct {
						Command string `json:"command"`
					} `json:"hooks"`
				}
				if err := json.Unmarshal(rawVal, &groups); err != nil {
					report.Findings = append(report.Findings, Finding{
						Code:     "HOOKS_JSON_INVALID",
						Severity: SeverityError,
						Title:    "Invalid grouped hook event structure",
						Message:  fmt.Sprintf("Hook %q event %s must be an array of {matcher, hooks} objects: %v", hookName, ek, err),
						Path:     hooksPath,
					})
					continue
				}
				for idx, g := range groups {
					if g.Matcher != "" && g.Matcher != "*" {
						if _, err := regexp.Compile(g.Matcher); err != nil {
							report.Findings = append(report.Findings, Finding{
								Code:     "HOOKS_MATCHER_INVALID",
								Severity: SeverityError,
								Title:    "Invalid regex matcher in hooks.json",
								Message:  fmt.Sprintf("Hook %q %s[%d] matcher %q is not a valid regex: %v", hookName, ek, idx, g.Matcher, err),
								Path:     hooksPath,
							})
						}
					}
					for hIdx, h := range g.Hooks {
						if strings.TrimSpace(h.Command) == "" {
							report.Findings = append(report.Findings, Finding{
								Code:     "HOOKS_COMMAND_MISSING",
								Severity: SeverityWarning,
								Title:    "Empty hook handler command",
								Message:  fmt.Sprintf("Hook %q %s[%d].hooks[%d] has an empty command.", hookName, ek, idx, hIdx),
								Path:     hooksPath,
							})
						}
					}
				}
			} else {
				var handlers []struct {
					Command string `json:"command"`
				}
				if err := json.Unmarshal(rawVal, &handlers); err != nil {
					report.Findings = append(report.Findings, Finding{
						Code:     "HOOKS_JSON_INVALID",
						Severity: SeverityError,
						Title:    "Invalid flat hook event structure",
						Message:  fmt.Sprintf("Hook %q event %s must be an array of handler objects: %v", hookName, ek, err),
						Path:     hooksPath,
					})
					continue
				}
				for hIdx, h := range handlers {
					if strings.TrimSpace(h.Command) == "" {
						report.Findings = append(report.Findings, Finding{
							Code:     "HOOKS_COMMAND_MISSING",
							Severity: SeverityWarning,
							Title:    "Empty hook handler command",
							Message:  fmt.Sprintf("Hook %q %s[%d] has an empty command.", hookName, ek, hIdx),
							Path:     hooksPath,
						})
					}
				}
			}
		}
	}
}

func inspectMCPConfig(mcpPath, owner string, isPlugin bool, raw []byte, report *Report) []string {
	type mcpServerEntry struct {
		Command   string   `json:"command"`
		Args      []string `json:"args"`
		URL       string   `json:"url"`
		ServerURL string   `json:"serverUrl"`
	}
	type mcpConfig struct {
		MCPServers map[string]mcpServerEntry `json:"mcpServers"`
	}

	cleaned, err := StripJSONCStrict(raw)
	if err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "MCP_CONFIG_INVALID",
			Severity: SeverityError,
			Title:    "Invalid mcp_config.json JSONC syntax",
			Message:  fmt.Sprintf("Failed to parse %s: %v", mcpPath, err),
			Path:     mcpPath,
		})
		return nil
	}

	var cfg mcpConfig
	if err := json.Unmarshal(cleaned, &cfg); err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "MCP_CONFIG_INVALID",
			Severity: SeverityError,
			Title:    "Invalid mcp_config.json",
			Message:  fmt.Sprintf("Failed to parse %s: %v", mcpPath, err),
			Path:     mcpPath,
		})
		return nil
	}

	// 固定依伺服器名稱排序迭代，確保 Finding 順序 100% 確定
	names := make([]string, 0, len(cfg.MCPServers))
	for name := range cfg.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		srv := cfg.MCPServers[name]

		if isPlugin && genericMCPNames[strings.ToLower(name)] {
			report.Findings = append(report.Findings, Finding{
				Code:     "MCP_NAME_UNPREFIXED",
				Severity: SeverityWarning,
				Title:    "Generic MCP server name",
				Message:  fmt.Sprintf("Plugin %q defines an overly generic MCP server key %q, risking namespace collisions.", owner, name),
				Path:     mcpPath,
				Hint:     fmt.Sprintf("Prefix the server key with your plugin name, e.g. %q.", owner+"-"+name),
			})
		}

		endpoint := srv.URL
		if endpoint == "" {
			endpoint = srv.ServerURL
		}
		if endpoint != "" && strings.HasSuffix(strings.ToLower(strings.TrimRight(endpoint, "/")), "/sse") {
			report.Findings = append(report.Findings, Finding{
				Code:     "MCP_LEGACY_SSE",
				Severity: SeverityWarning,
				Title:    "Deprecated HTTP+SSE MCP endpoint",
				Message:  fmt.Sprintf("MCP server %q points to %s; Antigravity supports Streamable HTTP (/mcp), not legacy HTTP+SSE.", name, endpoint),
				Path:     mcpPath,
				Hint:     "Switch to a Streamable HTTP endpoint or use a stdio bridge.",
			})
		}

		if strings.Contains(srv.Command, "${PLUGIN_ROOT}") || strings.Contains(srv.Command, "${PLUGIN_DATA}") {
			report.Findings = append(report.Findings, Finding{
				Code:     "MCP_COMMAND_UNEXPANDED_VAR",
				Severity: SeverityWarning,
				Title:    "Unexpanded plugin variable in MCP command",
				Message:  fmt.Sprintf("MCP server %q uses ${PLUGIN_ROOT} or ${PLUGIN_DATA} in command; Antigravity only expands them in args, env, and cwd.", name),
				Path:     mcpPath,
				Hint:     `Set "cwd": "${PLUGIN_ROOT}" with a relative "command": "./bin/<binary>", or pass the path via args.`,
			})
		}

		if strings.TrimSpace(srv.Command) == "" && strings.TrimSpace(endpoint) == "" {
			report.Findings = append(report.Findings, Finding{
				Code:     "MCP_TRANSPORT_MISSING",
				Severity: SeverityError,
				Title:    "Missing MCP server transport",
				Message:  fmt.Sprintf("MCP server %q specifies neither command (Stdio) nor url (Streamable HTTP).", name),
				Path:     mcpPath,
			})
		}
	}

	return names
}

func scanSkillFile(st *scanState, rootDir, skillPath, dirName, scope string, sizeBytes int64, report *Report) string {
	sKey := canonicalPathKey(skillPath)
	if st.seenSkills[sKey] {
		return ""
	}
	st.seenSkills[sKey] = true

	raw, err := safeReadFileInRoot(rootDir, skillPath, maxSkillBytes, st.guard)
	if err != nil {
		recordReadSecurityOrIOFinding(report, skillPath, "SKILL_READ_ERROR", err)
		return ""
	}

	name, desc, hasFrontmatter := parseSkillFrontmatter(string(raw))
	if !hasFrontmatter {
		report.Findings = append(report.Findings, Finding{
			Code:     "SKILL_FRONTMATTER_MISSING",
			Severity: SeverityWarning,
			Title:    "Missing YAML frontmatter in SKILL.md",
			Message:  fmt.Sprintf("Skill %q lacks a leading --- YAML frontmatter block; the loader skips skills without name and description.", dirName),
			Path:     skillPath,
			Hint:     "Add a YAML frontmatter block with name and description at the top of SKILL.md.",
		})
	} else {
		if strings.TrimSpace(name) == "" {
			report.Findings = append(report.Findings, Finding{
				Code:     "SKILL_NAME_MISSING",
				Severity: SeverityWarning,
				Title:    "Missing name in SKILL.md frontmatter",
				Message:  fmt.Sprintf("Frontmatter in %s does not declare a name field.", skillPath),
				Path:     skillPath,
			})
		}
		if strings.TrimSpace(desc) == "" {
			report.Findings = append(report.Findings, Finding{
				Code:     "SKILL_DESC_MISSING",
				Severity: SeverityWarning,
				Title:    "Missing description in SKILL.md frontmatter",
				Message:  fmt.Sprintf("Skill %q has no description; the agent relies on description for progressive disclosure.", dirName),
				Path:     skillPath,
			})
		}
	}

	effectiveName := strings.TrimSpace(name)
	if effectiveName == "" {
		effectiveName = dirName
	}

	report.Skills = append(report.Skills, SkillInfo{
		Name:        effectiveName,
		Description: strings.TrimSpace(desc),
		Scope:       scope,
		Path:        skillPath,
		SizeBytes:   sizeBytes,
	})
	return effectiveName
}

// parseSkillFrontmatter 嚴格解析 SKILL.md 頂端的頂層 YAML frontmatter（零外部依賴）：
// 1. 僅承認無縮排的頂層鍵（防止 metadata:\n  name: ... 劫持頂層技能名稱）
// 2. 嚴格比對整行結束分隔線 "---" 或 "..."（支援空區塊 "---\n---"，不誤切內容中的 "---foo"）
// 3. 支援所有標準 YAML 多行區塊標量（> / >- / >+ / | / |- / |+ 及縮排提示）並正確保留區塊內空行
func parseSkillFrontmatter(content string) (name, desc string, ok bool) {
	content = strings.TrimPrefix(content, "\uFEFF") // 剝離 Windows UTF-8 BOM
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	lines := strings.Split(normalized, "\n")
	if len(lines) < 2 || strings.TrimRight(lines[0], " \t") != "---" {
		return "", "", false
	}

	endLine := -1
	for i := 1; i < len(lines); i++ {
		trimmedRight := strings.TrimRight(lines[i], " \t")
		if trimmedRight == "---" || trimmedRight == "..." {
			endLine = i
			break
		}
	}
	if endLine < 0 {
		return "", "", false
	}

	fmLines := lines[1:endLine]
	for i := 0; i < len(fmLines); i++ {
		line := fmLines[i]
		// 忽略空行、註解行以及所有帶縮排的巢狀鍵（避免覆寫頂層 name/description）
		if line == "" || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(line, "#") {
			continue
		}

		colonIdx := strings.IndexByte(line, ':')
		if colonIdx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colonIdx])
		val := strings.TrimSpace(line[colonIdx+1:])

		switch key {
		case "name":
			name = parseYAMLScalarValue(val)
		case "description":
			if isYAMLBlockIndicator(val) {
				var parts []string
				for j := i + 1; j < len(fmLines); j++ {
					sub := fmLines[j]
					if strings.TrimSpace(sub) == "" {
						// 空行可能是多行區塊內的段落分隔，向後探測是否仍有縮排行
						hasMoreIndented := false
						for k := j + 1; k < len(fmLines); k++ {
							if strings.TrimSpace(fmLines[k]) == "" {
								continue
							}
							hasMoreIndented = len(fmLines[k]) > 0 && (fmLines[k][0] == ' ' || fmLines[k][0] == '\t')
							break
						}
						if hasMoreIndented {
							i = j
							continue
						}
						break
					}
					if sub[0] == ' ' || sub[0] == '\t' {
						parts = append(parts, strings.TrimSpace(sub))
						i = j
					} else {
						break
					}
				}
				desc = strings.Join(parts, " ")
			} else {
				desc = parseYAMLScalarValue(val)
			}
		}
	}
	return name, desc, true
}

func isYAMLBlockIndicator(val string) bool {
	// 去除行尾註解，例如 ">- # folded"
	if idx := strings.Index(val, " #"); idx >= 0 {
		val = strings.TrimSpace(val[:idx])
	}
	if val == "" || (val[0] != '>' && val[0] != '|') {
		return false
	}
	rest := val[1:]
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c != '-' && c != '+' && (c < '1' || c > '9') {
			return false
		}
	}
	return true
}

func parseYAMLScalarValue(val string) string {
	val = strings.TrimSpace(val)
	if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
		var unquoted string
		if err := json.Unmarshal([]byte(val), &unquoted); err == nil {
			return unquoted
		}
		return val[1 : len(val)-1]
	}
	if len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'' {
		return strings.ReplaceAll(val[1:len(val)-1], "''", "'")
	}
	// 非引號純量：去除行尾註解（須以空白引導）
	if idx := strings.Index(val, " #"); idx >= 0 {
		val = strings.TrimSpace(val[:idx])
	}
	return val
}

func addRule(st *scanState, report *Report, rule RuleInfo, countInBudget bool) {
	rKey := canonicalPathKey(rule.Path)
	if st.seenRules[rKey] {
		return
	}
	st.seenRules[rKey] = true

	report.Rules = append(report.Rules, rule)
	if countInBudget {
		st.alwaysOnRuleSum += rule.SizeBytes
	}

	if rule.SizeBytes > ruleHardCapBytes {
		report.Findings = append(report.Findings, Finding{
			Code:     "RULE_TRUNCATED_LIMIT",
			Severity: SeverityWarning,
			Title:    "Rule file exceeds 24,000-byte runtime cap",
			Message:  fmt.Sprintf("Rule %s is %d bytes; Antigravity caps each rule file at 24,000 bytes and truncates trailing lines.", rule.Name, rule.SizeBytes),
			Path:     rule.Path,
			Hint:     "Trim the rule below 24,000 bytes and move detailed procedures into on-demand SKILL.md files.",
		})
	} else if rule.SizeBytes > largeRuleWarnBytes {
		report.Findings = append(report.Findings, Finding{
			Code:     "RULE_LARGE_CONTEXT",
			Severity: SeverityInfo,
			Title:    "Large always-on rule file",
			Message:  fmt.Sprintf("Rule %s is %.1f KiB; large always-on rules consume context window on every turn.", rule.Name, float64(rule.SizeBytes)/1024.0),
			Path:     rule.Path,
			Hint:     "Move procedural runbooks into on-demand SKILL.md files and keep rules concise.",
		})
	}
}

func checkRuleBudget(st *scanState, report *Report) {
	if st.alwaysOnRuleSum > aggregateRuleBudgetBytes {
		report.Findings = append(report.Findings, Finding{
			Code:     "RULES_BUDGET_WARNING",
			Severity: SeverityInfo,
			Title:    "Aggregate always-on rules approach 20k-token budget",
			Message:  fmt.Sprintf("Total active always-on rules size is %.1f KiB; rules beyond Antigravity's 20,000-token rules budget are demoted to path pointers.", float64(st.alwaysOnRuleSum)/1024.0),
			Hint:     "Consolidate overlapping rules or convert task-specific instructions into on-demand SKILL.md files.",
		})
	}
}

func checkCollisions(report *Report) {
	// 檢查全域外掛名稱碰撞（Antigravity 中兩外掛同名時，後發現者會被靜默丟棄）
	pluginSeen := make(map[string]PluginInfo)
	for _, p := range report.Plugins {
		if prev, exists := pluginSeen[p.Name]; exists {
			report.Findings = append(report.Findings, Finding{
				Code:     "PLUGIN_NAME_COLLISION",
				Severity: SeverityError,
				Title:    "Global plugin name collision",
				Message:  fmt.Sprintf("Plugin name %q appears in both %s and %s; Antigravity shares one global namespace and silently drops duplicates.", p.Name, prev.Path, p.Path),
				Path:     p.Path,
				Hint:     "Rename one plugin.json name field to a unique kebab-case identifier.",
			})
		} else {
			pluginSeen[p.Name] = p
		}
	}

	// Detect duplicate skill names across scopes (valid override, logged as Info)
	skillSeen := make(map[string]SkillInfo)
	for _, s := range report.Skills {
		if prev, exists := skillSeen[s.Name]; exists {
			report.Findings = append(report.Findings, Finding{
				Code:     "SKILL_NAME_OVERRIDE",
				Severity: SeverityInfo,
				Title:    "Skill name override detected",
				Message:  fmt.Sprintf("Skill %q exists in both [%s] and [%s]; higher-precedence scope overrides lower.", s.Name, prev.Scope, s.Scope),
				Path:     s.Path,
				Hint:     "Ignore if intentional; otherwise rename one skill to avoid shadowing.",
			})
		} else {
			skillSeen[s.Name] = s
		}
	}
}

func finalizeSummary(report *Report) {
	// 確定性排序所有資產清單
	sort.SliceStable(report.Plugins, func(i, j int) bool {
		if report.Plugins[i].Scope != report.Plugins[j].Scope {
			return report.Plugins[i].Scope < report.Plugins[j].Scope
		}
		if report.Plugins[i].Name != report.Plugins[j].Name {
			return report.Plugins[i].Name < report.Plugins[j].Name
		}
		return report.Plugins[i].Path < report.Plugins[j].Path
	})
	sort.SliceStable(report.Skills, func(i, j int) bool {
		if report.Skills[i].Scope != report.Skills[j].Scope {
			return report.Skills[i].Scope < report.Skills[j].Scope
		}
		if report.Skills[i].Name != report.Skills[j].Name {
			return report.Skills[i].Name < report.Skills[j].Name
		}
		return report.Skills[i].Path < report.Skills[j].Path
	})
	sort.SliceStable(report.Rules, func(i, j int) bool {
		if report.Rules[i].Scope != report.Rules[j].Scope {
			return report.Rules[i].Scope < report.Rules[j].Scope
		}
		if report.Rules[i].Name != report.Rules[j].Name {
			return report.Rules[i].Name < report.Rules[j].Name
		}
		return report.Rules[i].Path < report.Rules[j].Path
	})

	// 確定性排序 Findings（Severity -> Code -> Path -> Title -> Message）
	rank := map[Severity]int{
		SeverityError:   0,
		SeverityWarning: 1,
		SeverityInfo:    2,
	}
	sort.SliceStable(report.Findings, func(i, j int) bool {
		a, b := report.Findings[i], report.Findings[j]
		if rank[a.Severity] != rank[b.Severity] {
			return rank[a.Severity] < rank[b.Severity]
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.Message < b.Message
	})

	var errs, warns, infos int
	for i := range report.Findings {
		report.Findings[i].AutoFixable = IsAutoFixable(report.Findings[i].Code)
		switch report.Findings[i].Severity {
		case SeverityError:
			errs++
		case SeverityWarning:
			warns++
		case SeverityInfo:
			infos++
		}
	}

	// 交由 A-Lang Z3 形式驗證生成的零依賴函式計算健康分
	scoreRes := gate.TransformComputeHealthScore(gate.ComputeHealthScoreInput{
		ErrorCount: clampForGate(errs),
		WarnCount:  clampForGate(warns),
		InfoCount:  clampForGate(infos),
		StrictMode: false,
	})
	score := 0
	if scoreRes.Ok {
		score = int(scoreRes.Value.HealthScore)
	}

	report.Summary = Summary{
		PluginCount: len(report.Plugins),
		SkillCount:  len(report.Skills),
		RuleCount:   len(report.Rules),
		ErrorCount:  errs,
		WarnCount:   warns,
		InfoCount:   infos,
		HealthScore: score,
	}
}
