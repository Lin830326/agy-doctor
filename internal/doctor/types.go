package doctor

import "time"

// Severity 代表診斷問題的嚴重等級。
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// ScopeMode 明確標示報告屬於全環境掃描或單一外掛掃描，避免 UI/CLI 誤混範圍。
const (
	ScopeModeEnvironment = "environment"
	ScopeModePlugin      = "plugin"
)

// ScanOptions 控制掃描範圍；未指定時會使用系統預設路徑。
type ScanOptions struct {
	// GlobalConfigDir 預設為 ~/.gemini/config
	GlobalConfigDir string `json:"globalConfigDir,omitempty"`
	// WorkspaceDir 若指定，會一併掃描工作區的 .agents/、GEMINI.md、AGENTS.md
	WorkspaceDir string `json:"workspaceDir,omitempty"`
}

// Report 是 agy-doctor 的完整診斷結果，供 CLI、MCP Tool 與 MCP App UI 共用。
type Report struct {
	GeneratedAt     time.Time    `json:"generatedAt"`
	ScopeMode       string       `json:"scopeMode"`
	GlobalConfigDir string       `json:"globalConfigDir,omitempty"`
	WorkspaceDir    string       `json:"workspaceDir,omitempty"`
	PluginDir       string       `json:"pluginDir,omitempty"`
	Summary         Summary      `json:"summary"`
	Plugins         []PluginInfo `json:"plugins"`
	Skills          []SkillInfo  `json:"skills"`
	Rules           []RuleInfo   `json:"rules"`
	Findings        []Finding    `json:"findings"`
}

// Summary 提供儀表板頂端快速總覽數字。
type Summary struct {
	PluginCount int `json:"pluginCount"`
	SkillCount  int `json:"skillCount"`
	RuleCount   int `json:"ruleCount"`
	ErrorCount  int `json:"errorCount"`
	WarnCount   int `json:"warnCount"`
	InfoCount   int `json:"infoCount"`
	HealthScore int `json:"healthScore"` // 0..100 綜合健康分數（由 A-Lang Z3 閘門計算）
}

// PluginInfo 記錄掃描到的單一 Antigravity Plugin 結構摘要。
type PluginInfo struct {
	Name              string   `json:"name"`
	DirName           string   `json:"dirName"`
	Scope             string   `json:"scope"` // "global", "workspace", "local-target"
	Path              string   `json:"path"`
	ManifestPath      string   `json:"manifestPath,omitempty"`
	DisplayName       string   `json:"displayName,omitempty"`
	Version           string   `json:"version,omitempty"`
	Description       string   `json:"description,omitempty"`
	DisabledByDefault bool     `json:"disabledByDefault,omitempty"`
	HasHooks          bool     `json:"hasHooks"`
	HasMCP            bool     `json:"hasMcp"`
	MCPServers        []string `json:"mcpServers,omitempty"`
	Skills            []string `json:"skills,omitempty"`
	Agents            []string `json:"agents,omitempty"`
	Rules             []string `json:"rules,omitempty"`
}

// SkillInfo 記錄獨立或外掛內的 Skill 資訊。
type SkillInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Scope       string `json:"scope"` // "global", "workspace", "plugin:<name>"
	Path        string `json:"path"`
	SizeBytes   int64  `json:"sizeBytes"`
}

// RuleInfo 記錄 GEMINI.md / AGENTS.md / rules/*.md 檔案資訊。
type RuleInfo struct {
	Name      string `json:"name"`
	Scope     string `json:"scope"` // "global", "workspace", "plugin:<name>"
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
}

// Finding 代表單一診斷建議或潛在錯誤。
type Finding struct {
	Code        string   `json:"code"`
	Severity    Severity `json:"severity"`
	Title       string   `json:"title"`
	Message     string   `json:"message"`
	Path        string   `json:"path,omitempty"`
	Hint        string   `json:"hint,omitempty"`
	AutoFixable bool     `json:"autoFixable,omitempty"`
}
