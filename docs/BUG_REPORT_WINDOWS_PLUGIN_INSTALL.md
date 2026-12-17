# Upstream Bug Report Draft (`google-antigravity/antigravity-cli` / Google AI Developers Forum)

> 說明：這份報告是根據我們在 Windows 本機 100% 連續重現兩次的真實錯誤整理而成。  
> 可直接貼到 `https://github.com/google-antigravity/antigravity-cli/issues/new` 或 **Google AI Developers Forum (Antigravity 區)**。

---

**Title**: `[Windows] agy plugin install <local-dir> fails deterministically with os.Rename "Access is denied" when plugin bundles an .exe binary`

```markdown
### Summary
On Windows, running `agy plugin install .\plugin` for a local plugin directory that contains a compiled `.exe` binary fails deterministically during the final staging rename with `Access is denied`.

### Environment
- **OS**: Windows (amd64), Windows PowerShell 5.1
- **Antigravity CLI (`agy --version`)**: `1.5.26`
- **Antigravity Desktop App**: Running concurrently (Language Server active)

### Steps to Reproduce
1. Create a valid native Antigravity plugin folder (e.g., `./plugin`) containing `plugin.json`, `mcp_config.json`, and a compiled binary at `plugin/bin/my-server.exe`.
2. Verify it passes strict validation cleanly:
   ```powershell
   agy plugin validate --strict .\plugin
   # ✔ Validation passed
   ```
3. Attempt to install the local plugin via CLI while Antigravity is running:
   ```powershell
   agy plugin install .\plugin
   ```

### Actual Behavior
Fails consistently on every attempt (tested twice in a row with different staging suffixes):
```text
Error: failed to copy plugin: installing the plugin to C:\Users\USER\.gemini\config\plugins\agy-doctor: rename C:/Users/USER/.gemini/config/plugins/.install-756373551/plugin C:/Users/USER/.gemini/config/plugins/agy-doctor: Access is denied.
```
Second run:
```text
Error: failed to copy plugin: installing the plugin to C:\Users\USER\.gemini\config\plugins\agy-doctor: rename C:/Users/USER/.gemini/config/plugins/.install-3450264121/plugin C:/Users/USER/.gemini/config/plugins/agy-doctor: Access is denied.
```
Note that `C:\Users\USER\.gemini\config\plugins` is writable (the staging directory `.install-*` was created and cleaned up successfully, and directly copying the folder to `C:\Users\USER\.gemini\config\plugins\agy-doctor` works immediately and is picked up by `agy plugin list` and the Language Server).

### Suspected Root Cause
On Windows, `os.Rename(srcDir, dstDir)` fails immediately with `ERROR_ACCESS_DENIED` if *any* process holds an open handle inside `srcDir`. Two concurrent things happen right after copying a fresh `.exe` into `~/.gemini/config/plugins/.install-<rand>/plugin`:
1. The running Antigravity Language Server watches `~/.gemini/config/plugins/` (so staging inside `plugins/` itself immediately triggers directory inspection on `.install-*`).
2. Windows Defender real-time protection briefly scans newly written `.exe` binaries in that staging directory.

### Suggested Fix (Go)
1. **Stage outside the watched `plugins/` directory** (or ignore `.*` staging directories in the file watcher if not already ignored — e.g., stage in a sibling `~/.gemini/config/.staging/` directory on the same volume so rename stays atomic).
2. **Add a short bounded retry/backoff loop around `os.Rename` on Windows** (e.g., 5–8 retries with 50–150ms backoff when `errors.Is(err, os.ErrPermission)` / `ERROR_ACCESS_DENIED` / `ERROR_SHARING_VIOLATION`), which is standard practice in Go CLI tools on Windows (like `go` toolchain itself in `internal/robustio`) to ride out transient Defender / indexer locks.

### Workaround
Copying the validated plugin folder directly into `%USERPROFILE%\.gemini\config\plugins\<plugin-name>` works reliably and is immediately discovered by both `agy plugin list` and the Antigravity Language Server.

Happy to test a canary build on Windows or submit a PR if the CLI installer source is open for contributions!
```
