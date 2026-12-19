param(
  [string]$Version = "0.2.0"
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
$DistDir = Join-Path $RepoRoot "dist"

$targets = @(
  @{ OS = "darwin";  ARCH = "amd64"; EXT = "" },
  @{ OS = "darwin";  ARCH = "arm64"; EXT = "" },
  @{ OS = "linux";   ARCH = "amd64"; EXT = "" },
  @{ OS = "linux";   ARCH = "arm64"; EXT = "" },
  @{ OS = "windows"; ARCH = "amd64"; EXT = ".exe" }
)

Push-Location $RepoRoot
try {
  New-Item -ItemType Directory -Force -Path $DistDir | Out-Null
  $checksumLines = New-Object System.Collections.Generic.List[string]

  foreach ($t in $targets) {
    $fileName = "agy-doctor_{0}_{1}_{2}{3}" -f $Version, $t.OS, $t.ARCH, $t.EXT
    $out = Join-Path $DistDir $fileName
    Write-Host ("Building {0}/{1} -> {2}" -f $t.OS, $t.ARCH, $out)
    $env:GOOS = $t.OS
    $env:GOARCH = $t.ARCH
    $env:CGO_ENABLED = "0"
    go build -trimpath -ldflags="-s -w -X main.Version=$Version" -o $out "./cmd/agy-doctor"
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    $hash = (Get-FileHash -Path $out -Algorithm SHA256).Hash.ToLowerInvariant()
    $checksumLines.Add(("{0}  {1}" -f $hash, $fileName))
  }

  $sumFile = Join-Path $DistDir "SHA256SUMS.txt"
  [System.IO.File]::WriteAllText($sumFile, ($checksumLines -join "`n") + "`n", (New-Object System.Text.UTF8Encoding($false)))
  Write-Host "`n跨平台五目標編譯完成，並已同步寫入 dist/SHA256SUMS.txt"
} finally {
  Remove-Item Env:GOOS -ErrorAction SilentlyContinue
  Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
  Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
  Pop-Location
}
