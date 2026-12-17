package doctor

import "bytes"

// StripJSONC 移除 JSONC 中的單行註解 (//)、區塊註解 (/* ... */) 與物件／陣列尾逗號，
// 同時正確保留字串常值裡出現的網址 (例如 "https://...") 與跳脫字元。
// Antigravity 的 plugin.json 與部分設定檔原生支援 JSONC 格式。
func StripJSONC(input []byte) []byte {
	// 剝離 Windows PowerShell 5.1 / 記事本常見的 UTF-8 BOM，避免 Go encoding/json 解析失敗
	input = bytes.TrimPrefix(input, []byte{0xEF, 0xBB, 0xBF})

	// 第一階段：移除註解，但完整保留字串內容與換行（方便定位）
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
			for i+1 < len(input) && !(input[i] == '*' && input[i+1] == '/') {
				if input[i] == '\n' {
					noComments = append(noComments, '\n')
				}
				i++
			}
			i++ // 跳過結尾的 '/'
			continue
		}

		noComments = append(noComments, c)
	}

	// 第二階段：移除緊接在 '}' 或 ']' 之前的尾逗號
	out := make([]byte, 0, len(noComments))
	inString = false
	escaped = false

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
			}
			continue
		}

		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}

		if c == ',' {
			// 往後跳過空白，若下一個有效字元為 '}' 或 ']'，代表這是尾逗號
			j := i + 1
			for j < len(noComments) && isJSONWhitespace(noComments[j]) {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}

		out = append(out, c)
	}

	return bytes.TrimSpace(out)
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}
