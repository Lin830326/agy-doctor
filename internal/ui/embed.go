package ui

import _ "embed"

// DashboardHTML 由 web/build.mjs 建置成單檔自包含 HTML（內含 @modelcontextprotocol/ext-apps），
// 並透過 go:embed 直接編譯進單一 Go 執行檔中，完全免除執行期外部依賴。
//
//go:embed dist/dashboard.html
var DashboardHTML string
