<div align="center">

<h1>AGY Doctor (<code>agy-doctor</code>)</h1>

<p><b>Zero-dependency single-binary Go diagnostic toolkit, CLI, and embedded SEP-1865 MCP App side pane for auditing and safely auto-fixing Google Antigravity customizations.</b></p>

<p>
  <a href="#quick-start"><b>Quick Start</b></a> ·
  <a href="#diagnostics--safe-auto-fix-never-touches-configjson"><b>Checks &amp; Auto-Fix</b></a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#state-loop--a-lang-%CF%89-ecosystem">Ecosystem</a> ·
  <a href="llms.txt"><code>llms.txt</code></a> ·
  <b>English</b> ·
  <a href="README.zh-TW.md">繁體中文</a>
</p>

<p>
  <a href="https://github.com/Lin830326/agy-doctor/actions/workflows/ci.yml"><img src="https://github.com/Lin830326/agy-doctor/actions/workflows/ci.yml/badge.svg" alt="CI"/></a>
  <a href="https://github.com/Lin830326/agy-doctor/releases/latest"><img src="https://img.shields.io/github/v/release/Lin830326/agy-doctor?color=0b7285" alt="Latest Release"/></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-0%20runtime%20deps-00ADD8?logo=go&logoColor=white" alt="Go 0 runtime deps"/></a>
  <a href="specs/doctor_gate.alang"><img src="https://img.shields.io/badge/Mutation%20Gate-A--Lang%20Z3-118d4f" alt="Z3 Gate"/></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-blue" alt="License Apache-2.0"/></a>
  <a href="https://github.com/Lin830326/state-loop"><img src="https://img.shields.io/badge/Ecosystem-State--Loop%20%C3%97%20A--Lang%20%CE%A9-118d4f" alt="State-Loop Ecosystem"/></a>
</p>

</div>

> Built with Go, the official [`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk) (co-maintained with Google), and `//go:embed`.

**Give this to your coding agent** (builds/runs `agy-doctor` in a dry-run first, never touching `config.json`):

```text
Clone https://github.com/Lin830326/agy-doctor, run `go test ./...` and `go build -o agy-doctor ./cmd/agy-doctor`, then run `./agy-doctor scan --workspace . --strict` and `./agy-doctor fix --plugin ./plugin --dry-run` to preview findings with a TOCTOU planHash.
```

![AGY Doctor interactive side pane audit and one-click auto-fix demo](docs/demo/agy-doctor-demo.gif)

> Full 1280×720 H.264 MP4 recording: [`docs/demo/agy-doctor-demo.mp4`](docs/demo/agy-doctor-demo.mp4)

### What's New in v0.3.0
- **Hardened `config.json` & filesystem boundaries**: Enforces root confinement with Go's `os.OpenRoot`, `os.SameFile` inode checks (blocks symlink/hardlink aliasing to `config.json`), atomic temp+sync+retry writes, and compile-time Z3-verified read/write & scoring gates ([`specs/doctor_gate.alang`](specs/doctor_gate.alang) → zero-dependency [`internal/gate`](internal/gate/doctor_gate.go)).
- **Safe-by-default auto-fix + TOCTOU fencing**: MCP `agy_doctor_fix` defaults to `dryRun: true` preview; both CLI (`--plan-hash`) and MCP (`expectedPlanHash`) reject stale plans if files change between preview and apply.
- **Strict single-plugin scope isolation (`ScopeMode` + `PluginDir`)**: Auditing a single plugin directory stays isolated across CLI, MCP server, and the embedded MCP App side pane so *Rescan* and *Auto-Fix* never escalate into `~/.gemini/config`.
- **Expanded Antigravity coverage**: Supports nested plugin manifests (`.antigravity-plugin/plugin.json`, `.gemini-plugin/plugin.json`), standalone global/workspace `mcp_config.json` & `hooks.json` validation, and the `24,000`-byte rule size cap.
- **Parser & build hardening**: Strict JSONC stripping, top-level YAML frontmatter edge-case parsing, idempotent MCP command rewrites, positional-argument rejection on CLI subcommands, concurrency mutex, and reproducible `CGO_ENABLED=0 -trimpath` builds with `SHA256SUMS.txt`.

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

## State-Loop × A-Lang Ω Ecosystem

`agy-doctor` is part of the local-first, deterministic AI engineering & governance suite led by **[`State-Loop`](https://github.com/Lin830326/state-loop)**:

| Project | Role | Stack |
| :--- | :--- | :--- |
| **[`State-Loop`](https://github.com/Lin830326/state-loop)** *(Flagship)* | `State over Action` + `Dual-Loop` execution & governance kernel (CaMeL taint masking `41.7% -> 0.0%` ASR, `0.07s` / `0-token` replay, `1s` SQLite rollback, `npx state-loop`) | Node >= 24 (0 npm deps) · 12 MCP tools |
| **[`A-Lang Ω` (`alang`)](https://github.com/Lin830326/alang)** *(Language Core)* | Z3-verified policy, `.alang-cas` Merkle memory & A2A contract language emitting zero-dep WASM / TS / Py / Go / Rust 2021 (used by `agy-doctor` `specs/doctor_gate.alang`) | Go (0 deps) · 13 MCP tools |
| **`agy-doctor`** *(This repo)* | Single-binary Google Antigravity plugin, CLI & embedded MCP App side pane with Z3 mutation gates and TOCTOU `--plan-hash` fencing | Go (0 runtime deps) · MCP App |
| **[`a2a-alang-contract`](https://github.com/Lin830326/a2a-alang-contract)** | A2A v1.0 Extension on `a2aproject/a2a-go/v2` for secret-redacted Z3 negotiation & pure-Go Farkas refutation | Go 1.26+ · A2A v1.0 JSON-RPC |
| **[`Phycord`](https://github.com/Lin830326/phycord)** | Zero-trust multi-window guardrails, Ed25519 capability tokens, sparse stage memory & biomimetic spatial navigation | Go (0 deps) · 15 MCP tools |
| **[`Gemcast`](https://github.com/Lin830326/gemcast)** | Isolated local Chrome CDP Gemini Web worker with fail-closed DLP secret scanning and A-Lang Z3 guardrails *(formerly `gemini-cdp-chrome-mcp`)* | Node >= 24 (0 npm deps) · MCP |
| **[`ui-geometry-audit`](https://github.com/Lin830326/ui-geometry-audit)** | Screenshot-free Chrome/Edge CDP DOM geometry, floating-menu clipping & adversarial UI auditor | Node >= 24 (0 npm deps) · MCP |
| **[`architect-skill`](https://github.com/Lin830326/architect-skill)** | Practitioner-persona `/architect` engineering skill with Execute-Before-Deliver verification | Markdown / `SKILL.md` |
| **[`eng-toolkit`](https://github.com/Lin830326/eng-toolkit)** | Deterministic unit-checked engineering MCP gateway across 20 domains with SHA-256 provenance | Python >= 3.12 · MCP |
| **[`tactile-html-editor`](https://github.com/Lin830326/tactile-html-editor)** | Single-file offline visual HTML editor & workbook-linked KPI binder | Single HTML · 0 deps |

## License

Apache License 2.0 — see [LICENSE](LICENSE).
