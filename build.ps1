# Windows / Linux / macOS 실행 파일을 bin\ 에 만든다 (CGO 없이 크로스 컴파일, PowerShell 7).
#   .\build.ps1 [-Version 0.3.0]
param([string]$Version = "0.3.0")
$ErrorActionPreference = "Stop"
$saved = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
Push-Location $PSScriptRoot
try {
    $env:CGO_ENABLED = "0"
    foreach ($tool in @{ postgresqltop = "pg"; mssqltop = "mssql"; mysqltop = "mysql"; mongodbtop = "mongo"; oracletop = "oracle" }.GetEnumerator()) {
        foreach ($t in "windows/amd64", "linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64") {
            $env:GOOS, $env:GOARCH = $t -split "/"
            $ext = $env:GOOS -eq "windows" ? ".exe" : ""
            $out = "bin/$($tool.Key)-$($env:GOOS)-$($env:GOARCH)$ext"
            go build -trimpath -ldflags "-s -w -X dbtop/internal/$($tool.Value).Version=$Version" -o $out "./cmd/$($tool.Key)"
            if ($LASTEXITCODE) { throw "build failed: $($tool.Key) $t" }
            $out
        }
    }
} finally {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $saved
    Pop-Location
}
