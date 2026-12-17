---
name: agy-doctor
description: >-
  Audit and diagnose local Google Antigravity customizations (plugins, skills,
  rules, hooks, and MCP configs) using the zero-dependency Go MCP server and
  interactive MCP App side pane. Activate when the user asks to check plugin
  health, debug why a skill/plugin did not load, inspect customization
  collisions, or validate a plugin directory before publishing.
---

# AGY Doctor Skill

Use the bundled `agy-doctor-core` MCP server to perform fast, read-only health audits of Antigravity environments without ever touching `config.json`.

## When to use which tool

1. **Full environment audit & interactive dashboard (`agy_doctor_dashboard`)**
   - Call with `{}` to audit `~/.gemini/config/`, or pass `workspaceDir` to also inspect workspace `.agents/`, `GEMINI.md`, and `AGENTS.md`.
   - Opens the interactive **AGY Doctor** MCP App side pane so the user can filter findings, inspect files directly, and trigger follow-up fixes.

2. **Pre-publish single plugin audit (`agy_doctor_scan_plugin`)**
   - Pass `pluginDir` (for example `./plugin`) to check a plugin repository under development for:
     - Invalid JSONC or unknown top-level keys in `plugin.json`
     - Missing or invalid relative `logo` paths
     - Misplaced `hooks/hooks.json` (must be at plugin root `hooks.json`)
     - Unexpanded `${PLUGIN_ROOT}` / `${PLUGIN_DATA}` inside `mcp_config.json` `command`
     - Generic unprefixed MCP server names or deprecated `/sse` endpoints
     - Missing YAML frontmatter in `SKILL.md`

3. **Safe auto-fix (`agy_doctor_fix`)**
   - Always preview first with `dryRun: true` when modifying a user's workspace or plugin, then call with `dryRun: false` once confirmed.
   - Safely fixes unambiguous issues (`PLUGIN_HOOKS_MISPLACED`, `PLUGIN_UNKNOWN_FIELD`, `PLUGIN_PROMPTS_LIMIT`, `PLUGIN_DESCRIPTION_MISSING`, `MCP_COMMAND_UNEXPANDED_VAR`, `SKILL_FRONTMATTER_MISSING`) while skipping human-judgment findings and never touching `config.json`.

## Follow-up workflow

- Always pair structural checks with `agy plugin validate --strict <path>` before publishing a plugin to GitHub or submitting to the Antigravity Marketplace.
- When fixing any finding reported by AGY Doctor, explain the root cause briefly and re-run the scan to confirm the health score returns to 100.
