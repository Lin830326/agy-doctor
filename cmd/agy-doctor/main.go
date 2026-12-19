package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agy-doctor/internal/doctor"
	"agy-doctor/internal/mcpserver"
)

// Version can be overridden at build time via -ldflags "-X main.Version=0.2.0".
var Version = "0.2.0"

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "serve":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "Unexpected arguments for serve: %s\n", strings.Join(args[1:], " "))
			return 2
		}
		return runServe(stderr)
	case "scan":
		return runScan(args[1:], false, stdout, stderr)
	case "fix":
		return runScan(args[1:], true, stdout, stderr)
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "agy-doctor %s\n", Version)
		return 0
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "Unknown subcommand: %s\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func runServe(stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := mcpserver.New(Version)
	if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil {
		// 收到 SIGINT / SIGTERM 優雅關閉時應回傳 Exit 0，避免程序管理器誤判異常崩潰
		if errors.Is(err, context.Canceled) {
			return 0
		}
		fmt.Fprintf(stderr, "agy-doctor MCP server error: %v\n", err)
		return 1
	}
	return 0
}

func runScan(args []string, forceFix bool, stdout, stderr io.Writer) int {
	cmdName := "scan"
	if forceFix {
		cmdName = "fix"
	}
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(stderr)

	workspace := fs.String("workspace", "", "Optional workspace directory to also audit (.agents/, GEMINI.md, AGENTS.md)")
	globalDir := fs.String("global", "", "Optional global config directory override (defaults to ~/.gemini/config)")
	pluginDir := fs.String("plugin", "", "Audit or fix a single plugin directory only")
	planHash := fs.String("plan-hash", "", "Optional planHash from a prior --dry-run preview to guard against TOCTOU drift")
	asJSON := fs.Bool("json", false, "Output report as JSON")
	strict := fs.Bool("strict", false, "Exit non-zero on errors or warnings (ideal for CI)")
	doFix := fs.Bool("fix", forceFix, "Enable safe auto-fix mode (pair with --dry-run to preview)")
	dryRun := fs.Bool("dry-run", false, "Preview auto-fix actions without modifying any files")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	// 拒絕未預期的 positional 參數，避免 `agy-doctor scan ./plugin --json` 靜默忽略參數並誤掃全域目錄
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "Error: unexpected positional argument(s): %s\n", strings.Join(fs.Args(), " "))
		fmt.Fprintf(stderr, "Hint: use --plugin <dir> for a single plugin or --workspace <dir> for a workspace.\n")
		return 2
	}

	if *doFix || *dryRun {
		fixRes, err := doctor.Fix(doctor.FixOptions{
			DryRun:           *dryRun,
			ExpectedPlanHash: *planHash,
			PluginDir:        *pluginDir,
			ScanOptions: doctor.ScanOptions{
				GlobalConfigDir: *globalDir,
				WorkspaceDir:    *workspace,
			},
		})
		if err != nil {
			fmt.Fprintf(stderr, "Auto-fix failed: %v\n", err)
			return 1
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(fixRes); err != nil {
				fmt.Fprintf(stderr, "Failed to encode JSON output: %v\n", err)
				return 1
			}
		} else {
			printFixReport(stdout, fixRes)
		}
		if len(fixRes.Failed) > 0 || doctor.ShouldFailExit(fixRes.AfterReport, *strict) {
			return 1
		}
		return 0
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
		fmt.Fprintf(stderr, "Scan failed: %v\n", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "Failed to encode JSON output: %v\n", err)
			return 1
		}
	} else {
		printHumanReport(stdout, report)
	}

	if doctor.ShouldFailExit(report, *strict) {
		return 1
	}
	return 0
}

func printFixReport(w io.Writer, res *doctor.FixResult) {
	mode := "Auto-Fix Complete"
	if res.DryRun {
		mode = "Auto-Fix Preview (Dry Run, no files modified)"
	}
	fmt.Fprintf(w, "AGY Doctor %s — %s\n", Version, mode)
	fmt.Fprintln(w, strings.Repeat("=", 56))
	fmt.Fprintf(w, "Health Score: %d -> %d / 100\n", res.BeforeScore, res.AfterScore)
	if res.PlanHash != "" {
		fmt.Fprintf(w, "Plan Hash:    %s\n", res.PlanHash)
	}
	fmt.Fprintf(w, "Actions:      %d applied/planned | %d failed | %d skipped (manual review)\n",
		len(res.Applied), len(res.Failed), len(res.Skipped))

	if len(res.Applied) > 0 {
		fmt.Fprintln(w, "\nFixes:")
		for _, a := range res.Applied {
			fmt.Fprintf(w, "  [%s] (%s) %s\n", strings.ToUpper(a.Status), a.Code, a.Description)
			if a.Path != "" {
				fmt.Fprintf(w, "      Path: %s\n", a.Path)
			}
		}
	}
	if len(res.Failed) > 0 {
		fmt.Fprintln(w, "\nFailed:")
		for _, f := range res.Failed {
			fmt.Fprintf(w, "  [FAILED] (%s) %s\n", f.Code, f.Description)
			if f.Path != "" {
				fmt.Fprintf(w, "      Path:   %s\n", f.Path)
			}
			if f.Reason != "" {
				fmt.Fprintf(w, "      Reason: %s\n", f.Reason)
			}
		}
	}
	if len(res.Skipped) > 0 {
		fmt.Fprintln(w, "\nSkipped:")
		for _, s := range res.Skipped {
			fmt.Fprintf(w, "  [%s] (%s) %s\n", strings.ToUpper(s.Status), s.Code, s.Description)
			if s.Reason != "" {
				fmt.Fprintf(w, "      Reason: %s\n", s.Reason)
			}
		}
	}
	if len(res.Applied) == 0 && len(res.Failed) == 0 && len(res.Skipped) == 0 {
		fmt.Fprintln(w, "\n[OK] No fixable issues found. Everything looks clean!")
	}
}

func printHumanReport(w io.Writer, r *doctor.Report) {
	s := r.Summary
	fmt.Fprintf(w, "AGY Doctor %s — Environment Health Report\n", Version)
	fmt.Fprintln(w, strings.Repeat("=", 56))
	if r.GlobalConfigDir != "" {
		fmt.Fprintf(w, "Global Dir:   %s\n", r.GlobalConfigDir)
	}
	if r.WorkspaceDir != "" {
		fmt.Fprintf(w, "Workspace:    %s\n", r.WorkspaceDir)
	}
	if r.PluginDir != "" {
		fmt.Fprintf(w, "Plugin Dir:   %s\n", r.PluginDir)
	}
	fmt.Fprintf(w, "Health Score: %d / 100\n", s.HealthScore)
	fmt.Fprintf(w, "Inventory:    %d Plugins | %d Skills | %d Rules\n", s.PluginCount, s.SkillCount, s.RuleCount)
	fmt.Fprintf(w, "Findings:     %d Errors  | %d Warnings | %d Info\n", s.ErrorCount, s.WarnCount, s.InfoCount)

	if len(r.Findings) == 0 {
		fmt.Fprintln(w, "\n[OK] No issues found. Your Antigravity customizations look clean!")
		return
	}

	fmt.Fprintln(w, "\nFindings:")
	fixableCount := 0
	for _, f := range r.Findings {
		tag := ""
		if f.AutoFixable {
			tag = " [auto-fixable]"
			fixableCount++
		}
		fmt.Fprintf(w, "  [%s] (%s) %s%s\n", strings.ToUpper(string(f.Severity)), f.Code, f.Title, tag)
		fmt.Fprintf(w, "      Detail: %s\n", f.Message)
		if f.Path != "" {
			fmt.Fprintf(w, "      Path:   %s\n", f.Path)
		}
		if f.Hint != "" {
			fmt.Fprintf(w, "      Hint:   %s\n", f.Hint)
		}
	}
	if fixableCount > 0 {
		fmt.Fprintf(w, "\nTip: %d issue(s) can be safely auto-fixed. Preview with `agy-doctor fix --dry-run` or apply with `agy-doctor fix`.\n", fixableCount)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `agy-doctor %s — Zero-dependency Go Antigravity Diagnostics CLI & MCP App Server

Usage:
  agy-doctor scan [--global <dir>] [--workspace <dir>] [--plugin <dir>] [--fix] [--dry-run] [--plan-hash <hash>] [--json] [--strict]
  agy-doctor fix  [--global <dir>] [--workspace <dir>] [--plugin <dir>] [--dry-run] [--plan-hash <hash>] [--json] [--strict]
  agy-doctor serve          Start Stdio MCP Server (with embedded SEP-1865 MCP App)
  agy-doctor version        Print version

Examples:
  agy-doctor scan
  agy-doctor scan --workspace . --strict
  agy-doctor scan --plugin ./plugin --strict
  agy-doctor fix  --plugin ./plugin --dry-run
  agy-doctor fix  --plugin ./plugin --plan-hash <hash-from-dry-run>
`, Version)
}
