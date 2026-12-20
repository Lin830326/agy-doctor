# AGY Doctor (Go)

**English** | [繁體中文](README.zh-TW.md)

[![CI](https://github.com/Lin830326/agy-doctor/actions/workflows/ci.yml/badge.svg)](https://github.com/Lin830326/agy-doctor/actions/workflows/ci.yml)
[![Latest Release](https://img.shields.io/github/v/release/Lin830326/agy-doctor?color=0b7285)](https://github.com/Lin830326/agy-doctor/releases/latest)
[![Go](https://img.shields.io/badge/Go-0%20runtime%20deps-00ADD8?logo=go&logoColor=white)](go.mod)
[![Z3 Gate](https://img.shields.io/badge/Mutation%20Gate-A--Lang%20Z3-118d4f)](specs/doctor_gate.alang)
[![License](https://img.shields.io/badge/License-Apache--2.0-blue)](LICENSE)

> Zero-dependency, single-binary **Google Antigravity Plugin + embedded MCP App side pane + CLI** for auditing and safely auto-fixing Antigravity customizations.  
> Built with Go, the official [`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk) (co-maintained with Google), and `//go:embed`.

### What's New in v0.3.0
- **Hardened `config.json` & filesystem boundaries**: Enforces root confinement with Go's `os.OpenRoot`, `os.SameFile` inode checks (blocks symlink/hardlink aliasing to `config.json`), atomic temp+sync+retry writes, and compile-time Z3-verified read/write & scoring gates ([`specs/doctor_gate.alang`](specs/doctor_gate.alang) → zero-dependency [`internal/gate`](internal/gate/doctor_gate.go)).
- **Safe-by-default auto-fix + TOCTOU fencing**: MCP `agy_doctor_fix` defaults to `dryRun: true` preview; both CLI (`--plan-hash`) and MCP (`expectedPlanHash`) reject stale plans if files change between preview and apply.
- **Strict single-plugin scope isolation (`ScopeMode` + `PluginDir`)**: Auditing a single plugin directory stays isolated across CLI, MCP server, and the embedded MCP App side pane so *Rescan* and *Auto-Fix* never escalate into `~/.gemini/config`.
- **Expanded Antigravity coverage**: Supports nested plugin manifests (`.antigravity-plugin/plugin.json`, `.gemini-plugin/plugin.json`), standalone global/workspace `mcp_config.json` & `hooks.json` validation, and the `24,000`-byte rule size cap.
- **Parser & build hardening**: Strict JSONC stripping, top-level YAML frontmatter edge-case parsing, idempotent MCP command rewrites, positional-argument rejection on CLI subcommands, concurrency mutex, and reproducible `CGO_ENABLED=0 -trimpath` builds with `SHA256SUMS.txt`.

![AGY Doctor interactive side pane audit and one-click auto-fix demo](docs/demo/agy-doctor-demo.gif)

> Full 1280×720 H.264 MP4 recording: [`docs/demo/agy-doctor-demo.mp4`](docs/demo/agy-doctor-demo.mp4)

---

## Why Go for Antigravity Plugins?

Google Antigravity's own core runtime (`localharness`) is written in Go. Authoring Antigravity MCP servers and companion tools in Go brings three immediate advantages:

1. **Single Binary, Zero Runtime Dependencies**: Embeds the full self-contained SEP-1865 MCP App (`@modelcontextprotocol/ext-apps`) directly into one Go binary via `//go:embed`. End users never deal with Python `venv` or Node version conflicts.
2. **Instant Startup & Effortless Cross-Compilation**: Compiles native Windows, macOS, and Linux binaries in seconds.
3. **Clean Starter Template**: Demonstrates official `modelcontextprotocol/go-sdk`, `com.google.antigravity/ui` (`aux_pane` & `global` entrypoints), `agy plugin validate --strict`, and Google's official `google.golang.org/genai` Interactions API.

## Architecture

```mermaid
flowchart LR
    Host["Google Antigravity (App / IDE / CLI)"]
    Bin["agy-doctor Single Go Binary"]
    MCP["MCP Server (modelcontextprotocol/go-sdk)"]
    Core["Audit & Auto-Fix Engine (JSONC + Windows BOM)"]
    UI["SEP-1865 MCP App UI (go:embed single HTML)"]
    FS["Local Customizations (~/.gemini/config & .agents/)"]
    Gemini["Optional Sample: Gemini Go SDK (Interactions API)"]

    Host <-->|"Stdio JSON-RPC"| MCP
    Bin --> MCP
    Bin --> Core
    MCP --> Core
    MCP -->|"ui://agy-doctor/dashboard.html"| UI
    UI <-->|"postMessage / callServerTool / toggle-aux-pane"| Host
    Core <-->|"Audit / --fix --dry-run (skips config.json)"| FS
    Bin -.->|"scan --json pipeline"| Gemini
```

---

## Diagnostics & Safe Auto-Fix (Never Touches `config.json`)

| Check Code | What it catches | `--fix` Safe Auto-Fix |
| :--- | :--- | :---: |
| `PLUGIN_HOOKS_MISPLACED` | `hooks/hooks.json` inside a native plugin (ignored by loader; must live at root) | Yes |
| `MCP_COMMAND_UNEXPANDED_VAR` | `${PLUGIN_ROOT}` used in `mcp_config.json` `command` (only expanded in `args`/`env`/`cwd`) | Yes |
| `PLUGIN_UNKNOWN_FIELD` | Unrecognized top-level keys in `plugin.json` silently discarded by loader | Yes |
| `PLUGIN_PROMPTS_LIMIT` | More than 3 `suggestedPrompts` entries (extras ignored by UI) | Yes |
| `PLUGIN_DESCRIPTION_MISSING` / `PLUGIN_VERSION_MISSING` | Missing Marketplace-required metadata fields | Yes |
| `SKILL_FRONTMATTER_MISSING` | `SKILL.md` missing leading YAML `---` frontmatter (skipped by loader) | Yes |
| `PLUGIN_NAME_COLLISION` | Duplicate global plugin `name` causing silent drop | Manual review |
| `MCP_NAME_UNPREFIXED` / `MCP_LEGACY_SSE` | Generic MCP server keys or deprecated `/sse` endpoints | Manual review |
| **Windows UTF-8 BOM Support** | Gracefully strips `0xEF 0xBB 0xBF` written by PowerShell 5.1 / Notepad | Built-in |

---

## Quick Start

### 1. Build, Test & Strictly Validate

```powershell
# Builds embedded MCP App HTML, runs Go unit + MCP E2E tests, compiles binary, runs agy plugin validate --strict
.\scripts\build.ps1
```

### 2. CLI Audit & Safe Auto-Fix

```powershell
# Audit ~/.gemini/config
.\plugin\bin\agy-doctor.exe scan

# Audit both global config and current workspace (.agents/, GEMINI.md, AGENTS.md)
.\plugin\bin\agy-doctor.exe scan --workspace . --strict

# Audit a single plugin directory under development
.\plugin\bin\agy-doctor.exe scan --plugin .\plugin --strict

# Preview safe auto-fixes without writing any files (returns a Plan Hash)
.\plugin\bin\agy-doctor.exe fix --plugin .\your-plugin --dry-run

# Apply safe auto-fixes (optionally pin --plan-hash from dry-run to block TOCTOU drift)
.\plugin\bin\agy-doctor.exe fix --plugin .\your-plugin --plan-hash <hash>
```

### 3. Install as an Antigravity Plugin (with Side Pane MCP App)

Copy `./plugin` to `~/.gemini/config/plugins/agy-doctor` (or run `agy plugin install ./plugin` on macOS/Linux):

- Open **AGY Doctor** from the side pane **`+`** menu or left sidebar (`global` view).
- Or ask Antigravity in chat: *"Open the AGY Doctor side pane and audit my Antigravity plugins and skills"*.

### 4. Optional Gemini Go SDK Integration

See [`examples/gemini-go/main.go`](examples/gemini-go/main.go) for a standalone Go example piping `agy-doctor scan --json` into Google's official `google.golang.org/genai` **Interactions API**.

---

## Cross-Platform Releases

Download pre-built single-file binaries for Windows, macOS, and Linux from [GitHub Releases](https://github.com/Lin830326/agy-doctor/releases), or build them locally:

```powershell
# Cross-compile Windows, macOS (arm64/amd64), and Linux (amd64/arm64) binaries + SHA256SUMS.txt into dist/
.\scripts\release-matrix.ps1 -Version "0.3.0"
```

## License

Apache License 2.0 — see [LICENSE](LICENSE).
