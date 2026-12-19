package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agy-doctor/internal/doctor"
	"agy-doctor/internal/ui"
)

const (
	// DashboardURI is the SEP-1865 MCP App UI resource URI.
	DashboardURI = "ui://agy-doctor/dashboard.html"
	// AppMIMEType is the standard MIME type Antigravity recognizes for MCP Apps.
	AppMIMEType = "text/html;profile=mcp-app"

	maxUIHTMLBytes            = 10 * 1024 * 1024 // Antigravity MCP App HTML resource limit: 10 MiB
	maxStructuredPayloadBytes = 850 * 1024       // Keep safely below Antigravity's 1 MiB trajectory CallToolResult cap
)

// ScanInput defines optional scan scope parameters.
// Antigravity entrypoint launches invoke tools with `{}` so all fields are optional.
type ScanInput struct {
	WorkspaceDir    string `json:"workspaceDir,omitempty" jsonschema:"Optional workspace directory to also audit (.agents/, GEMINI.md, AGENTS.md)"`
	GlobalConfigDir string `json:"globalConfigDir,omitempty" jsonschema:"Optional override for global config directory (defaults to ~/.gemini/config)"`
	PluginDir       string `json:"pluginDir,omitempty" jsonschema:"Optional single plugin directory to refresh in plugin-only mode"`
}

// ScanPluginInput audits a single plugin folder under development.
type ScanPluginInput struct {
	PluginDir string `json:"pluginDir" jsonschema:"Path to a single Antigravity plugin directory containing plugin.json"`
}

// FixInput controls safe auto-fix execution with dry-run-by-default safety and optional TOCTOU planHash check.
type FixInput struct {
	DryRun           *bool  `json:"dryRun,omitempty" jsonschema:"Defaults to true (safe preview without modifying files). Pass false explicitly to write fixes to disk."`
	ExpectedPlanHash string `json:"expectedPlanHash,omitempty" jsonschema:"Optional planHash from a prior dry-run preview to guard against TOCTOU file drift before applying."`
	WorkspaceDir     string `json:"workspaceDir,omitempty" jsonschema:"Optional workspace directory to include in auto-fix"`
	PluginDir        string `json:"pluginDir,omitempty" jsonschema:"Optional single plugin directory to auto-fix (isolated from global config)"`
	GlobalConfigDir  string `json:"globalConfigDir,omitempty" jsonschema:"Optional override for global config directory (defaults to ~/.gemini/config)"`
}

func boolPtr(v bool) *bool { return &v }

// New constructs the AGY Doctor MCP Server with all tools and the embedded MCP App resource.
func New(version string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "agy-doctor",
		Version: version,
	}, nil)

	readOnlyAnnotations := &mcp.ToolAnnotations{
		ReadOnlyHint:   true,
		IdempotentHint: true,
		OpenWorldHint:  boolPtr(false),
	}
	fixAnnotations := &mcp.ToolAnnotations{
		ReadOnlyHint:    false,
		DestructiveHint: boolPtr(false),
		IdempotentHint:  true,
		OpenWorldHint:   boolPtr(false),
	}

	// 1. Register embedded single-file MCP App HTML (supports bounded dev hot-reload via AGY_DOCTOR_UI_HTML)
	server.AddResource(&mcp.Resource{
		URI:         DashboardURI,
		Name:        "AGY Doctor Dashboard",
		Title:       "AGY Doctor Interactive Dashboard",
		Description: "Self-contained SEP-1865 MCP App UI for inspecting and auto-fixing Antigravity plugins, skills, and rules.",
		MIMEType:    AppMIMEType,
		Meta: mcp.Meta{
			"ui": map[string]any{
				"prefersBorder": false,
			},
		},
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		html := ui.DashboardHTML
		if devPath := strings.TrimSpace(os.Getenv("AGY_DOCTOR_UI_HTML")); devPath != "" {
			if loaded, ok := loadDevHTML(devPath); ok {
				html = loaded
			}
		}
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{
				{
					URI:      DashboardURI,
					MIMEType: AppMIMEType,
					Text:     html,
					Meta: mcp.Meta{
						"ui": map[string]any{
							"prefersBorder": false,
						},
					},
				},
			},
		}, nil
	})

	// 2. Primary dashboard tool with aux_pane and global entrypoints
	mcp.AddTool(server, &mcp.Tool{
		Name:        "agy_doctor_dashboard",
		Title:       "AGY Doctor",
		Description: "Audit local Google Antigravity global and workspace customizations (plugins, skills, rules, hooks, MCP configs) and open the interactive MCP App side pane.",
		Annotations: readOnlyAnnotations,
		Meta: mcp.Meta{
			"ui": map[string]any{
				"resourceUri": DashboardURI,
			},
			"com.google.antigravity/ui": map[string]any{
				"entrypoints": []map[string]any{
					{"type": "aux_pane", "title": "AGY Doctor"},
					{"type": "global", "title": "AGY Doctor"},
				},
			},
		},
	}, handleScan)

	// 3. Single plugin pre-publish audit tool
	mcp.AddTool(server, &mcp.Tool{
		Name:        "agy_doctor_scan_plugin",
		Title:       "Audit Plugin Directory",
		Description: "Audit a single Antigravity plugin folder (plugin.json, .antigravity-plugin/plugin.json, mcp_config.json, hooks.json, skills, rules) before publishing.",
		Annotations: readOnlyAnnotations,
		Meta: mcp.Meta{
			"ui": map[string]any{
				"resourceUri": DashboardURI,
			},
		},
	}, handleScanPlugin)

	// 4. Safe auto-fix tool (defaults to dryRun=true preview; pass dryRun=false to apply; strictly never touches config.json)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "agy_doctor_fix",
		Title:       "Auto-Fix Customizations",
		Description: "Safely auto-fix deterministic Antigravity plugin/skill issues (misplaced hooks/hooks.json, leading ${PLUGIN_ROOT} in MCP command, missing SKILL.md frontmatter, unknown plugin.json keys). Defaults to dryRun=true preview; pass dryRun=false explicitly (optionally with expectedPlanHash) to apply.",
		Annotations: fixAnnotations,
		Meta: mcp.Meta{
			"ui": map[string]any{
				"resourceUri": DashboardURI,
			},
		},
	}, handleFix)

	// 5. App-only refresh endpoint (hidden from model context)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "agy_doctor_refresh",
		Title:       "Refresh Audit",
		Description: "App-only refresh endpoint for the AGY Doctor dashboard UI (supports both environment and single-plugin mode).",
		Annotations: readOnlyAnnotations,
		Meta: mcp.Meta{
			"ui": map[string]any{
				"visibility": []string{"app"},
			},
		},
	}, handleScan)

	return server
}

func loadDevHTML(devPath string) (string, bool) {
	ext := strings.ToLower(filepath.Ext(devPath))
	if ext != ".html" && ext != ".htm" {
		return "", false
	}
	f, err := os.Open(devPath)
	if err != nil {
		return "", false
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxUIHTMLBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > maxUIHTMLBytes {
		return "", false
	}
	return string(raw), true
}

func handleScan(ctx context.Context, req *mcp.CallToolRequest, in ScanInput) (*mcp.CallToolResult, *doctor.Report, error) {
	var (
		report *doctor.Report
		err    error
	)
	if strings.TrimSpace(in.PluginDir) != "" {
		report, err = doctor.ScanPluginPathContext(ctx, in.PluginDir)
	} else {
		report, err = doctor.ScanContext(ctx, doctor.ScanOptions{
			GlobalConfigDir: in.GlobalConfigDir,
			WorkspaceDir:    in.WorkspaceDir,
		})
	}
	if err != nil {
		return nil, nil, err
	}
	report = capReportForTrajectory(report)
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: formatSummaryText(report)},
		},
	}, report, nil
}

func handleScanPlugin(ctx context.Context, req *mcp.CallToolRequest, in ScanPluginInput) (*mcp.CallToolResult, *doctor.Report, error) {
	if strings.TrimSpace(in.PluginDir) == "" {
		return nil, nil, fmt.Errorf("pluginDir is required")
	}
	report, err := doctor.ScanPluginPathContext(ctx, in.PluginDir)
	if err != nil {
		return nil, nil, err
	}
	report = capReportForTrajectory(report)
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: formatSummaryText(report)},
		},
	}, report, nil
}

func handleFix(ctx context.Context, req *mcp.CallToolRequest, in FixInput) (*mcp.CallToolResult, *doctor.FixResult, error) {
	// 安全預設：未顯式提供 dryRun 時一律視為 dryRun=true 唯讀預覽，避免模型誤呼叫即改檔
	dryRun := true
	if in.DryRun != nil {
		dryRun = *in.DryRun
	}

	fixRes, err := doctor.FixContext(ctx, doctor.FixOptions{
		DryRun:           dryRun,
		ExpectedPlanHash: in.ExpectedPlanHash,
		PluginDir:        in.PluginDir,
		ScanOptions: doctor.ScanOptions{
			GlobalConfigDir: in.GlobalConfigDir,
			WorkspaceDir:    in.WorkspaceDir,
		},
	})
	if err != nil {
		return nil, nil, err
	}
	if fixRes.AfterReport != nil {
		fixRes.AfterReport = capReportForTrajectory(fixRes.AfterReport)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: formatFixSummaryText(fixRes)},
		},
	}, fixRes, nil
}

// capReportForTrajectory 確保回傳給 MCP App 的 StructuredContent 安全低於 Antigravity 1 MiB trajectory 上限。
func capReportForTrajectory(r *doctor.Report) *doctor.Report {
	if r == nil {
		return nil
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) <= maxStructuredPayloadBytes {
		return r
	}

	cloned := *r
	cloned.Plugins = append([]doctor.PluginInfo(nil), r.Plugins...)
	cloned.Skills = append([]doctor.SkillInfo(nil), r.Skills...)
	cloned.Rules = append([]doctor.RuleInfo(nil), r.Rules...)
	cloned.Findings = append([]doctor.Finding(nil), r.Findings...)

	// 第一步：縮減冗長的 skill/plugin description 預覽文字
	for i := range cloned.Skills {
		if len(cloned.Skills[i].Description) > 240 {
			cloned.Skills[i].Description = cloned.Skills[i].Description[:237] + "..."
		}
	}
	for i := range cloned.Plugins {
		if len(cloned.Plugins[i].Description) > 240 {
			cloned.Plugins[i].Description = cloned.Plugins[i].Description[:237] + "..."
		}
	}

	if raw, err := json.Marshal(&cloned); err == nil && len(raw) <= maxStructuredPayloadBytes {
		return &cloned
	}

	// 第二步：若仍過大，保留前 200 筆最高嚴重度 Findings 並附上明確截斷提示
	if len(cloned.Findings) > 200 {
		omitted := len(cloned.Findings) - 200
		cloned.Findings = append(cloned.Findings[:200], doctor.Finding{
			Code:     "REPORT_TRUNCATED",
			Severity: doctor.SeverityInfo,
			Title:    "Report findings truncated to fit 1 MiB MCP payload limit",
			Message:  fmt.Sprintf("Omitted %d lower-priority finding(s). Run `agy-doctor scan --json` via CLI for the full uncapped output.", omitted),
		})
	}
	return &cloned
}

func formatFixSummaryText(res *doctor.FixResult) string {
	var b strings.Builder
	if res.DryRun {
		fmt.Fprintf(&b, "AGY Doctor Auto-Fix Preview (Dry Run) | Current Health Score: %d/100\n", res.BeforeScore)
	} else {
		fmt.Fprintf(&b, "AGY Doctor Auto-Fix Complete | Health Score: %d -> %d/100\n", res.BeforeScore, res.AfterScore)
	}
	if res.PlanHash != "" {
		fmt.Fprintf(&b, "Plan Hash: %s\n", res.PlanHash)
	}
	fmt.Fprintf(&b, "Applied/Planned: %d | Failed: %d | Skipped (manual review): %d\n", len(res.Applied), len(res.Failed), len(res.Skipped))
	for _, a := range res.Applied {
		fmt.Fprintf(&b, "- [%s][%s] %s (%s)\n", strings.ToUpper(a.Status), a.Code, a.Description, a.Path)
	}
	for _, f := range res.Failed {
		fmt.Fprintf(&b, "- [FAILED][%s] %s (%s): %s\n", f.Code, f.Description, f.Path, f.Reason)
	}
	for _, s := range res.Skipped {
		fmt.Fprintf(&b, "- [SKIPPED][%s] %s: %s\n", s.Code, s.Description, s.Reason)
	}
	return b.String()
}

func formatSummaryText(r *doctor.Report) string {
	s := r.Summary
	var b strings.Builder
	scopeLabel := "Environment"
	if r.ScopeMode == doctor.ScopeModePlugin {
		scopeLabel = "Single Plugin"
	}
	fmt.Fprintf(&b, "AGY Doctor %s Audit Complete | Health Score: %d/100\n", scopeLabel, s.HealthScore)
	if r.PluginDir != "" {
		fmt.Fprintf(&b, "Plugin Dir: %s\n", r.PluginDir)
	}
	fmt.Fprintf(&b, "Inventory: %d Plugins, %d Skills, %d Rules | Findings: %d Errors, %d Warnings, %d Info\n",
		s.PluginCount, s.SkillCount, s.RuleCount, s.ErrorCount, s.WarnCount, s.InfoCount)

	if len(r.Findings) == 0 {
		b.WriteString("No issues found.")
		return b.String()
	}

	limit := len(r.Findings)
	if limit > 12 {
		limit = 12
	}
	b.WriteString("\nKey findings:\n")
	for _, f := range r.Findings[:limit] {
		fmt.Fprintf(&b, "- [%s][%s] %s: %s\n", strings.ToUpper(string(f.Severity)), f.Code, f.Title, f.Message)
	}
	if len(r.Findings) > limit {
		fmt.Fprintf(&b, "...and %d more item(s). View the full list in the AGY Doctor side pane.\n", len(r.Findings)-limit)
	}
	return b.String()
}
