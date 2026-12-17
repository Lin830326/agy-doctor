# AGY Doctor Guidelines

- Treat `~/.gemini/config/config.json` as strictly off-limits when diagnosing Antigravity environments; rely on `agy-doctor-core` tools and `agy plugin validate --strict`.
- When authoring or fixing an Antigravity plugin, ensure `plugin.json` uses only documented top-level keys, `hooks.json` lives at the plugin root, and MCP server keys are prefixed with the plugin name.
