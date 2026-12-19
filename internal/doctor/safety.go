package doctor

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agy-doctor/internal/gate"
)

const (
	maxManifestBytes         int64 = 2 * 1024 * 1024 // 2 MiB: plugin.json / mcp_config.json / hooks.json 上限
	maxSkillBytes            int64 = 4 * 1024 * 1024 // 4 MiB: SKILL.md 讀取上限
	ruleHardCapBytes         int64 = 24000           // 官方規則單檔硬截斷上限（24,000 bytes）
	largeRuleWarnBytes       int64 = 12 * 1024       // 12 KiB 以上提醒注意 always-on 上下文佔用
	aggregateRuleBudgetBytes int64 = 80000           // 約 20,000 tokens 總規則預算警戒線
)

// ErrSecurityBoundary 表示讀取或寫入違反安全邊界（config.json、symlink/hardlink、路徑穿越或檔案過大）。
var ErrSecurityBoundary = errors.New("security boundary violation")

// configGuard 追蹤受保護的 config.json 檔案識別子（僅用 os.Stat 取得 inode/file-index，絕不讀取內容），
// 用於在任何讀寫前透過 os.SameFile 攔截 symlink 與 hardlink 繞過攻擊。
type configGuard struct {
	protectedInfos []os.FileInfo
	protectedPaths []string
}

func newConfigGuard(extraRoots ...string) *configGuard {
	g := &configGuard{}
	seen := make(map[string]bool)

	candidates := make([]string, 0, len(extraRoots)+1)
	if def := DefaultGlobalConfigDir(); def != "" {
		candidates = append(candidates, def)
	}
	candidates = append(candidates, extraRoots...)

	for _, dir := range candidates {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		cfgPath := filepath.Join(absDir, "config.json")
		key := canonicalPathKey(cfgPath)
		if seen[key] {
			continue
		}
		seen[key] = true
		g.protectedPaths = append(g.protectedPaths, cfgPath)
		if info, err := os.Stat(cfgPath); err == nil {
			g.protectedInfos = append(g.protectedInfos, info)
		}
	}
	return g
}

func (g *configGuard) isSameAsConfig(fi os.FileInfo) bool {
	if g == nil || fi == nil {
		return false
	}
	for _, pInfo := range g.protectedInfos {
		if os.SameFile(fi, pInfo) {
			return true
		}
	}
	return false
}

// isConfigJSONPath 檢查原始路徑與解析 symlink 後的真實路徑是否指向 config.json。
func isConfigJSONPath(p string) bool {
	if strings.EqualFold(filepath.Base(p), "config.json") {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		if strings.EqualFold(filepath.Base(resolved), "config.json") {
			return true
		}
	}
	return false
}

// isWithinRoot 確認 absTarget 是否嚴格位於 absRoot 之下（不含 ".." 逃逸）。
func isWithinRoot(rootDir, targetPath string) (string, bool) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", false
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return "", false
	}
	if rel == "." {
		return rel, true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

// safeReadFileInRoot 透過 Go 1.24+ 標準庫 os.OpenRoot 建立 OS 級別目錄沙箱，
// 並疊加 config.json 檔名／inode 檢查與 A-Lang Z3 ReadBoundaryGate 與位元組上限讀取。
func safeReadFileInRoot(rootDir, targetPath string, maxBytes int64, guard *configGuard) ([]byte, error) {
	rel, within := isWithinRoot(rootDir, targetPath)
	isCfg := isConfigJSONPath(targetPath)

	// 先做前置閘門檢查（未開檔即攔截明顯違規）
	pre := gate.CheckReadBoundaryGate(gate.ReadBoundaryGateInput{
		IsConfigJson:       isCfg,
		SameInodeAsConfig:  false,
		WithinRootBoundary: within,
		FileSizeBytes:      0,
		MaxFileBytes:       maxBytes,
	})
	if !pre.Ok {
		return nil, fmt.Errorf("%w (%s): %s", ErrSecurityBoundary, strings.Join(pre.Errors, ","), targetPath)
	}

	// 使用 os.OpenRoot 封鎖任何透過 symlink 跳脫 rootDir 的讀取
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	f, err := root.Open(filepath.ToSlash(rel))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		// os.Root 會對逃逸根目錄的 symlink 回傳錯誤，轉為安全邊界錯誤以便上層明確回報
		if strings.Contains(strings.ToLower(err.Error()), "escapes") {
			return nil, fmt.Errorf("%w (E_READ_PATH_ESCAPES_ROOT): %v", ErrSecurityBoundary, err)
		}
		return nil, err
	}
	defer f.Close()

	// 直接對已開啟的檔案描述子 f.Stat()，消除 Stat 與 Read 之間的 TOCTOU 視窗
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("expected file but got directory: %s", targetPath)
	}

	sameInode := guard.isSameAsConfig(fi)
	// 若檔案超大（超過 Z3 域上限 1GiB），gate 也會以 out_of_range 拒絕（fail-closed）
	post := gate.CheckReadBoundaryGate(gate.ReadBoundaryGateInput{
		IsConfigJson:       isCfg,
		SameInodeAsConfig:  sameInode,
		WithinRootBoundary: within,
		FileSizeBytes:      fi.Size(),
		MaxFileBytes:       maxBytes,
	})
	if !post.Ok {
		return nil, fmt.Errorf("%w (%s): %s", ErrSecurityBoundary, strings.Join(post.Errors, ","), targetPath)
	}

	// 即使檔案在 Stat 後被背景成長，LimitReader(maxBytes+1) 仍確保記憶體絕對有界
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w (E_READ_FILE_TOO_LARGE): file grew beyond %d bytes", ErrSecurityBoundary, maxBytes)
	}
	return data, nil
}

// safeAtomicWriteFile 透過 A-Lang Z3 FixMutationGate 審核後，以「同目錄暫存檔 + Sync + 重試原子 Rename」寫入。
// 特性：
// 1. 絕不寫入 config.json、絕不跟隨 symlink、絕不覆寫與 config.json 同 inode 的 hardlink；
// 2. 原子 Rename 會建立新 inode 替換目錄項，徹底消除 hardlink 原地汙染與寫入中途斷電截斷；
// 3. 保留原始檔案權限，不在 POSIX 上無故放寬成 0644。
func safeAtomicWriteFile(rootDir, targetPath string, data []byte, maxBytes int64, guard *configGuard, explicitApply, planHashMatched bool) error {
	_, within := isWithinRoot(rootDir, targetPath)
	isCfg := isConfigJSONPath(targetPath)

	var (
		isSymlink bool
		sameInode bool
		perm      os.FileMode = 0o644
	)

	if linfo, err := os.Lstat(targetPath); err == nil {
		isSymlink = linfo.Mode()&os.ModeSymlink != 0
		sameInode = guard.isSameAsConfig(linfo)
		if !isSymlink && linfo.Mode().IsRegular() {
			perm = linfo.Mode().Perm()
		}
		if fi, serr := os.Stat(targetPath); serr == nil && guard.isSameAsConfig(fi) {
			sameInode = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// 亦檢查父目錄鏈是否含 symlink 指向外部（防止目錄級 symlink 替換）
	if within {
		if parentResolved, err := filepath.EvalSymlinks(filepath.Dir(targetPath)); err == nil {
			if rootResolved, rerr := filepath.EvalSymlinks(rootDir); rerr == nil {
				if _, ok := isWithinRoot(rootResolved, parentResolved); !ok {
					within = false
				}
			}
		}
	}

	res := gate.CheckFixMutationGate(gate.FixMutationGateInput{
		IsConfigJson:       isCfg,
		IsSymlink:          isSymlink,
		SameInodeAsConfig:  sameInode,
		WithinRootBoundary: within,
		FileSizeBytes:      int64(len(data)),
		MaxFileBytes:       maxBytes,
		DryRun:             false,
		ExplicitApply:      explicitApply,
		PlanHashMatched:    planHashMatched,
	})
	if !res.Ok {
		return fmt.Errorf("%w (%s): %s", ErrSecurityBoundary, strings.Join(res.Errors, ","), targetPath)
	}

	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".agy-doctor-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if err := renameWithRetry(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// renameWithRetry 封裝 os.Rename 並針對 Windows 暫時性檔案鎖（防毒掃描／Language Server 監聽）
// 實作有界指數退避重試，避免瞬時 ERROR_ACCESS_DENIED 導致修復失敗。
func renameWithRetry(src, dst string) error {
	backoffs := []time.Duration{
		0,
		40 * time.Millisecond,
		80 * time.Millisecond,
		140 * time.Millisecond,
		220 * time.Millisecond,
		320 * time.Millisecond,
	}
	var lastErr error
	for _, wait := range backoffs {
		if wait > 0 {
			time.Sleep(wait)
		}
		err := os.Rename(src, dst)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isTransientRenameErr(err) {
			return err
		}
	}
	return lastErr
}

func isTransientRenameErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "access is denied") ||
		strings.Contains(msg, "being used by another process") ||
		strings.Contains(msg, "sharing violation")
}

// canonicalPathKey 將路徑標準化為去重鍵（解析 symlink + 統一跨平台大小寫）。
func canonicalPathKey(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	abs = filepath.Clean(abs)
	if os.PathSeparator == '\\' {
		return strings.ToLower(abs)
	}
	return abs
}

// clampForGate 將計數收斂至 A-Lang Z3 定義域 [0, 1000]（不影響 0..100 健康分與 >0 判定語意）。
func clampForGate(n int) int64 {
	if n < 0 {
		return 0
	}
	if n > 1000 {
		return 1000
	}
	return int64(n)
}
