//go:build ignore

// 範例：使用 Google 官方 Go SDK (google.golang.org/genai) 的 Interactions API，
// 讀取 `agy-doctor scan --json` 的輸出，讓 Gemini 產生繁體中文修復建議。
//
// 執行方式：
//   go get google.golang.org/genai@latest
//   $env:GEMINI_API_KEY="your-api-key"
//   .\plugin\bin\agy-doctor.exe scan --json | go run .\examples\gemini-go\main.go
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"

	"google.golang.org/genai"
	gaos_interactions "google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"
)

func main() {
	rawReport, err := io.ReadAll(os.Stdin)
	if err != nil {
		log.Fatalf("讀取標準輸入失敗: %v", err)
	}
	if len(rawReport) == 0 {
		log.Fatal("請先透過管線傳入 agy-doctor scan --json 的輸出內容")
	}

	ctx := context.Background()
	// 會自動讀取環境變數 GEMINI_API_KEY
	client, err := genai.NewClient(ctx, nil)
	if err != nil {
		log.Fatalf("建立 Gemini Client 失敗: %v", err)
	}

	prompt := fmt.Sprintf(
		"你是 Google Antigravity 外掛專家。請閱讀以下 agy-doctor 的 JSON 診斷報告，用繁體中文條列出最優先要修的 3 件事與對應修法：\n\n%s",
		string(rawReport),
	)

	steps := []gaos_interactions.Step{
		gaos_interactions.NewStep(gaos_interactions.UserInputStep{
			Content: []gaos_interactions.Content{
				gaos_interactions.NewContent(gaos_interactions.TextContent{Text: prompt}),
			},
		}),
	}

	body := operations.NewCreateInteractionRequestBody(gaos_interactions.CreateModelInteraction{
		Model: gaos_interactions.ModelGemini38Flash,
		Input: ptr(gaos_interactions.NewInteractionsInput(steps)),
		Store: ptr(false),
	})

	res, err := client.Interactions.Create(ctx, operations.CreateInteractionRequest{Body: body})
	if err != nil {
		log.Fatalf("呼叫 Gemini Interactions API 失敗: %v", err)
	}

	if res.Interaction != nil && res.Interaction.OutputText != nil {
		fmt.Println(*res.Interaction.OutputText)
	}
}

func ptr[T any](v T) *T { return &v }
