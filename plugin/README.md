# AGY Doctor Plugin (Go)

Zero-dependency, single-binary **Antigravity Plugin + MCP App** built with Go and the official `github.com/modelcontextprotocol/go-sdk`.

- **Side Pane & Global View**: Open **AGY Doctor** from the `+` menu or left sidebar to inspect global and workspace Plugins, Skills, and Rules.
- **Read-Only Safety**: Strictly skips `config.json` and only inspects customization manifests and markdown files.
- **CLI Mode**: Run `bin/agy-doctor scan --workspace . --strict` directly in local terminals or CI pipelines.
