param(
  [string]$Version = "0.3.0",
  [switch]$SkipWeb
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot

Push-Location $RepoRoot
try {
  if (-not $SkipWeb) {
    Write-Host "[1/5] 打包 MCP App 單檔前端 (esbuild + @modelcontextprotocol/ext-apps)..."
    Push-Location (Join-Path $RepoRoot "web")
    try {
      if (-not (Test-Path "node_modules")) {
        npm ci --no-audit --no-fund
      }
      npm run build
      if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    } finally {
      Pop-Location
    }
  }

  $alang = Get-Command alang -ErrorAction SilentlyContinue
  if ($alang -and (Test-Path ".\specs\doctor_gate.alang")) {
    Write-Host "[2/5] 驗證 A-Lang Z3 安全與計分閘門 (specs/doctor_gate.alang)..."
    alang check ".\specs\doctor_gate.alang" --z3 --strict
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  } else {
    Write-Host "[2/5] 未偵測到 alang CLI，沿用已簽入的零依賴 internal/gate/doctor_gate.go..."
  }

  Write-Host "[3/5] 執行 Go 靜態檢查 (go vet) 與全量單元／MCP 測試..."
  go vet ./...
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  go test -v -count=1 ./...
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

  Write-Host "[4/5] 編譯可重現單檔零依賴 Go 執行檔至 plugin/bin/agy-doctor.exe (CGO_ENABLED=0, -trimpath)..."
  New-Item -ItemType Directory -Force -Path (Join-Path $RepoRoot "plugin\bin") | Out-Null
  $env:CGO_ENABLED = "0"
  go build -trimpath -ldflags="-s -w -X main.Version=$Version" -o "plugin\bin\agy-doctor.exe" "./cmd/agy-doctor"
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

  Write-Host "[5/5] 驗證 Antigravity Plugin 結構 (agy plugin validate --strict)..."
  $agy = Get-Command agy -ErrorAction SilentlyContinue
  if ($agy) {
    agy plugin validate --strict ".\plugin"
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  } else {
    Write-Warning "找不到 agy CLI，改用 agy-doctor 自身掃描驗證..."
    & ".\plugin\bin\agy-doctor.exe" scan --plugin ".\plugin" --strict
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  }

  Write-Host "`n建置與驗證全部通過！"
} finally {
  Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
  Pop-Location
}
