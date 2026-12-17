package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestMCPServerEndToEnd 使用官方 SDK 內建的 InMemoryTransports 做端對端協定驗證：
// 1. 驗證 tools/list 包含正確的 _meta（MCP App resourceUri + Antigravity aux_pane/global 入口）
// 2. 驗證 resources/read 回傳 text/html;profile=mcp-app 與內嵌 HTML
// 3. 驗證 tools/call 回傳文字摘要與 structuredContent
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

	// 1. 驗證工具清單與 metadata
	toolsRes, err := clientSession.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	if len(toolsRes.Tools) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(toolsRes.Tools))
	}

	var foundDashboard bool
	for _, tool := range toolsRes.Tools {
		if tool.Name == "agy_doctor_dashboard" {
			foundDashboard = true
			if tool.Meta["ui"] == nil || tool.Meta["com.google.antigravity/ui"] == nil {
				t.Fatalf("dashboard tool missing MCP App or Antigravity UI metadata: %+v", tool.Meta)
			}
		}
	}
	if !foundDashboard {
		t.Fatal("agy_doctor_dashboard tool not registered")
	}

	// 2. 驗證 MCP App 資源讀取
	res, err := clientSession.ReadResource(ctx, &mcp.ReadResourceParams{URI: DashboardURI})
	if err != nil {
		t.Fatalf("ReadResource failed: %v", err)
	}
	if len(res.Contents) != 1 {
		t.Fatalf("expected 1 resource content, got %d", len(res.Contents))
	}
	if res.Contents[0].MIMEType != AppMIMEType {
		t.Fatalf("expected MIME %q, got %q", AppMIMEType, res.Contents[0].MIMEType)
	}
	if !strings.Contains(res.Contents[0].Text, "AGY Doctor") {
		t.Fatal("embedded HTML missing expected content")
	}

	// 3. 驗證工具呼叫（使用空臨時目錄避免依賴宿主環境）
	tmp := t.TempDir()
	callRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "agy_doctor_dashboard",
		Arguments: map[string]any{
			"globalConfigDir": tmp,
		},
	})
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if callRes.IsError {
		t.Fatalf("unexpected tool error: %+v", callRes.Content)
	}
	if callRes.StructuredContent == nil {
		t.Fatal("expected StructuredContent to be populated for MCP App UI")
	}

	// 4. 驗證 agy_doctor_fix 工具呼叫（dryRun 模式）
	fixRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "agy_doctor_fix",
		Arguments: map[string]any{
			"globalConfigDir": tmp,
			"dryRun":          true,
		},
	})
	if err != nil {
		t.Fatalf("CallTool agy_doctor_fix failed: %v", err)
	}
	if fixRes.IsError || fixRes.StructuredContent == nil {
		t.Fatalf("unexpected agy_doctor_fix result: isError=%v structured=%v", fixRes.IsError, fixRes.StructuredContent)
	}
}
