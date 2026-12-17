# AGY Doctor — 社群發佈與演講素材包

這份文件收錄三種情境可直接使用的發佈稿：**Google AI Developers Forum（英文）**、**台灣在地社群／FB 分享（繁中）**，以及 **GDG Build with AI 講題提案**。連結已指向 `Lin830326/agy-doctor`，發佈時直接附上已經錄好的示範影片 [`docs/demo/agy-doctor-demo.mp4`](demo/agy-doctor-demo.mp4) 或動圖 [`docs/demo/agy-doctor-demo.gif`](demo/agy-doctor-demo.gif) 即可。

---

## 1. Google AI Developers Forum — Show & Tell（英文原稿）

**建議分類**：`Google Antigravity` → Show & Tell  
**標題**：`[Open Source] agy-doctor: A zero-dependency Go Antigravity Plugin + embedded MCP App side pane for auditing & auto-fixing customizations`

```markdown
Hi everyone!

Since Antigravity's own core runtime (`localharness`) is written in Go, I wanted to see how clean it feels to build a native, single-binary Antigravity Plugin + MCP App completely in **Go** — zero Python venv, zero Node runtime required for end users.

So I built and open-sourced **`agy-doctor`**, a read-only auditor + safe auto-fixer for Antigravity plugins, skills, rules, and MCP configs.

### Repo
https://github.com/Lin830326/agy-doctor

### What it does
1. **Single Go binary (`~8.7 MB`) with an embedded SEP-1865 MCP App**
   - Built with the official `github.com/modelcontextprotocol/go-sdk/mcp` (co-maintained with Google).
   - Bundles the `@modelcontextprotocol/ext-apps` UI into one self-contained HTML file and embeds it directly into the Go binary via `//go:embed`.
   - Exposes both `aux_pane` (side pane `+` menu) and `global` sidebar entrypoints (`com.google.antigravity/ui`), syncing automatically with Antigravity light/dark host themes.
2. **Catches silent customization pitfalls (strictly read-only on `config.json`)**
   - Global plugin `name` collisions (silently dropped by loader)
   - Unknown top-level keys in `plugin.json` & >3 `suggestedPrompts`
   - Misplaced `hooks/hooks.json` in native plugins (must live at plugin root `hooks.json`)
   - `${PLUGIN_ROOT}` / `${PLUGIN_DATA}` accidentally used inside `mcp_config.json` `command` (Antigravity only expands them in `args`, `env`, and `cwd`)
   - Legacy `/sse` MCP endpoints & generic unprefixed MCP server names
   - Missing YAML frontmatter in `SKILL.md`
   - Handles **Windows UTF-8 BOM** (`0xEF 0xBB 0xBF`) gracefully (a real trap on Windows PowerShell 5.1 / Notepad!)
3. **Safe `--fix` with `--dry-run` preview (CLI + Side Pane + MCP Tool)**
   - Works from terminal (`agy-doctor fix --plugin ./plugin --dry-run`), from agent tool calls (`agy_doctor_fix`), and via a one-click banner directly inside the side pane.
   - Tested end-to-end: takes a deliberately broken Windows BOM plugin from **38/100** to **100/100** and straight to `agy plugin validate --strict` passing cleanly.

### Architecture
```mermaid
flowchart LR
    A["Antigravity App / CLI"] <-->|"MCP Stdio + SEP-1865"| B["agy-doctor Single Go Binary"]
    B --> C["internal/doctor (JSONC + BOM Scanner & Fixer)"]
    B --> D["internal/ui (go:embed MCP App HTML)"]
    D <-->|"postMessage / callServerTool / toggle-aux-pane"| A
    C -.->|"Read-only audit, skips config.json"| E["~/.gemini/config & .agents/"]
```

### Looking for feedback!
- What other subtle Antigravity plugin/skill/hook pitfalls should `agy-doctor` check or auto-fix?
- Are other Go developers interested in using this layout as a starter template for single-binary Go Antigravity Plugins + MCP Apps?

Happy to take PRs and ideas!
```

---

## 2. 繁體中文社群分享文（FB 技術日常 / Medium / 開發者社團）

**標題**：用純 Go 幫 Google Antigravity 寫了一個單檔零依賴的健檢外掛 + 互動側邊欄（`agy-doctor`）

> 這陣子在研究 Google Antigravity（AGY）生態，本來想說官方 SDK 第一版是 Python，結果一扒底層才發現——原來 AGY 自己骨子裡跑的 `localharness` 引擎根本就是 **Go** 寫的！
>
> 既然底層是 Go，MCP 又完全不限語言，那不如乾脆直接走 Go 路線。我用 Google 一起維護的官方 `modelcontextprotocol/go-sdk`，搭配 Go 的 `//go:embed`，把整個 **CLI 工具 + MCP Server + SEP-1865 互動側邊欄 UI** 全部打包進同一支 8.7 MB 的單檔執行檔，取名叫 **`agy-doctor`**。
>
> 為什麼要寫這個？因為自己平常在寫 Skill、Plugin 跟 MCP 時，踩過太多「不會報錯但就是沒生效」的靜默雷：
> - 兩個外掛不小心取同名，其中一個直接被靜默丟掉
> - `hooks.json` 放進 `hooks/` 子目錄結果根本沒跑
> - 在 `mcp_config.json` 的 `command` 裡寫了 `${PLUGIN_ROOT}`，結果官方其實只在 `args`、`env`、`cwd` 展開
> - 在 Windows PowerShell 存 JSON 檔偷塞了 UTF-8 BOM，害 Go 自己當場解析爆掉（寫完測試立刻自己踩到，這就是人生吧哈哈）
>
> 現在 `agy-doctor` 除了能開側邊欄看健康分數、直接點路徑開檔，還加上了安全可預覽的 **`--fix --dry-run`** 自動修復模式，實測把一個塞滿 7 個雷的壞外掛一鍵修到 `agy plugin validate --strict` 亮綠燈。
>
> 專案已經用 Apache-2.0 開源（還附了一支串官方 Gemini Go SDK `Interactions API` 的小範例），如果你也在玩 AGY 或想用 Go 寫自己的第一個 Antigravity Plugin，歡迎直接拿去 Fork 或丟 Issue 一起把生態養大：
> 👉 `https://github.com/Lin830326/agy-doctor`

---

## 3. GDG Taiwan / Build with AI 閃電講與工作坊提案（可直接複製投遞）

- **講題名稱**：用純 Go 打造單檔零依賴的 Google Antigravity Plugin 與互動式 MCP App（含 Windows 實戰踩坑記）
- **建議形式**：15 分鐘 Lightning Talk，或 60～90 分鐘 Hands-on Workshop
- **目標聽眾**：對 AI Agent 擴充開發、MCP、Go 或 Google Antigravity 生態有興趣的開發者
- **分享大綱**：
  1. **拆解 Antigravity 擴充架構（3 分鐘）**：為什麼 AGY 底層用 Go (`localharness`)，以及 Plugin 如何把 Skills、Rules、Hooks、MCP 綁成單一交付單位。
  2. **單檔奇蹟：`modelcontextprotocol/go-sdk` × `//go:embed`（5 分鐘）**：如何把 `@modelcontextprotocol/ext-apps` 單檔前端直接封進 Go 執行檔，在 AGY 側邊欄跑出原生深淺色互動介面，完全告別使用者環境依賴地獄。
  3. **Live Demo：`agy-doctor` 一鍵健檢與 `--fix` 自動修復（5 分鐘）**：現場把一個充滿隱性錯誤的外掛一鍵修到通過 `agy plugin validate --strict`。
  4. **實戰踩坑與開源貢獻心法（2 分鐘）**：分享在 Windows 開發中實際抓到的 `UTF-8 BOM`、`${PLUGIN_ROOT}` 展開邊界與 `agy plugin install` 檔案鎖定現象，鼓勵大家從解決自己的痛點開始參與 Google 生態開源。
