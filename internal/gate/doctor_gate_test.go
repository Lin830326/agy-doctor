package gate

import "testing"

func TestAlandGeneratedGates(t *testing.T) {
	// 1. ReadBoundaryGate: 允許安全檔案，拒絕 config.json / 同 inode / 逃逸 / 超大檔
	if res := CheckReadBoundaryGate(ReadBoundaryGateInput{
		IsConfigJson:       false,
		SameInodeAsConfig:  false,
		WithinRootBoundary: true,
		FileSizeBytes:      1024,
		MaxFileBytes:       2 * 1024 * 1024,
	}); !res.Ok {
		t.Fatalf("expected safe read to pass, got %+v", res.Errors)
	}
	if res := CheckReadBoundaryGate(ReadBoundaryGateInput{
		IsConfigJson:       false,
		SameInodeAsConfig:  true,
		WithinRootBoundary: true,
		FileSizeBytes:      100,
		MaxFileBytes:       1024,
	}); res.Ok || len(res.Errors) == 0 || res.Errors[0] != "E_READ_FORBIDDEN_CONFIG_INODE" {
		t.Fatalf("expected E_READ_FORBIDDEN_CONFIG_INODE, got %+v", res)
	}

	// 2. FixMutationGate: 拒絕 symlink / 未顯式 apply / TOCTOU planHash 不符
	if res := CheckFixMutationGate(FixMutationGateInput{
		WithinRootBoundary: true,
		FileSizeBytes:      512,
		MaxFileBytes:       1024,
		DryRun:             false,
		ExplicitApply:      false,
		PlanHashMatched:    true,
	}); res.Ok {
		t.Fatal("expected non-dry-run without explicit apply to be rejected")
	}
	if res := CheckFixMutationGate(FixMutationGateInput{
		IsSymlink:          true,
		WithinRootBoundary: true,
		FileSizeBytes:      512,
		MaxFileBytes:       1024,
		DryRun:             false,
		ExplicitApply:      true,
		PlanHashMatched:    true,
	}); res.Ok {
		t.Fatal("expected symlink write to be rejected")
	}

	// 3. TransformComputeHealthScore: 驗證計分單調性、下界歸零與 strict exit
	clean := TransformComputeHealthScore(ComputeHealthScoreInput{ErrorCount: 0, WarnCount: 0, InfoCount: 0, StrictMode: true})
	if !clean.Ok || clean.Value.HealthScore != 100 || clean.Value.ShouldFailExit {
		t.Fatalf("unexpected clean result: %+v", clean)
	}
	warnStrict := TransformComputeHealthScore(ComputeHealthScoreInput{ErrorCount: 0, WarnCount: 2, InfoCount: 1, StrictMode: true})
	if !warnStrict.Ok || warnStrict.Value.HealthScore != 85 || !warnStrict.Value.ShouldFailExit {
		t.Fatalf("unexpected warnStrict result: %+v", warnStrict)
	}
	overflow := TransformComputeHealthScore(ComputeHealthScoreInput{ErrorCount: 10, WarnCount: 10, InfoCount: 10, StrictMode: false})
	if !overflow.Ok || overflow.Value.HealthScore != 0 || !overflow.Value.ShouldFailExit {
		t.Fatalf("unexpected overflow clamp result: %+v", overflow)
	}
}
