package doctor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"agy-doctor/internal/gate"
)

// ErrPlanHashMismatch 表示在 Dry-Run 預覽與實際套用之間，目標檔案狀態已發生變更（TOCTOU 防護）。
var ErrPlanHashMismatch = errors.New("plan hash mismatch: files changed since preview")

// fixMu 序列化同程序內的所有自動修復作業，防止 MCP App 並行工具呼叫造成檔案覆寫競態。
var fixMu sync.Mutex

// FixOptions 控制自動修復行為。
type FixOptions struct {
	// DryRun 為 true 時只計算並回報預計動作，不實際寫入或搬移任何檔案。
	DryRun bool `json:"dryRun,omitempty"`
	// ExpectedPlanHash 選填：於 DryRun=false 時比對預覽階段產出的 PlanHash，防範 TOCTOU 漂移。
	ExpectedPlanHash string `json:"expectedPlanHash,omitempty"`
	// PluginDir 若指定，只對該單一外掛資料夾掃描與修復。
	PluginDir string `json:"pluginDir,omitempty"`
	// ScanOptions 用於全域／工作區掃描範圍（當 PluginDir 為空時生效）。
	ScanOptions
}

// FixAction 記錄單一修復動作的執行結果。
type FixAction struct {
	Code        string `json:"code"`
	Path        string `json:"path"`
	Description string `json:"description"`
	Status      string `json:"status"` // "applied", "dry_run", "skipped", "failed"
	Reason      string `json:"reason,omitempty"`
}

// FixResult 彙整修復前後的分數變化、所有動作與最新診斷報告。
type FixResult struct {
	DryRun      bool        `json:"dryRun"`
	PlanHash    string      `json:"planHash,omitempty"`
	BeforeScore int         `json:"beforeScore"`
	AfterScore  int         `json:"afterScore"`
	Applied     []FixAction `json:"applied"`
	Skipped     []FixAction `json:"skipped"`
	Failed      []FixAction `json:"failed"`
	AfterReport *Report     `json:"afterReport"`
}

// autoFixableCodes 列出支援安全自動修復的診斷代碼。
var autoFixableCodes = map[string]bool{
	"PLUGIN_HOOKS_MISPLACED":     true,
	"PLUGIN_UNKNOWN_FIELD":       true,
	"PLUGIN_PROMPTS_LIMIT":       true,
	"PLUGIN_DESCRIPTION_MISSING": true,
	"PLUGIN_VERSION_MISSING":     true,
	"MCP_COMMAND_UNEXPANDED_VAR": true,
	"SKILL_FRONTMATTER_MISSING":  true,
}

// IsAutoFixable 回傳指定 Finding 代碼是否可被自動修復引擎安全處理。
func IsAutoFixable(code string) bool {
	return autoFixableCodes[code]
}

// Fix 執行掃描並針對所有支援安全修復的 Finding 進行修正（或 DryRun 預覽）。
// 安全邊界：經由 A-Lang Z3 FixMutationGate + os.SameFile + 原子寫入保護，絕不讀取或修改 config.json。
func Fix(opts FixOptions) (*FixResult, error) {
	return FixContext(context.Background(), opts)
}

// FixContext 支援取消訊號與併發互斥的自動修復入口。
func FixContext(ctx context.Context, opts FixOptions) (*FixResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	fixMu.Lock()
	defer fixMu.Unlock()

	before, err := runScopedScan(ctx, opts)
	if err != nil {
		return nil, err
	}

	authorizedRoots := collectAuthorizedRoots(before)
	guard := newConfigGuard(before.GlobalConfigDir, before.WorkspaceDir)
	planHash := computePlanHash(before, authorizedRoots, guard)

	// TOCTOU 檢核：若呼叫端攜帶預覽 PlanHash，須與當前檔案雜湊完全一致才允許寫入
	planHashMatched := true
	if !opts.DryRun && strings.TrimSpace(opts.ExpectedPlanHash) != "" {
		planHashMatched = strings.EqualFold(strings.TrimSpace(opts.ExpectedPlanHash), planHash)
		if !planHashMatched {
			gateRes := gate.CheckFixMutationGate(gate.FixMutationGateInput{
				IsConfigJson:       false,
				IsSymlink:          false,
				SameInodeAsConfig:  false,
				WithinRootBoundary: true,
				FileSizeBytes:      0,
				MaxFileBytes:       maxManifestBytes,
				DryRun:             false,
				ExplicitApply:      true,
				PlanHashMatched:    false,
			})
			return nil, fmt.Errorf("%w (%s): expected %s, current %s",
				ErrPlanHashMismatch, strings.Join(gateRes.Errors, ","), opts.ExpectedPlanHash, planHash)
		}
	}

	res := &FixResult{
		DryRun:      opts.DryRun,
		PlanHash:    planHash,
		BeforeScore: before.Summary.HealthScore,
		AfterScore:  before.Summary.HealthScore,
		Applied:     []FixAction{},
		Skipped:     []FixAction{},
		Failed:      []FixAction{},
		AfterReport: before,
	}

	// 針對同一檔案的多次 plugin.json / mcp_config.json 修復做去重，避免重複寫入
	fixedManifest := make(map[string]bool)
	fixedMCP := make(map[string]bool)

	for _, f := range before.Findings {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		// 安全前置保險：檔名或 symlink 指向 config.json 一律跳過
		if f.Path != "" && isConfigJSONPath(f.Path) {
			res.Skipped = append(res.Skipped, FixAction{
				Code:        f.Code,
				Path:        f.Path,
				Description: "Skipped protected config file",
				Status:      "skipped",
				Reason:      "Security boundary forbids modifying config.json",
			})
			continue
		}

		rootDir, ok := resolveAuthorizedRoot(f.Path, authorizedRoots)

		switch f.Code {
		case "PLUGIN_HOOKS_MISPLACED":
			if !ok {
				appendAction(res, outOfRootFailedAction(f.Code, f.Path))
				continue
			}
			act := fixMisplacedHooks(rootDir, f.Path, opts.DryRun, guard, planHashMatched)
			appendAction(res, act)

		case "PLUGIN_UNKNOWN_FIELD", "PLUGIN_PROMPTS_LIMIT", "PLUGIN_DESCRIPTION_MISSING", "PLUGIN_VERSION_MISSING":
			if fixedManifest[f.Path] {
				continue
			}
			fixedManifest[f.Path] = true
			if !ok {
				appendAction(res, outOfRootFailedAction(f.Code, f.Path))
				continue
			}
			actions := fixPluginManifest(rootDir, f.Path, opts.DryRun, guard, planHashMatched)
			for _, act := range actions {
				appendAction(res, act)
			}

		case "MCP_COMMAND_UNEXPANDED_VAR":
			if fixedMCP[f.Path] {
				continue
			}
			fixedMCP[f.Path] = true
			if !ok {
				appendAction(res, outOfRootFailedAction(f.Code, f.Path))
				continue
			}
			actions := fixMCPConfig(rootDir, f.Path, opts.DryRun, guard, planHashMatched)
			for _, act := range actions {
				appendAction(res, act)
			}

		case "SKILL_FRONTMATTER_MISSING":
			if !ok {
				appendAction(res, outOfRootFailedAction(f.Code, f.Path))
				continue
			}
			act := fixSkillFrontmatter(rootDir, f.Path, opts.DryRun, guard, planHashMatched)
			appendAction(res, act)

		default:
			// 需要人工決策的問題（例如名稱碰撞、缺檔、舊版 SSE、安全攔截）一律安全略過
			res.Skipped = append(res.Skipped, FixAction{
				Code:        f.Code,
				Path:        f.Path,
				Description: f.Title,
				Status:      "skipped",
				Reason:      "Requires manual review (no unsafe guesses)",
			})
		}
	}

	if !opts.DryRun && len(res.Applied) > 0 {
		after, err := runScopedScan(ctx, opts)
		if err != nil {
			return nil, err
		}
		res.AfterReport = after
		res.AfterScore = after.Summary.HealthScore
		res.PlanHash = computePlanHash(after, collectAuthorizedRoots(after), guard)
	}

	return res, nil
}

func runScopedScan(ctx context.Context, opts FixOptions) (*Report, error) {
	if strings.TrimSpace(opts.PluginDir) != "" {
		return ScanPluginPathContext(ctx, opts.PluginDir)
	}
	return ScanContext(ctx, opts.ScanOptions)
}

func collectAuthorizedRoots(r *Report) []string {
	var roots []string
	if r == nil {
		return roots
	}
	if r.ScopeMode == ScopeModePlugin && r.PluginDir != "" {
		return []string{r.PluginDir}
	}
	if r.WorkspaceDir != "" {
		roots = append(roots, r.WorkspaceDir)
	}
	if r.GlobalConfigDir != "" {
		roots = append(roots, r.GlobalConfigDir)
	}
	return roots
}

func resolveAuthorizedRoot(targetPath string, roots []string) (string, bool) {
	if strings.TrimSpace(targetPath) == "" {
		return "", false
	}
	// 優先選擇最長前綴（最具體）的授權根目錄
	bestRoot := ""
	for _, r := range roots {
		if _, ok := isWithinRoot(r, targetPath); ok {
			if len(r) > len(bestRoot) {
				bestRoot = r
			}
		}
	}
	return bestRoot, bestRoot != ""
}

func outOfRootFailedAction(code, p string) FixAction {
	return FixAction{
		Code:        code,
		Path:        p,
		Description: "Refused write outside authorized root",
		Status:      "failed",
		Reason:      "E_PATH_ESCAPES_ROOT: target path is outside the authorized scan root",
	}
}

func computePlanHash(r *Report, roots []string, guard *configGuard) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "mode=%s|plugin=%s|ws=%s|global=%s\n", r.ScopeMode, r.PluginDir, r.WorkspaceDir, r.GlobalConfigDir)
	for _, f := range r.Findings {
		if !IsAutoFixable(f.Code) {
			continue
		}
		fileDigest := "missing"
		if rootDir, ok := resolveAuthorizedRoot(f.Path, roots); ok {
			if raw, err := safeReadFileInRoot(rootDir, f.Path, maxSkillBytes, guard); err == nil {
				sum := sha256.Sum256(raw)
				fileDigest = hex.EncodeToString(sum[:])
			}
		}
		_, _ = fmt.Fprintf(h, "%s|%s|%s\n", f.Code, canonicalPathKey(f.Path), fileDigest)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func appendAction(res *FixResult, act FixAction) {
	switch act.Status {
	case "applied", "dry_run":
		res.Applied = append(res.Applied, act)
	case "failed":
		res.Failed = append(res.Failed, act)
	default:
		res.Skipped = append(res.Skipped, act)
	}
}

// fixMisplacedHooks 將 <plugin>/hooks/hooks.json 安全搬移到 <plugin>/hooks.json。
func fixMisplacedHooks(rootDir, nestedPath string, dryRun bool, guard *configGuard, planHashMatched bool) FixAction {
	hooksDir := filepath.Dir(nestedPath)
	pluginDir := filepath.Dir(hooksDir)
	targetPath := filepath.Join(pluginDir, "hooks.json")

	// 檢查 hooksDir 與 nestedPath 皆位於 rootDir 內且非 symlink / 非 config.json inode
	_, withinSrc := isWithinRoot(rootDir, nestedPath)
	_, withinDst := isWithinRoot(rootDir, targetPath)
	var isSym, sameInode bool
	var sizeBytes int64
	if linfo, err := os.Lstat(hooksDir); err == nil && linfo.Mode()&os.ModeSymlink != 0 {
		isSym = true
	}
	if linfo, err := os.Lstat(nestedPath); err == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			isSym = true
		}
		if guard.isSameAsConfig(linfo) {
			sameInode = true
		}
		sizeBytes = linfo.Size()
	}

	gateRes := gate.CheckFixMutationGate(gate.FixMutationGateInput{
		IsConfigJson:       isConfigJSONPath(nestedPath) || isConfigJSONPath(targetPath),
		IsSymlink:          isSym,
		SameInodeAsConfig:  sameInode,
		WithinRootBoundary: withinSrc && withinDst,
		FileSizeBytes:      sizeBytes,
		MaxFileBytes:       maxManifestBytes,
		DryRun:             dryRun,
		ExplicitApply:      !dryRun,
		PlanHashMatched:    planHashMatched,
	})
	if !gateRes.Ok {
		return FixAction{
			Code:        "PLUGIN_HOOKS_MISPLACED",
			Path:        nestedPath,
			Description: "Move hooks/hooks.json to plugin root",
			Status:      "failed",
			Reason:      fmt.Sprintf("%v (%s)", ErrSecurityBoundary, strings.Join(gateRes.Errors, ",")),
		}
	}

	if _, err := os.Lstat(targetPath); err == nil {
		return FixAction{
			Code:        "PLUGIN_HOOKS_MISPLACED",
			Path:        nestedPath,
			Description: "Move hooks/hooks.json to plugin root",
			Status:      "skipped",
			Reason:      "Root hooks.json already exists; skipped to avoid overwrite",
		}
	}

	if dryRun {
		return FixAction{
			Code:        "PLUGIN_HOOKS_MISPLACED",
			Path:        nestedPath,
			Description: fmt.Sprintf("Move hooks/hooks.json -> %s", targetPath),
			Status:      "dry_run",
		}
	}

	if err := renameWithRetry(nestedPath, targetPath); err != nil {
		return FixAction{
			Code:        "PLUGIN_HOOKS_MISPLACED",
			Path:        nestedPath,
			Description: "Move hooks/hooks.json to plugin root",
			Status:      "failed",
			Reason:      err.Error(),
		}
	}

	// 搬移成功後若 hooks/ 已空，順手清理空目錄
	if entries, err := os.ReadDir(hooksDir); err == nil && len(entries) == 0 {
		_ = os.Remove(hooksDir)
	}

	return FixAction{
		Code:        "PLUGIN_HOOKS_MISPLACED",
		Path:        targetPath,
		Description: "Moved hooks/hooks.json to plugin root hooks.json",
		Status:      "applied",
	}
}

// fixPluginManifest 一次安全整理 plugin.json 內的可修復問題：
// 移除未知頂層欄位（排序輸出）、裁切 suggestedPrompts（最多 3 筆有效字串）、補齊缺漏的 description 與 version。
// 使用 json.Decoder.UseNumber() 保留大整數精度，並透過原子寫入落盤。
func fixPluginManifest(rootDir, manifestPath string, dryRun bool, guard *configGuard, planHashMatched bool) []FixAction {
	raw, err := safeReadFileInRoot(rootDir, manifestPath, maxManifestBytes, guard)
	if err != nil {
		return []FixAction{{
			Code:        "PLUGIN_MANIFEST_READ_ERROR",
			Path:        manifestPath,
			Description: "Read plugin.json manifest",
			Status:      "failed",
			Reason:      err.Error(),
		}}
	}

	cleaned, err := StripJSONCStrict(raw)
	if err != nil {
		return []FixAction{{
			Code:        "PLUGIN_JSON_INVALID",
			Path:        manifestPath,
			Description: "Parse plugin.json JSONC",
			Status:      "skipped",
			Reason:      fmt.Sprintf("Invalid JSONC syntax (%v); requires manual fix", err),
		}}
	}

	var data map[string]any
	dec := json.NewDecoder(bytes.NewReader(cleaned))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil || data == nil {
		return []FixAction{{
			Code:        "PLUGIN_JSON_INVALID",
			Path:        manifestPath,
			Description: "Parse plugin.json",
			Status:      "skipped",
			Reason:      "Invalid JSON syntax; requires manual fix",
		}}
	}

	var actions []FixAction
	changed := false

	// 1. Remove unknown top-level keys（排序以確保輸出確定性）
	var removed []string
	for k := range data {
		if !allowedPluginKeys[k] {
			delete(data, k)
			removed = append(removed, k)
			changed = true
		}
	}
	sort.Strings(removed)
	if len(removed) > 0 {
		actions = append(actions, FixAction{
			Code:        "PLUGIN_UNKNOWN_FIELD",
			Path:        manifestPath,
			Description: fmt.Sprintf("Remove unsupported top-level field(s) [%s]", strings.Join(removed, ", ")),
			Status:      statusFor(dryRun),
		})
	}

	// 2. Fill missing description（若型別非字串則安全略過，不覆寫）
	if rawDesc, exists := data["description"]; !exists {
		pluginName := inferManifestPluginName(data, manifestPath)
		data["description"] = fmt.Sprintf("%s Antigravity plugin.", pluginName)
		changed = true
		actions = append(actions, FixAction{
			Code:        "PLUGIN_DESCRIPTION_MISSING",
			Path:        manifestPath,
			Description: "Add default description field",
			Status:      statusFor(dryRun),
		})
	} else if descStr, ok := rawDesc.(string); ok && strings.TrimSpace(descStr) == "" {
		pluginName := inferManifestPluginName(data, manifestPath)
		data["description"] = fmt.Sprintf("%s Antigravity plugin.", pluginName)
		changed = true
		actions = append(actions, FixAction{
			Code:        "PLUGIN_DESCRIPTION_MISSING",
			Path:        manifestPath,
			Description: "Add default description field",
			Status:      statusFor(dryRun),
		})
	}

	// 3. Fill missing version（若型別非字串則安全略過）
	if rawVer, exists := data["version"]; !exists {
		data["version"] = "0.1.0"
		changed = true
		actions = append(actions, FixAction{
			Code:        "PLUGIN_VERSION_MISSING",
			Path:        manifestPath,
			Description: `Add semantic version "version": "0.1.0"`,
			Status:      statusFor(dryRun),
		})
	} else if verStr, ok := rawVer.(string); ok && strings.TrimSpace(verStr) == "" {
		data["version"] = "0.1.0"
		changed = true
		actions = append(actions, FixAction{
			Code:        "PLUGIN_VERSION_MISSING",
			Path:        manifestPath,
			Description: `Add semantic version "version": "0.1.0"`,
			Status:      statusFor(dryRun),
		})
	}

	// 4. Trim suggestedPrompts to max 3 non-empty items（如實回報保留筆數）
	if rawPrompts, ok := data["suggestedPrompts"].([]any); ok && len(rawPrompts) > 3 {
		kept := make([]string, 0, 3)
		for _, item := range rawPrompts {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				kept = append(kept, s)
				if len(kept) == 3 {
					break
				}
			}
		}
		data["suggestedPrompts"] = kept
		changed = true
		actions = append(actions, FixAction{
			Code:        "PLUGIN_PROMPTS_LIMIT",
			Path:        manifestPath,
			Description: fmt.Sprintf("Trim suggestedPrompts from %d to %d items", len(rawPrompts), len(kept)),
			Status:      statusFor(dryRun),
		})
	}

	if changed && !dryRun {
		encoded, err := json.MarshalIndent(data, "", "  ")
		if err != nil {
			return []FixAction{{
				Code:        "PLUGIN_MANIFEST_WRITE_ERROR",
				Path:        manifestPath,
				Description: "Encode updated plugin.json",
				Status:      "failed",
				Reason:      err.Error(),
			}}
		}
		encoded = append(encoded, '\n')
		if err := safeAtomicWriteFile(rootDir, manifestPath, encoded, maxManifestBytes, guard, true, planHashMatched); err != nil {
			return []FixAction{{
				Code:        "PLUGIN_MANIFEST_WRITE_ERROR",
				Path:        manifestPath,
				Description: "Write updated plugin.json",
				Status:      "failed",
				Reason:      err.Error(),
			}}
		}
	}

	return actions
}

func inferManifestPluginName(data map[string]any, manifestPath string) string {
	if name, ok := data["name"].(string); ok && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	dir := filepath.Dir(manifestPath)
	base := filepath.Base(dir)
	if base == ".antigravity-plugin" || base == ".gemini-plugin" {
		return filepath.Base(filepath.Dir(dir))
	}
	return base
}

// fixMCPConfig 僅針對明確的前綴形式 `${PLUGIN_ROOT}/<rel>`（且不逃逸外掛根目錄、不含其他變數）
// 安全改寫為 `"command": "./<rel>"` + `"cwd": "${PLUGIN_ROOT}"`，保證 100% 冪等、絕不汙染非前綴指令。
func fixMCPConfig(rootDir, mcpPath string, dryRun bool, guard *configGuard, planHashMatched bool) []FixAction {
	raw, err := safeReadFileInRoot(rootDir, mcpPath, maxManifestBytes, guard)
	if err != nil {
		return []FixAction{{
			Code:        "MCP_COMMAND_UNEXPANDED_VAR",
			Path:        mcpPath,
			Description: "Read mcp_config.json",
			Status:      "failed",
			Reason:      err.Error(),
		}}
	}

	cleaned, err := StripJSONCStrict(raw)
	if err != nil {
		return []FixAction{{
			Code:        "MCP_COMMAND_UNEXPANDED_VAR",
			Path:        mcpPath,
			Description: "Parse mcp_config.json JSONC",
			Status:      "skipped",
			Reason:      fmt.Sprintf("Failed to parse mcp_config.json (%v)", err),
		}}
	}

	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(cleaned))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return []FixAction{{
			Code:        "MCP_COMMAND_UNEXPANDED_VAR",
			Path:        mcpPath,
			Description: "Parse mcp_config.json",
			Status:      "skipped",
			Reason:      "Failed to parse mcp_config.json",
		}}
	}

	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return nil
	}

	// 排序 server keys 確保輸出確定性
	serverNames := make([]string, 0, len(servers))
	for name := range servers {
		serverNames = append(serverNames, name)
	}
	sort.Strings(serverNames)

	var actions []FixAction
	changed := false

	for _, name := range serverNames {
		entry, ok := servers[name].(map[string]any)
		if !ok {
			continue
		}
		cmd, _ := entry["command"].(string)
		if !strings.Contains(cmd, "${PLUGIN_ROOT}") && !strings.Contains(cmd, "${PLUGIN_DATA}") {
			continue
		}

		// 僅支援嚴格前綴 `${PLUGIN_ROOT}/...` 或 `${PLUGIN_ROOT}\...`
		var relRaw string
		switch {
		case strings.HasPrefix(cmd, "${PLUGIN_ROOT}/"):
			relRaw = strings.TrimPrefix(cmd, "${PLUGIN_ROOT}/")
		case strings.HasPrefix(cmd, "${PLUGIN_ROOT}\\"):
			relRaw = strings.TrimPrefix(cmd, "${PLUGIN_ROOT}\\")
		default:
			actions = append(actions, FixAction{
				Code:        "MCP_COMMAND_UNEXPANDED_VAR",
				Path:        mcpPath,
				Description: fmt.Sprintf("Server %q command %q embeds plugin variable non-trivially", name, cmd),
				Status:      "skipped",
				Reason:      "Only leading ${PLUGIN_ROOT}/<relative-binary> can be safely rewritten; move embedded variables to args/env/cwd manually",
			})
			continue
		}

		if strings.Contains(relRaw, "${") {
			actions = append(actions, FixAction{
				Code:        "MCP_COMMAND_UNEXPANDED_VAR",
				Path:        mcpPath,
				Description: fmt.Sprintf("Server %q command contains additional variable references", name),
				Status:      "skipped",
				Reason:      "Move ${PLUGIN_DATA} or nested variables to args/env manually",
			})
			continue
		}

		existingCwd, hasCwd := entry["cwd"].(string)
		if hasCwd && strings.TrimSpace(existingCwd) != "" && strings.TrimSpace(existingCwd) != "${PLUGIN_ROOT}" {
			actions = append(actions, FixAction{
				Code:        "MCP_COMMAND_UNEXPANDED_VAR",
				Path:        mcpPath,
				Description: fmt.Sprintf("Server %q already sets a custom cwd (%s)", name, existingCwd),
				Status:      "skipped",
				Reason:      "Skipped to avoid overwriting custom cwd",
			})
			continue
		}

		relSlash := strings.ReplaceAll(relRaw, "\\", "/")
		relClean := path.Clean(strings.TrimLeft(relSlash, "/"))
		if relClean == "" || relClean == "." || relClean == ".." || strings.HasPrefix(relClean, "../") {
			actions = append(actions, FixAction{
				Code:        "MCP_COMMAND_UNEXPANDED_VAR",
				Path:        mcpPath,
				Description: fmt.Sprintf("Server %q command escapes plugin root (%s)", name, cmd),
				Status:      "skipped",
				Reason:      "Refused to rewrite path that traverses outside ${PLUGIN_ROOT}",
			})
			continue
		}

		entry["command"] = "./" + relClean
		entry["cwd"] = "${PLUGIN_ROOT}"
		changed = true

		actions = append(actions, FixAction{
			Code:        "MCP_COMMAND_UNEXPANDED_VAR",
			Path:        mcpPath,
			Description: fmt.Sprintf(`Server %q: rewrite command to "./%s" and add "cwd": "${PLUGIN_ROOT}"`, name, relClean),
			Status:      statusFor(dryRun),
		})
	}

	if changed && !dryRun {
		encoded, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return []FixAction{{
				Code:        "MCP_COMMAND_UNEXPANDED_VAR",
				Path:        mcpPath,
				Description: "Encode updated mcp_config.json",
				Status:      "failed",
				Reason:      err.Error(),
			}}
		}
		encoded = append(encoded, '\n')
		if err := safeAtomicWriteFile(rootDir, mcpPath, encoded, maxManifestBytes, guard, true, planHashMatched); err != nil {
			return []FixAction{{
				Code:        "MCP_COMMAND_UNEXPANDED_VAR",
				Path:        mcpPath,
				Description: "Write updated mcp_config.json",
				Status:      "failed",
				Reason:      err.Error(),
			}}
		}
	}

	return actions
}

// fixSkillFrontmatter 為缺少 YAML Frontmatter 的 SKILL.md 補上合法且經跳脫的 name 與 description 檔頭，
// 同時保留原檔換行風格（CRLF / LF）並採原子寫入。
func fixSkillFrontmatter(rootDir, skillPath string, dryRun bool, guard *configGuard, planHashMatched bool) FixAction {
	raw, err := safeReadFileInRoot(rootDir, skillPath, maxSkillBytes, guard)
	if err != nil {
		return FixAction{
			Code:        "SKILL_FRONTMATTER_MISSING",
			Path:        skillPath,
			Description: "Read SKILL.md",
			Status:      "failed",
			Reason:      err.Error(),
		}
	}

	content := strings.TrimPrefix(string(raw), "\uFEFF") // 避免補上 frontmatter 時殘留 BOM 導致解析器忽略 ---
	if _, _, hasFM := parseSkillFrontmatter(content); hasFM {
		return FixAction{
			Code:        "SKILL_FRONTMATTER_MISSING",
			Path:        skillPath,
			Description: "Prepend YAML frontmatter",
			Status:      "skipped",
			Reason:      "Frontmatter already present",
		}
	}

	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}

	skillName := filepath.Base(filepath.Dir(skillPath))
	inferredDesc := inferSkillDescription(content, skillName)
	quotedDesc, _ := json.Marshal(inferredDesc)
	header := fmt.Sprintf("---%sname: %s%sdescription: %s%s---%s%s",
		eol, formatYAMLNameScalar(skillName), eol, string(quotedDesc), eol, eol, eol)

	if dryRun {
		return FixAction{
			Code:        "SKILL_FRONTMATTER_MISSING",
			Path:        skillPath,
			Description: fmt.Sprintf("Prepend YAML frontmatter (name: %s)", skillName),
			Status:      "dry_run",
		}
	}

	if err := safeAtomicWriteFile(rootDir, skillPath, []byte(header+content), maxSkillBytes, guard, true, planHashMatched); err != nil {
		return FixAction{
			Code:        "SKILL_FRONTMATTER_MISSING",
			Path:        skillPath,
			Description: fmt.Sprintf("Prepend YAML frontmatter (name: %s)", skillName),
			Status:      "failed",
			Reason:      err.Error(),
		}
	}

	return FixAction{
		Code:        "SKILL_FRONTMATTER_MISSING",
		Path:        skillPath,
		Description: fmt.Sprintf("Prepended YAML frontmatter (name: %s)", skillName),
		Status:      "applied",
	}
}

// formatYAMLNameScalar 若技能目錄名含 YAML 特殊字元（冒號、井號、空白、引號等），自動改為安全雙引號字串。
func formatYAMLNameScalar(name string) string {
	safe := len(name) > 0
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' && c != '.' {
			safe = false
			break
		}
	}
	if safe {
		return name
	}
	b, _ := json.Marshal(name)
	return string(b)
}

func inferSkillDescription(content, fallbackName string) string {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		t = strings.TrimSpace(strings.TrimLeft(t, "# "))
		if t != "" {
			// 截斷過長首行避免產生巨型 frontmatter
			if utf8.RuneCountInString(t) > 200 {
				runes := []rune(t)
				t = string(runes[:197]) + "..."
			}
			return t
		}
	}
	return fmt.Sprintf("Custom Antigravity skill for %s.", fallbackName)
}

func statusFor(dryRun bool) string {
	if dryRun {
		return "dry_run"
	}
	return "applied"
}
