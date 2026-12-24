<div align="center">

<h1>AGY Doctor (<code>agy-doctor</code>)</h1>

<p><b>純 Go 打造的單檔零依賴 Google Antigravity Plugin、CLI 與內嵌 SEP-1865 MCP App 互動側邊欄，用於安全稽核與修復本地外掛設定。</b></p>

<p>
  <a href="#快速開始"><b>快速開始</b></a> ·
  <a href="#核心診斷與安全修復絕不碰觸-configjson"><b>診斷與修復項目</b></a> ·
  <a href="#state-loop--a-lang-%CF%89-生態系"><b>生態系</b></a> ·
  <a href="llms.txt"><code>llms.txt</code></a> ·
  <a href="README.md">English</a> ·
  <b>繁體中文</b>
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

> 使用 Google 共同維護的官方 [`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk) 與 `//go:embed` 實作。

**把這段指令直接貼給你的 Coding Agent**（先走 `--dry-run` 預覽，絕不碰觸 `config.json`）：

```text
Clone https://github.com/Lin830326/agy-doctor, run `go test ./...` and `go build -o agy-doctor ./cmd/agy-doctor`, then run `./agy-doctor scan --workspace . --strict` and `./agy-doctor fix --plugin ./plugin --dry-run` to preview findings with a TOCTOU planHash.
```

![AGY Doctor 互動側邊欄掃描與一鍵自動修復實錄](docs/demo/agy-doctor-demo.gif)

> 完整 1280×720 H.264 MP4 影片版：[`docs/demo/agy-doctor-demo.mp4`](docs/demo/agy-doctor-demo.mp4)

### v0.3.0 安全與核心升級重點
- **`config.json` 雙重邊界防護與 Z3 形式閘門**：以 Go `os.OpenRoot`、`os.SameFile` inode 比對（封鎖 symlink／hardlink 繞道讀寫 `config.json`）、原子化 temp+sync+retry 寫入，搭配編譯期 Z3 驗證之 [`specs/doctor_gate.alang`](specs/doctor_gate.alang)（編譯為零依賴 [`internal/gate`](internal/gate/doctor_gate.go)）守門。
- **預設預覽（Dry-Run）＋ `planHash` 防 TOCTOU 漂移**：MCP `agy_doctor_fix` 預設 `dryRun: true`，CLI（`--plan-hash`）與 MCP（`expectedPlanHash`）在預覽與寫入之間若檔案變動即自動攔截。
- **單一外掛嚴格範圍隔離（`ScopeMode` + `PluginDir`）**：從 CLI、MCP Server 到側邊欄 UI 全鏈鎖定單一外掛模式，點擊 *Rescan* 或 *Auto-Fix* 絕不會意外擴權改動全域 `~/.gemini/config`。
- **完整支援 Antigravity 巢狀與獨立設定**：新增 `.antigravity-plugin/plugin.json`、`.gemini-plugin/plugin.json`、全域／工作區獨立 `mcp_config.json` 與 `hooks.json` 檢核，以及 `24,000` 位元組規則檔上限檢查。
- **解析器與可重現建置強化**：嚴格 JSONC 去註解、YAML Frontmatter 邊界修正、冪等 MCP 指令改寫、CLI 非預期位置參數攔截、併發鎖，以及 `CGO_ENABLED=0 -trimpath`＋`SHA256SUMS.txt` 可重現打包。

## 為什麼用 Go 寫 Antigravity Plugin？

Google Antigravity 底層核心引擎（`localharness`）本身就是 Go 編譯的原生執行檔。用 Go 開發 Antigravity 外掛與 MCP Server 有三個立即有感的優勢：

1. **單檔零依賴**：透過 `//go:embed` 把完整的 SEP-1865 MCP App 單檔前端直接封進同一支 Go 執行檔，使用者安裝後免碰 Python `venv` 或 Node 版本衝突。
2. **毫秒級啟動與跨平台編譯**：一支腳本就能產出 Windows / macOS / Linux 原生執行檔。
3. **可直接當作 Go × AGY 開源範本**：完整示範 `modelcontextprotocol/go-sdk`、`com.google.antigravity/ui`（`aux_pane` / `global` 入口）、`agy plugin validate --strict` 與 `google.golang.org/genai` Interactions API。

## 核心診斷與安全修復（絕不碰觸 `config.json`）

- **外掛名稱全域碰撞 (`PLUGIN_NAME_COLLISION`)**：揪出兩個外掛宣告相同 `name` 導致其中一個被靜默略過的隱性雷。
- **`plugin.json` JSONC、Windows UTF-8 BOM 與未知欄位檢查**：支援自動移除未知頂層欄位、補齊 `version` / `description`、精簡超過 3 筆的 `suggestedPrompts`。
- **`hooks.json` 位置檢查 (`PLUGIN_HOOKS_MISPLACED`)**：自動將誤放於 `hooks/hooks.json` 的設定移回外掛根目錄。
- **MCP 設定健檢 (`MCP_COMMAND_UNEXPANDED_VAR`, `MCP_NAME_UNPREFIXED`, `MCP_LEGACY_SSE`)**：自動修正把 `${PLUGIN_ROOT}` 寫進 `command` 的問題（改為 `cwd: "${PLUGIN_ROOT}"` + 相對路徑）。
- **Skill Frontmatter 檢查 (`SKILL_FRONTMATTER_MISSING`)**：自動補齊缺少的 YAML Frontmatter。

## 快速開始

```powershell
# 一鍵建置、測試並跑官方 agy plugin validate --strict
.\scripts\build.ps1

# CLI 掃描與安全自動修復（可搭配 --plan-hash 防止預覽後檔案漂移）
.\plugin\bin\agy-doctor.exe scan --workspace . --strict
.\plugin\bin\agy-doctor.exe fix --plugin .\your-plugin --dry-run
.\plugin\bin\agy-doctor.exe fix --plugin .\your-plugin --plan-hash <hash>

# 五平台交叉編譯（Windows / macOS / Linux + SHA256SUMS.txt）
.\scripts\release-matrix.ps1 -Version "0.3.0"
```

也可以直接前往 [GitHub Releases](https://github.com/Lin830326/agy-doctor/releases) 下載已編譯好的各平台單檔執行檔。

## State-Loop × A-Lang Ω 生態系

`agy-doctor` 屬於以 **[`State-Loop`](https://github.com/Lin830326/state-loop)** 為核心的本地優先、確定性 AI 工程與治理工具鏈：

| 專案 | 定位 | 技術棧 |
| :--- | :--- | :--- |
| **[`State-Loop`](https://github.com/Lin830326/state-loop)** *(旗艦主角)* | `State over Action` + `Dual-Loop` 交易執行與治理核心（CaMeL 污點遮罩 `41.7% -> 0.0%` ASR、`0.07s` / `0-token` 重播、`1s` SQLite 回滾、`npx state-loop`） | Node >= 24 (0 npm 依賴) · 12 MCP 工具 |
| **[`A-Lang Ω` (`alang`)](https://github.com/Lin830326/alang)** *(語言核心)* | Z3 形式驗證策略、`.alang-cas` Merkle 記憶與 A2A 契約語言，編譯為零依賴 WASM / TS / Py / Go / Rust 2021（驅動 `agy-doctor` 的 `specs/doctor_gate.alang`） | Go (0 依賴) · 13 MCP 工具 |
| **`agy-doctor`** *(本倉庫)* | 單檔 Google Antigravity Plugin、CLI 與內嵌 MCP App 側邊欄，內建 Z3 寫入閘門與 TOCTOU `--plan-hash` 防漂移 | Go (0 執行期依賴) · MCP App |
| **[`a2a-alang-contract`](https://github.com/Lin830326/a2a-alang-contract)** | 基於 `a2aproject/a2a-go/v2` 的 A2A v1.0 擴充協定，支援去機密化 Z3 談判與純 Go Farkas 反證 | Go 1.26+ · A2A v1.0 JSON-RPC |
| **[`Phycord`](https://github.com/Lin830326/phycord)** | 零信任多視窗防護網、Ed25519 能力憑證、分階段稀疏記憶與仿生空間導航 | Go (0 依賴) · 15 MCP 工具 |
| **[`Gemcast`](https://github.com/Lin830326/gemcast)** | 隔離本機 Chrome CDP Gemini Web 協作橋接器，內建 Fail-Closed DLP 掃描與 A-Lang Z3 閘門*（原名 `gemini-cdp-chrome-mcp`）* | Node >= 24 (0 npm 依賴) · MCP |
| **[`ui-geometry-audit`](https://github.com/Lin830326/ui-geometry-audit)** | 免截圖 Chrome/Edge CDP DOM 幾何、浮層裁切與對抗式 UI 稽核器 | Node >= 24 (0 npm 依賴) · MCP |
| **[`architect-skill`](https://github.com/Lin830326/architect-skill)** | 經實測驗證的 `/architect` 工程師人格技能，含交付前實跑驗證機制 | Markdown / `SKILL.md` |
| **[`eng-toolkit`](https://github.com/Lin830326/eng-toolkit)** | 涵蓋 20 個領域、強制單位檢查與 SHA-256 溯源的確定性工程 MCP 閘道 | Python >= 3.12 · MCP |
| **[`tactile-html-editor`](https://github.com/Lin830326/tactile-html-editor)** | 單檔離線視覺化 HTML 編輯器與試算表連動 KPI 溯源工具 | 單一 HTML · 0 依賴 |

## License

Apache License 2.0
