package mcpserver

import (
	"context"
	"fmt"
	"os"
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
)

// ScanInput defines optional scan scope parameters.
// Antigravity entrypoint launches invoke tools with `{}` so all fields are optional.
type ScanInput struct {
	WorkspaceDir    string `json:"workspaceDir,omitempty" jsonschema:"Optional workspace directory to also audit (.agents/, GEMINI.md, AGENTS.md)"`
	GlobalConfigDir string `json:"globalConfigDir,omitempty" jsonschema:"Optional override for global config directory (defaults to ~/.gemini/config)"`
}

// ScanPluginInput audits a single plugin folder under development.
type ScanPluginInput struct {
	PluginDir string `json:"pluginDir" jsonschema:"Path to a single Antigravity plugin directory containing plugin.json"`
}

// FixInput controls safe auto-fix execution with optional dry-run preview.
type FixInput struct {
	DryRun          bool   `json:"dryRun,omitempty" jsonschema:"When true, preview planned fixes without modifying any files"`
	WorkspaceDir    string `json:"workspaceDir,omitempty" jsonschema:"Optional workspace directory to include in auto-fix"`
	PluginDir       string `json:"pluginDir,omitempty" jsonschema:"Optional single plugin directory to auto-fix"`
	GlobalConfigDir string `json:"globalConfigDir,omitempty" jsonschema:"Optional override for global config directory (defaults to ~/.gemini/config)"`
}

// New constructs the AGY Doctor MCP Server with all tools and the embedded MCP App resource.
func New(version string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "agy-doctor",
		Version: version,
	}, nil)

	// 1. Register embedded single-file MCP App HTML (supports hot reload via AGY_DOCTOR_UI_HTML)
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
			if raw, err := os.ReadFile(devPath); err == nil && len(raw) > 0 {
				html = string(raw)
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
		Description: "Audit a single Antigravity plugin folder (plugin.json, mcp_config.json, hooks.json, skills, rules) before publishing.",
		Meta: mcp.Meta{
			"ui": map[string]any{
				"resourceUri": DashboardURI,
			},
		},
	}, handleScanPlugin)

	// 4. Safe auto-fix tool (shared by model and MCP App UI; strictly never touches config.json)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "agy_doctor_fix",
		Title:       "Auto-Fix Customizations",
		Description: "Safely auto-fix deterministic Antigravity plugin/skill issues (misplaced hooks/hooks.json, unexpanded ${PLUGIN_ROOT} in MCP command, missing SKILL.md frontmatter, unknown plugin.json keys). Supports dryRun=true preview.",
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
		Description: "App-only refresh endpoint for the AGY Doctor dashboard UI.",
		Meta: mcp.Meta{
			"ui": map[string]any{
				"visibility": []string{"app"},
			},
		},
	}, handleScan)

	return server
}

func handleScan(ctx context.Context, req *mcp.CallToolRequest, in ScanInput) (*mcp.CallToolResult, *doctor.Report, error) {
	report, err := doctor.Scan(doctor.ScanOptions{
		GlobalConfigDir: in.GlobalConfigDir,
		WorkspaceDir:    in.WorkspaceDir,
	})
	if err != nil {
		return nil, nil, err
	}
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
	report, err := doctor.ScanPluginPath(in.PluginDir)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: formatSummaryText(report)},
		},
	}, report, nil
}

func handleFix(ctx context.Context, req *mcp.CallToolRequest, in FixInput) (*mcp.CallToolResult, *doctor.FixResult, error) {
	fixRes, err := doctor.Fix(doctor.FixOptions{
		DryRun:    in.DryRun,
		PluginDir: in.PluginDir,
		ScanOptions: doctor.ScanOptions{
			GlobalConfigDir: in.GlobalConfigDir,
			WorkspaceDir:    in.WorkspaceDir,
		},
	})
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: formatFixSummaryText(fixRes)},
		},
	}, fixRes, nil
}

func formatFixSummaryText(res *doctor.FixResult) string {
	var b strings.Builder
	if res.DryRun {
		fmt.Fprintf(&b, "AGY Doctor Auto-Fix Preview (Dry Run) | Current Health Score: %d/100\n", res.BeforeScore)
	} else {
		fmt.Fprintf(&b, "AGY Doctor Auto-Fix Complete | Health Score: %d -> %d/100\n", res.BeforeScore, res.AfterScore)
	}
	fmt.Fprintf(&b, "Applied/Planned: %d | Skipped (manual review): %d\n", len(res.Applied), len(res.Skipped))
	for _, a := range res.Applied {
		fmt.Fprintf(&b, "- [%s][%s] %s (%s)\n", strings.ToUpper(a.Status), a.Code, a.Description, a.Path)
	}
	for _, s := range res.Skipped {
		fmt.Fprintf(&b, "- [SKIPPED][%s] %s: %s\n", s.Code, s.Description, s.Reason)
	}
	return b.String()
}

func formatSummaryText(r *doctor.Report) string {
	s := r.Summary
	var b strings.Builder
	fmt.Fprintf(&b, "AGY Doctor Audit Complete | Health Score: %d/100\n", s.HealthScore)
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
