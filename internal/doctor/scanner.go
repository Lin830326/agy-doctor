package doctor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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

const largeRuleWarnBytes = 12 * 1024 // 12 KiB 以上提醒注意 always-on 上下文佔用

// DefaultGlobalConfigDir 回傳本機預設的 ~/.gemini/config 目錄。
func DefaultGlobalConfigDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "config")
}

// Scan 執行唯讀健康檢查。
// 安全邊界：本掃描器絕對不會讀取 config.json（內含個人設定與授權憑證）。
func Scan(opts ScanOptions) (*Report, error) {
	globalDir := strings.TrimSpace(opts.GlobalConfigDir)
	if globalDir == "" {
		globalDir = DefaultGlobalConfigDir()
	}

	wsDir := strings.TrimSpace(opts.WorkspaceDir)
	if wsDir != "" {
		if abs, err := filepath.Abs(wsDir); err == nil {
			wsDir = abs
		}
	}

	report := &Report{
		GeneratedAt:     time.Now().UTC(),
		GlobalConfigDir: globalDir,
		WorkspaceDir:    wsDir,
		Plugins:         []PluginInfo{},
		Skills:          []SkillInfo{},
		Rules:           []RuleInfo{},
		Findings:        []Finding{},
	}

	// 1. 掃描工作區客製化（優先權高於全域）
	if wsDir != "" {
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
			scanWorkspace(wsDir, report)
		}
	}

	// 2. 掃描全域設定目錄 (~/.gemini/config)
	if globalDir != "" {
		if info, err := os.Stat(globalDir); err == nil && info.IsDir() {
			scanRootCustomizations(globalDir, "global", report)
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

	// 3. 跨範圍一致性檢查（名稱碰撞、覆寫提示）
	checkCollisions(report)

	// 4. 彙總統計與健康分數
	finalizeSummary(report)
	return report, nil
}

func scanWorkspace(wsDir string, report *Report) {
	// 檢查根目錄的 GEMINI.md 與 AGENTS.md
	for _, fname := range []string{"GEMINI.md", "AGENTS.md"} {
		p := filepath.Join(wsDir, fname)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			addRule(report, RuleInfo{
				Name:      fname,
				Scope:     "workspace",
				Path:      p,
				SizeBytes: info.Size(),
			})
		}
	}

	// Antigravity 支援的四種工作區客製化目錄
	for _, folder := range []string{".agents", ".agent", "_agents", "_agent"} {
		candidate := filepath.Join(wsDir, folder)
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			scanRootCustomizations(candidate, "workspace", report)
		}
	}
}

func scanRootCustomizations(root string, scope string, report *Report) {
	// Plugins: <root>/plugins/*
	pluginsDir := filepath.Join(root, "plugins")
	if entries, err := os.ReadDir(pluginsDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			pluginDir := filepath.Join(pluginsDir, entry.Name())
			scanPluginDir(pluginDir, entry.Name(), scope, report)
		}
	}

	// Standalone Skills: <root>/skills/*/SKILL.md
	skillsDir := filepath.Join(root, "skills")
	if entries, err := os.ReadDir(skillsDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			skillFile := filepath.Join(skillsDir, entry.Name(), "SKILL.md")
			if info, err := os.Stat(skillFile); err == nil && !info.IsDir() {
				scanSkillFile(skillFile, entry.Name(), scope, info.Size(), report)
			}
		}
	}

	// Standalone Rules: <root>/rules/*.md + root GEMINI.md / AGENTS.md (若為 global)
	rulesDir := filepath.Join(root, "rules")
	if entries, err := os.ReadDir(rulesDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				continue
			}
			p := filepath.Join(rulesDir, entry.Name())
			if info, err := entry.Info(); err == nil {
				addRule(report, RuleInfo{
					Name:      entry.Name(),
					Scope:     scope,
					Path:      p,
					SizeBytes: info.Size(),
				})
			}
		}
	}

	if scope == "global" {
		for _, fname := range []string{"GEMINI.md", "AGENTS.md"} {
			p := filepath.Join(root, fname)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				addRule(report, RuleInfo{
					Name:      fname,
					Scope:     "global",
					Path:      p,
					SizeBytes: info.Size(),
				})
			}
		}
	}
}

// ScanPluginPath 允許針對單一外掛資料夾直接做快速檢查（例如開源專案開發中測試 ./plugin）。
func ScanPluginPath(pluginDir string) (*Report, error) {
	abs, err := filepath.Abs(pluginDir)
	if err != nil {
		return nil, err
	}
	report := &Report{
		GeneratedAt:  time.Now().UTC(),
		WorkspaceDir: abs,
		Plugins:      []PluginInfo{},
		Skills:       []SkillInfo{},
		Rules:        []RuleInfo{},
		Findings:     []Finding{},
	}
	scanPluginDir(abs, filepath.Base(abs), "local-target", report)
	checkCollisions(report)
	finalizeSummary(report)
	return report, nil
}

func scanPluginDir(pluginDir, dirName, scope string, report *Report) {
	manifestPath := filepath.Join(pluginDir, "plugin.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_MANIFEST_MISSING",
			Severity: SeverityError,
			Title:    "Missing plugin.json manifest",
			Message:  fmt.Sprintf("Folder %q is inside plugins/ without a plugin.json manifest and will be ignored by the loader.", dirName),
			Path:     pluginDir,
			Hint:     "Add a plugin.json file with at least name and description.",
		})
		return
	}

	cleaned := StripJSONC(raw)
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
		return
	}

	// 檢查未知的頂層欄位（AGY 載入器會靜默丟棄）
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

	type pluginManifest struct {
		Name             string   `json:"name"`
		DisplayName      string   `json:"displayName"`
		Version          string   `json:"version"`
		Description      string   `json:"description"`
		Logo             string   `json:"logo"`
		SuggestedPrompts []string `json:"suggestedPrompts"`
		Disabled         bool     `json:"disabled"`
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
		return
	}

	effectiveName := strings.TrimSpace(m.Name)
	if effectiveName == "" {
		effectiveName = dirName
	}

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
	}

	// 檢查 logo 路徑規範
	if m.Logo != "" {
		validateLogo(pluginDir, manifestPath, m.Logo, report)
	}

	// 檢查 suggestedPrompts 數量上限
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

	pInfo := PluginInfo{
		Name:              effectiveName,
		DirName:           dirName,
		Scope:             scope,
		Path:              pluginDir,
		DisplayName:       m.DisplayName,
		Version:           m.Version,
		Description:       m.Description,
		DisabledByDefault: m.Disabled,
	}

	// 檢查 hooks.json 位置（原生外掛必須放在根目錄，不能放在 hooks/hooks.json）
	rootHooks := filepath.Join(pluginDir, "hooks.json")
	if _, err := os.Stat(rootHooks); err == nil {
		pInfo.HasHooks = true
	}
	nestedHooks := filepath.Join(pluginDir, "hooks", "hooks.json")
	if _, err := os.Stat(nestedHooks); err == nil && !pInfo.HasHooks {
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
	if rawMCP, err := os.ReadFile(mcpPath); err == nil {
		pInfo.HasMCP = true
		pInfo.MCPServers = inspectMCPConfig(mcpPath, effectiveName, rawMCP, report)
	}

	// 掃描外掛內建 Skills
	pluginSkillsDir := filepath.Join(pluginDir, "skills")
	if entries, err := os.ReadDir(pluginSkillsDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			skillFile := filepath.Join(pluginSkillsDir, entry.Name(), "SKILL.md")
			if info, err := os.Stat(skillFile); err == nil && !info.IsDir() {
				sName := scanSkillFile(skillFile, entry.Name(), "plugin:"+effectiveName, info.Size(), report)
				pInfo.Skills = append(pInfo.Skills, sName)
			}
		}
	}

	// 掃描外掛內建 Rules
	pluginRulesDir := filepath.Join(pluginDir, "rules")
	if entries, err := os.ReadDir(pluginRulesDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				continue
			}
			p := filepath.Join(pluginRulesDir, entry.Name())
			if info, err := entry.Info(); err == nil {
				addRule(report, RuleInfo{
					Name:      entry.Name(),
					Scope:     "plugin:" + effectiveName,
					Path:      p,
					SizeBytes: info.Size(),
				})
				pInfo.Rules = append(pInfo.Rules, entry.Name())
			}
		}
	}

	report.Plugins = append(report.Plugins, pInfo)
}

func validateLogo(pluginDir, manifestPath, logo string, report *Report) {
	lower := strings.ToLower(strings.TrimSpace(logo))
	// Marketplace 官方外掛允許 https:// 圖示網址；但本機開發外掛若寫 http:// 或本機絕對路徑則會有問題
	if strings.HasPrefix(lower, "https://") {
		return
	}
	if strings.HasPrefix(lower, "http://") || filepath.IsAbs(logo) {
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

	ext := strings.ToLower(filepath.Ext(logo))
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

	target := filepath.Join(pluginDir, filepath.FromSlash(logo))
	if info, err := os.Stat(target); err != nil || info.IsDir() {
		report.Findings = append(report.Findings, Finding{
			Code:     "PLUGIN_LOGO_MISSING",
			Severity: SeverityWarning,
			Title:    "Logo asset file missing",
			Message:  fmt.Sprintf("plugin.json references %q, but the file does not exist on disk.", logo),
			Path:     target,
		})
	}
}

func inspectMCPConfig(mcpPath, pluginName string, raw []byte, report *Report) []string {
	type mcpServerEntry struct {
		Command   string   `json:"command"`
		Args      []string `json:"args"`
		URL       string   `json:"url"`
		ServerURL string   `json:"serverUrl"`
	}
	type mcpConfig struct {
		MCPServers map[string]mcpServerEntry `json:"mcpServers"`
	}

	var cfg mcpConfig
	if err := json.Unmarshal(StripJSONC(raw), &cfg); err != nil {
		report.Findings = append(report.Findings, Finding{
			Code:     "MCP_CONFIG_INVALID",
			Severity: SeverityError,
			Title:    "Invalid mcp_config.json",
			Message:  fmt.Sprintf("Failed to parse %s: %v", mcpPath, err),
			Path:     mcpPath,
		})
		return nil
	}

	names := make([]string, 0, len(cfg.MCPServers))
	for name, srv := range cfg.MCPServers {
		names = append(names, name)

		// Warn on overly generic MCP server names
		if genericMCPNames[strings.ToLower(name)] {
			report.Findings = append(report.Findings, Finding{
				Code:     "MCP_NAME_UNPREFIXED",
				Severity: SeverityWarning,
				Title:    "Generic MCP server name",
				Message:  fmt.Sprintf("Plugin %q defines an overly generic MCP server key %q, risking namespace collisions.", pluginName, name),
				Path:     mcpPath,
				Hint:     fmt.Sprintf("Prefix the server key with your plugin name, e.g. %q.", pluginName+"-"+name),
			})
		}

		// Detect deprecated legacy HTTP+SSE endpoint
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

		// Check unexpanded ${PLUGIN_ROOT} / ${PLUGIN_DATA} inside command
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

		// Missing both command and url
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

	sort.Strings(names)
	return names
}

func scanSkillFile(skillPath, dirName, scope string, sizeBytes int64, report *Report) string {
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		return dirName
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

// parseSkillFrontmatter 輕量解析 SKILL.md 頂端的 YAML frontmatter（零外部套件依賴）。
func parseSkillFrontmatter(content string) (name, desc string, ok bool) {
	content = strings.TrimPrefix(content, "\uFEFF") // 剝離 Windows UTF-8 BOM
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", "", false
	}
	rest := normalized[4:]
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return "", "", false
	}

	block := rest[:endIdx]
	lines := strings.Split(block, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "name:") {
			name = trimYAMLQuotes(strings.TrimSpace(strings.TrimPrefix(trimmed, "name:")))
		} else if strings.HasPrefix(trimmed, "description:") {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "description:"))
			if val == ">" || val == ">-" || val == "|" || val == "|-" {
				// 收集多行折疊描述
				var parts []string
				for j := i + 1; j < len(lines); j++ {
					if strings.HasPrefix(lines[j], " ") || strings.HasPrefix(lines[j], "\t") {
						parts = append(parts, strings.TrimSpace(lines[j]))
						i = j
					} else {
						break
					}
				}
				desc = strings.Join(parts, " ")
			} else {
				desc = trimYAMLQuotes(val)
			}
		}
	}
	return name, desc, true
}

func trimYAMLQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func addRule(report *Report, rule RuleInfo) {
	report.Rules = append(report.Rules, rule)
	if rule.SizeBytes > largeRuleWarnBytes {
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
	// 依嚴重度排序 Findings（Error -> Warning -> Info）
	rank := map[Severity]int{
		SeverityError:   0,
		SeverityWarning: 1,
		SeverityInfo:    2,
	}
	sort.SliceStable(report.Findings, func(i, j int) bool {
		if rank[report.Findings[i].Severity] != rank[report.Findings[j].Severity] {
			return rank[report.Findings[i].Severity] < rank[report.Findings[j].Severity]
		}
		return report.Findings[i].Code < report.Findings[j].Code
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

	score := 100 - errs*20 - warns*7 - infos*1
	if score < 0 {
		score = 0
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
