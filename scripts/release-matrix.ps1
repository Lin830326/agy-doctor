param(
  [string]$Version = "0.2.0"
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
$DistDir = Join-Path $RepoRoot "dist"

$targets = @(
  @{ OS = "windows"; ARCH = "amd64"; EXT = ".exe" },
  @{ OS = "darwin";  ARCH = "arm64"; EXT = "" },
  @{ OS = "darwin";  ARCH = "amd64"; EXT = "" },
  @{ OS = "linux";   ARCH = "amd64"; EXT = "" },
  @{ OS = "linux";   ARCH = "arm64"; EXT = "" }
)

Push-Location $RepoRoot
try {
  New-Item -ItemType Directory -Force -Path $DistDir | Out-Null
  foreach ($t in $targets) {
    $out = Join-Path $DistDir ("agy-doctor_{0}_{1}_{2}{3}" -f $Version, $t.OS, $t.ARCH, $t.EXT)
    Write-Host ("Building {0}/{1} -> {2}" -f $t.OS, $t.ARCH, $out)
    $env:GOOS = $t.OS
    $env:GOARCH = $t.ARCH
    $env:CGO_ENABLED = "0"
    go build -ldflags="-s -w -X main.Version=$Version" -o $out "./cmd/agy-doctor"
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  }
  Write-Host "`n跨平台五目標編譯完成，輸出位於 dist/"
} finally {
  Remove-Item Env:GOOS -ErrorAction SilentlyContinue
  Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
  Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
  Pop-Location
}
