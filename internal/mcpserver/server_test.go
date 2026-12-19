package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPServerEndToEnd(t *testing.T) {
	ctx := context.Background()
	srv := New("test")
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)

	ct, st := mcp.NewInMemoryTransports()
	srvSession, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect failed: %v", err)
	}
	defer srvSession.Close()

	clientSession, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect failed: %v", err)
	}
	defer clientSession.Close()

	// 1. 驗證工具清單、metadata 與 ToolAnnotations
	toolsRes, err := clientSession.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	if len(toolsRes.Tools) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(toolsRes.Tools))
	}

	toolMap := make(map[string]*mcp.Tool)
	for _, tool := range toolsRes.Tools {
		toolMap[tool.Name] = tool
	}

	dash := toolMap["agy_doctor_dashboard"]
	if dash == nil || dash.Meta["ui"] == nil || dash.Meta["com.google.antigravity/ui"] == nil {
		t.Fatalf("dashboard tool missing MCP App or Antigravity UI metadata: %+v", dash)
	}
	if dash.Annotations == nil || !dash.Annotations.ReadOnlyHint {
		t.Fatalf("dashboard tool should declare ReadOnlyHint=true: %+v", dash.Annotations)
	}
	fixTool := toolMap["agy_doctor_fix"]
	if fixTool == nil || fixTool.Annotations == nil || fixTool.Annotations.ReadOnlyHint {
		t.Fatalf("fix tool should declare ReadOnlyHint=false: %+v", fixTool)
	}

	// 2. 驗證 MCP App 資源讀取
	res, err := clientSession.ReadResource(ctx, &mcp.ReadResourceParams{URI: DashboardURI})
	if err != nil {
		t.Fatalf("ReadResource failed: %v", err)
	}
	if len(res.Contents) != 1 || res.Contents[0].MIMEType != AppMIMEType || !strings.Contains(res.Contents[0].Text, "AGY Doctor") {
		t.Fatalf("unexpected dashboard resource content")
	}

	// 3. 建立單一測試外掛，驗證 agy_doctor_scan_plugin 範圍隔離（scopeMode=plugin, pluginDir!=empty, workspaceDir==empty）
	tmp := t.TempDir()
	pluginDir := filepath.Join(tmp, "sample-plugin")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(pluginDir, "plugin.json")
	if err := os.WriteFile(manifestPath, []byte(`{"name":"sample-plugin","extraKey":1}`), 0o644); err != nil {
		t.Fatal(err)
	}

	scanPluginRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "agy_doctor_scan_plugin",
		Arguments: map[string]any{"pluginDir": pluginDir},
	})
	if err != nil || scanPluginRes.IsError || scanPluginRes.StructuredContent == nil {
		t.Fatalf("agy_doctor_scan_plugin failed: err=%v res=%+v", err, scanPluginRes)
	}
	rawSC, _ := json.Marshal(scanPluginRes.StructuredContent)
	var reportMap map[string]any
	_ = json.Unmarshal(rawSC, &reportMap)
	if reportMap["scopeMode"] != "plugin" || reportMap["pluginDir"] == "" {
		t.Fatalf("expected scopeMode=plugin & pluginDir populated, got: %s", string(rawSC))
	}
	if _, hasWS := reportMap["workspaceDir"]; hasWS {
		t.Fatalf("plugin scan must not leak pluginDir into workspaceDir: %s", string(rawSC))
	}

	// 4. 驗證 agy_doctor_fix 省略 dryRun 時預設為安全預覽（dryRun=true，不改檔）
	defaultFixRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "agy_doctor_fix",
		Arguments: map[string]any{"pluginDir": pluginDir},
	})
	if err != nil || defaultFixRes.IsError {
		t.Fatalf("default agy_doctor_fix failed: err=%v res=%+v", err, defaultFixRes)
	}
	rawFix, _ := json.Marshal(defaultFixRes.StructuredContent)
	var fixMap map[string]any
	_ = json.Unmarshal(rawFix, &fixMap)
	if fixMap["dryRun"] != true {
		t.Fatalf("expected omitted dryRun to default to true, got: %s", string(rawFix))
	}
	planHash, _ := fixMap["planHash"].(string)
	if planHash == "" {
		t.Fatalf("expected planHash in dry-run response: %s", string(rawFix))
	}
	// 確認檔案未被改動
	stillRaw, _ := os.ReadFile(manifestPath)
	if !strings.Contains(string(stillRaw), "extraKey") {
		t.Fatal("default omitted dryRun must NOT mutate disk")
	}

	// 5. 驗證顯式 dryRun=false + 錯誤 planHash 遭拒絕（TOCTOU 防護）
	badApply, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "agy_doctor_fix",
		Arguments: map[string]any{
			"pluginDir":        pluginDir,
			"dryRun":           false,
			"expectedPlanHash": "0000000000000000",
		},
	})
	if err == nil && !badApply.IsError {
		t.Fatalf("expected planHash mismatch error, got success: %+v", badApply)
	}

	// 6. 驗證顯式 dryRun=false + 正確 planHash 成功修復至 100 分
	applyRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "agy_doctor_fix",
		Arguments: map[string]any{
			"pluginDir":        pluginDir,
			"dryRun":           false,
			"expectedPlanHash": planHash,
		},
	})
	if err != nil || applyRes.IsError {
		t.Fatalf("explicit agy_doctor_fix apply failed: err=%v res=%+v", err, applyRes)
	}
	afterRaw, _ := os.ReadFile(manifestPath)
	if strings.Contains(string(afterRaw), "extraKey") {
		t.Fatalf("expected extraKey to be removed after apply, got: %s", string(afterRaw))
	}

	// 7. 驗證 agy_doctor_refresh 支援 pluginDir 保持單外掛模式
	refreshRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "agy_doctor_refresh",
		Arguments: map[string]any{"pluginDir": pluginDir},
	})
	if err != nil || refreshRes.IsError {
		t.Fatalf("agy_doctor_refresh(pluginDir) failed: err=%v res=%+v", err, refreshRes)
	}
	rawRef, _ := json.Marshal(refreshRes.StructuredContent)
	if !strings.Contains(string(rawRef), `"scopeMode":"plugin"`) {
		t.Fatalf("refresh lost plugin scopeMode: %s", string(rawRef))
	}
}
