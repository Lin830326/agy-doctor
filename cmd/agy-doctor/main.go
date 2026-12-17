package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agy-doctor/internal/doctor"
	"agy-doctor/internal/mcpserver"
)

// Version can be overridden at build time via -ldflags "-X main.Version=v0.2.0".
var Version = "0.2.0"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	switch os.Args[1] {
	case "serve":
		runServe()
	case "scan":
		runScan(os.Args[2:], false)
	case "fix":
		runScan(os.Args[2:], true)
	case "version", "-v", "--version":
		fmt.Printf("agy-doctor %s\n", Version)
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown subcommand: %s\n\n", os.Args[1])
		printUsage()
		os.Exit(2)
	}
}

func runServe() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := mcpserver.New(Version)
	if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil {
		fmt.Fprintf(os.Stderr, "agy-doctor MCP server error: %v\n", err)
		os.Exit(1)
	}
}

func runScan(args []string, forceFix bool) {
	cmdName := "scan"
	if forceFix {
		cmdName = "fix"
	}
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	workspace := fs.String("workspace", "", "Optional workspace directory to also audit (.agents/, GEMINI.md, AGENTS.md)")
	globalDir := fs.String("global", "", "Optional global config directory override (defaults to ~/.gemini/config)")
	pluginDir := fs.String("plugin", "", "Audit or fix a single plugin directory only")
	asJSON := fs.Bool("json", false, "Output report as JSON")
	strict := fs.Bool("strict", false, "Exit non-zero on errors or warnings (ideal for CI)")
	doFix := fs.Bool("fix", forceFix, "Enable safe auto-fix mode (pair with --dry-run to preview)")
	dryRun := fs.Bool("dry-run", false, "Preview auto-fix actions without modifying any files")
	_ = fs.Parse(args)

	if *doFix || *dryRun {
		fixRes, err := doctor.Fix(doctor.FixOptions{
			DryRun:    *dryRun,
			PluginDir: *pluginDir,
			ScanOptions: doctor.ScanOptions{
				GlobalConfigDir: *globalDir,
				WorkspaceDir:    *workspace,
			},
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Auto-fix failed: %v\n", err)
			os.Exit(1)
		}
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(fixRes)
		} else {
			printFixReport(fixRes)
		}
		if fixRes.AfterReport != nil && (fixRes.AfterReport.Summary.ErrorCount > 0 || (*strict && fixRes.AfterReport.Summary.WarnCount > 0)) {
			os.Exit(1)
		}
		return
	}

	var (
		report *doctor.Report
		err    error
	)
	if strings.TrimSpace(*pluginDir) != "" {
		report, err = doctor.ScanPluginPath(*pluginDir)
	} else {
		report, err = doctor.Scan(doctor.ScanOptions{
			GlobalConfigDir: *globalDir,
			WorkspaceDir:    *workspace,
		})
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Scan failed: %v\n", err)
		os.Exit(1)
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		printHumanReport(report)
	}

	if report.Summary.ErrorCount > 0 || (*strict && report.Summary.WarnCount > 0) {
		os.Exit(1)
	}
}

func printFixReport(res *doctor.FixResult) {
	mode := "Auto-Fix Complete"
	if res.DryRun {
		mode = "Auto-Fix Preview (Dry Run, no files modified)"
	}
	fmt.Printf("AGY Doctor %s — %s\n", Version, mode)
	fmt.Println(strings.Repeat("=", 56))
	fmt.Printf("Health Score: %d -> %d / 100\n", res.BeforeScore, res.AfterScore)
	fmt.Printf("Actions:      %d applied/planned | %d skipped (manual review)\n", len(res.Applied), len(res.Skipped))

	if len(res.Applied) > 0 {
		fmt.Println("\nFixes:")
		for _, a := range res.Applied {
			fmt.Printf("  [%s] (%s) %s\n", strings.ToUpper(a.Status), a.Code, a.Description)
			if a.Path != "" {
				fmt.Printf("      Path: %s\n", a.Path)
			}
		}
	}
	if len(res.Skipped) > 0 {
		fmt.Println("\nSkipped:")
		for _, s := range res.Skipped {
			fmt.Printf("  [%s] (%s) %s\n", strings.ToUpper(s.Status), s.Code, s.Description)
			if s.Reason != "" {
				fmt.Printf("      Reason: %s\n", s.Reason)
			}
		}
	}
	if len(res.Applied) == 0 && len(res.Skipped) == 0 {
		fmt.Println("\n[OK] No fixable issues found. Everything looks clean!")
	}
}

func printHumanReport(r *doctor.Report) {
	s := r.Summary
	fmt.Printf("AGY Doctor %s — Environment Health Report\n", Version)
	fmt.Println(strings.Repeat("=", 56))
	if r.GlobalConfigDir != "" {
		fmt.Printf("Global Dir:   %s\n", r.GlobalConfigDir)
	}
	if r.WorkspaceDir != "" {
		fmt.Printf("Target Path:  %s\n", r.WorkspaceDir)
	}
	fmt.Printf("Health Score: %d / 100\n", s.HealthScore)
	fmt.Printf("Inventory:    %d Plugins | %d Skills | %d Rules\n", s.PluginCount, s.SkillCount, s.RuleCount)
	fmt.Printf("Findings:     %d Errors  | %d Warnings | %d Info\n", s.ErrorCount, s.WarnCount, s.InfoCount)

	if len(r.Findings) == 0 {
		fmt.Println("\n[OK] No issues found. Your Antigravity customizations look clean!")
		return
	}

	fmt.Println("\nFindings:")
	fixableCount := 0
	for _, f := range r.Findings {
		tag := ""
		if f.AutoFixable {
			tag = " [auto-fixable]"
			fixableCount++
		}
		fmt.Printf("  [%s] (%s) %s%s\n", strings.ToUpper(string(f.Severity)), f.Code, f.Title, tag)
		fmt.Printf("      Detail: %s\n", f.Message)
		if f.Path != "" {
			fmt.Printf("      Path:   %s\n", f.Path)
		}
		if f.Hint != "" {
			fmt.Printf("      Hint:   %s\n", f.Hint)
		}
	}
	if fixableCount > 0 {
		fmt.Printf("\nTip: %d issue(s) can be safely auto-fixed. Preview with `agy-doctor fix --dry-run` or apply with `agy-doctor fix`.\n", fixableCount)
	}
}

func printUsage() {
	fmt.Printf(`agy-doctor %s — Zero-dependency Go Antigravity Diagnostics CLI & MCP App Server

Usage:
  agy-doctor scan [--workspace <dir>] [--plugin <dir>] [--fix] [--dry-run] [--json] [--strict]
  agy-doctor fix  [--workspace <dir>] [--plugin <dir>] [--dry-run] [--json]
  agy-doctor serve          Start Stdio MCP Server (with embedded SEP-1865 MCP App)
  agy-doctor version        Print version

Examples:
  agy-doctor scan
  agy-doctor scan --workspace . --strict
  agy-doctor fix  --plugin ./plugin --dry-run
  agy-doctor fix  --plugin ./plugin
`, Version)
}
