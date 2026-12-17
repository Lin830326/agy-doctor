param(
  [string]$Version = "0.2.0",
  [switch]$SkipWeb
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot

Push-Location $RepoRoot
try {
  if (-not $SkipWeb) {
    Write-Host "[1/4] 打包 MCP App 單檔前端 (esbuild + @modelcontextprotocol/ext-apps)..."
    Push-Location (Join-Path $RepoRoot "web")
    try {
      if (-not (Test-Path "node_modules")) {
        npm install --no-audit --no-fund
      }
      npm run build
    } finally {
      Pop-Location
    }
  }

  Write-Host "[2/4] 執行 Go 單元與 MCP 端對端測試..."
  go test -v ./...

  Write-Host "[3/4] 編譯單檔零依賴 Go 執行檔至 plugin/bin/agy-doctor.exe..."
  New-Item -ItemType Directory -Force -Path (Join-Path $RepoRoot "plugin\bin") | Out-Null
  go build -ldflags="-s -w -X main.Version=$Version" -o "plugin\bin\agy-doctor.exe" "./cmd/agy-doctor"

  Write-Host "[4/4] 驗證 Antigravity Plugin 結構 (agy plugin validate --strict)..."
  $agy = Get-Command agy -ErrorAction SilentlyContinue
  if ($agy) {
    agy plugin validate --strict ".\plugin"
  } else {
    Write-Warning "找不到 agy CLI，改用 agy-doctor 自身掃描驗證..."
    & ".\plugin\bin\agy-doctor.exe" scan --plugin ".\plugin" --strict
  }

  Write-Host "`n建置與驗證全部通過！"
} finally {
  Pop-Location
}
