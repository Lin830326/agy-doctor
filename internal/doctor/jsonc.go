package doctor

import (
	"bytes"
	"fmt"
)

// StripJSONC 移除 JSONC 中的單行註解 (//)、區塊註解 (/* ... */) 與物件／陣列尾逗號，
// 保留既有回傳簽章以相容外部呼叫；若需嚴格錯誤回報請使用 StripJSONCStrict。
func StripJSONC(input []byte) []byte {
	out, err := StripJSONCStrict(input)
	if err != nil {
		// 回傳原樣交給 json.Unmarshal 觸發語法錯誤，避免靜默吞錯
		return bytes.TrimSpace(bytes.TrimPrefix(input, []byte{0xEF, 0xBB, 0xBF}))
	}
	return out
}

// StripJSONCStrict 嚴格將 JSONC 轉為標準 JSON：
// 1. 剝離 Windows UTF-8 BOM (0xEF 0xBB 0xBF)
// 2. 完整保留字串常值內部的 URL ("https://...") 與跳脫序列
// 3. 明確偵測未閉合區塊註解（包含 "/*/" 與未結尾的 "/* ..."）並回傳錯誤
// 4. 僅移除緊跟於合法元素後的尾逗號，拒絕將非法 "[,]" / "{,}" / "[1,,]" 洗白成合法 JSON
func StripJSONCStrict(input []byte) ([]byte, error) {
	input = bytes.TrimPrefix(input, []byte{0xEF, 0xBB, 0xBF})

	// 第一階段：移除註解，完整保留字串與行號
	noComments := make([]byte, 0, len(input))
	inString := false
	escaped := false

	for i := 0; i < len(input); i++ {
		c := input[i]
		if inString {
			noComments = append(noComments, c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}

		if c == '"' {
			inString = true
			noComments = append(noComments, c)
			continue
		}

		// 單行註解 //...
		if c == '/' && i+1 < len(input) && input[i+1] == '/' {
			i += 2
			for i < len(input) && input[i] != '\n' {
				i++
			}
			if i < len(input) && input[i] == '\n' {
				noComments = append(noComments, '\n')
			}
			continue
		}

		// 區塊註解 /* ... */
		if c == '/' && i+1 < len(input) && input[i+1] == '*' {
			i += 2
			closed := false
			hadNewline := false
			for i+1 < len(input) {
				if input[i] == '*' && input[i+1] == '/' {
					i++ // 指向結尾 '/'，外層迴圈會再 i++
					closed = true
					break
				}
				if input[i] == '\n' {
					noComments = append(noComments, '\n')
					hadNewline = true
				}
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated block comment in JSONC")
			}
			// 若註解不含換行，補一個空白避免相鄰 token 被錯誤黏合（例如 1/*c*/2 -> 12）
			if !hadNewline {
				noComments = append(noComments, ' ')
			}
			continue
		}

		noComments = append(noComments, c)
	}

	// 第二階段：僅在「前一個有效字元為合法值結尾」且「下一個有效字元為 } 或 ]」時剝除尾逗號
	out := make([]byte, 0, len(noComments))
	inString = false
	escaped = false
	var lastSig byte

	for i := 0; i < len(noComments); i++ {
		c := noComments[i]
		if inString {
			out = append(out, c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
				lastSig = '"'
			}
			continue
		}

		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}

		if c == ',' {
			j := i + 1
			for j < len(noComments) && isJSONWhitespace(noComments[j]) {
				j++
			}
			// 只有在合法值後方（前一個有效符號不是 {、[、,、: 或開頭）才允許視為尾逗號移除
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') &&
				lastSig != 0 && lastSig != '{' && lastSig != '[' && lastSig != ',' && lastSig != ':' {
				continue
			}
		}

		out = append(out, c)
		if !isJSONWhitespace(c) {
			lastSig = c
		}
	}

	return bytes.TrimSpace(out), nil
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}
