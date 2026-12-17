<#
.SYNOPSIS
  모든 도구의 설치 파일을 dist\ 에 만든다 (PowerShell 7, Windows).

.DESCRIPTION
  .\packaging\build.ps1 [-Version 0.3.0] [-Tool mysqltop,mongodbtop]

  - <도구>-<버전>-x64.msi                     Windows x64
  - <도구>-<버전>-1.x86_64.rpm, .aarch64.rpm  Linux (정적 실행 파일이라 배포판과 무관)
  - dbtop-<버전>-<OS>-<CPU>.tar.gz            macOS, Linux (고른 도구를 모두 담는다)
  - SHA256SUMS

  필요: Go, .NET 6 이상 런타임 (WiX 실행용), 인터넷 (NuGet, Go 모듈). Docker와 rpmbuild는 필요 없다.
  WiX는 build\tools 에, nfpm은 Go 모듈 캐시에 받으며 시스템에 설치하지 않는다.
#>
[CmdletBinding()]
param(
    [ValidatePattern('^\d+\.\d+\.\d+$')][string]$Version = "0.3.0",
    [string[]]$Tool = @("postgresqltop", "mssqltop", "mysqltop", "mongodbtop", "oracletop"),
    [string]$WixVersion = "5.0.2",
    [string]$NfpmVersion = "v2.49.2"
)
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"

# UpgradeCode, PathGuid는 이미 설치된 버전을 찾는 값이므로 절대 바꾸지 않는다.
# License는 실행 파일에 들어가는 모듈의 라이선스까지 합친 것이다 (아래에서 전문을 모은다).
$tools = @{
    postgresqltop = @{
        Upgrade = "587CA32C-DB6B-4453-81AD-CA7E66A2C7DA"; Path = "7C51562F-AB29-44ED-9AAE-104E35A8ABBE"
        Product = "PostgreSQL"; Note = ""; License = "MIT AND Apache-2.0 AND BSD-2-Clause AND BSD-3-Clause"
        About = "running queries (cancel / terminate), open transactions, blocking chains, wait events, buffers / WAL, replication, table I/O, pg_stat_statements, databases, vacuum and an all-servers overview. libpq is not needed."
    }
    mssqltop = @{
        Upgrade = "5B8E2C1A-7F3D-4E96-A0C4-9D2B61F48E37"; Path = "C3A7E5D2-91B4-4F0A-8E6C-2D7F13B9A5E4"
        Product = "Microsoft SQL Server"; Note = ""; License = "MIT AND Apache-2.0 AND BSD-2-Clause AND BSD-3-Clause"
        About = "running requests (with KILL), open transactions, blocking chains, wait statistics, memory, Always On replicas, file I/O, top queries, databases and an all-servers overview. An ODBC driver is not needed."
    }
    mysqltop = @{
        Upgrade = "5313A3E5-D7DB-42E1-8057-DBABC4D0C8B9"; Path = "28824582-C66B-4A7F-BA5C-5953F290220E"
        Product = "MySQL and MariaDB"; Note = ""; License = "MIT AND Apache-2.0 AND BSD-2-Clause AND BSD-3-Clause AND MPL-2.0"
        About = "processlist (with KILL), InnoDB transactions, lock-wait chains, the latest deadlock, commands, wait events, buffer pool, file I/O, replication, statement digests, schema sizes, users and an all-servers overview."
    }
    mongodbtop = @{
        Upgrade = "D0F7C949-16C8-4534-B742-AF680E436809"; Path = "6E0B4F8C-2F0B-4C55-9C1E-3E7B0E5D2A11"
        Product = "MongoDB"; Note = " Unrelated to MongoDB's mongotop."; License = "MIT AND Apache-2.0 AND BSD-2-Clause AND BSD-3-Clause"
        About = "running operations (with kill), transactions, lock waits, command rates, WiredTiger cache, replication, collection activity and an all-servers overview. Unrelated to the mongotop tool and does not conflict with it."
    }
    oracletop = @{
        Upgrade = "C590D6E8-78E9-459E-8650-7A333AA032D1"; Path = "50720CF2-F05A-4E43-A6E8-85F4A27B71DD"
        Product = "Oracle Database"; Note = ""; License = "MIT AND Apache-2.0 AND BSD-2-Clause AND BSD-3-Clause"
        About = "active sessions (kill / cancel SQL), open transactions, blocking chains, wait events, SGA / PGA / redo, Data Guard, file I/O, top SQL, tablespaces and an all-servers overview. Oracle Client is not needed, and Diagnostics Pack views are not used."
    }
}

function Say($m) { Write-Host "==> $m" }
function Invoke-Native([string]$Exe, [string[]]$Arguments) {
    & $Exe @Arguments
    if ($LASTEXITCODE) { throw "$Exe $($Arguments -join ' ') failed (exit $LASTEXITCODE)" }
}
function Write-Text([string]$Path, [string]$Text, [string]$Eol = "`n") {
    [IO.File]::WriteAllText($Path, ($Text -replace "`r`n", "`n" -replace "`n", $Eol)) # UTF-8, BOM 없음
}

$root  = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$build = Join-Path $root "build"
$dist  = Join-Path $root "dist"
foreach ($t in $Tool) { if (-not $tools.ContainsKey($t)) { throw "unknown tool: $t" } }
New-Item -ItemType Directory -Force $build, $dist | Out-Null

Say "building executables $Version"
& (Join-Path $root "build.ps1") -Version $Version | Out-Null

# 실행 파일에 들어간 모듈의 라이선스 전문. 배포할 때 함께 줘야 한다.
function Get-Notices([string]$Name, [string]$Os, [string]$Arch) {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $Os, $Arch, "0"
    try {
        $mods = go list -C $root -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' "./cmd/$Name" | Where-Object { $_ } | Sort-Object -Unique
        if ($LASTEXITCODE) { throw "go list failed: $Name" }
    } finally { $env:GOOS = $env:GOARCH = $env:CGO_ENABLED = $null }
    $out = [Text.StringBuilder]::new("$Name includes the following software.`n")
    $goRoot = go env GOROOT
    foreach ($m in @("Go standard library|$(go env GOVERSION)|$goRoot") + $mods) {
        $path, $ver, $dir = $m -split '\|'
        $files = @(Get-ChildItem $dir -File | Where-Object Name -Match '^(LICEN[SC]E|COPYING|NOTICE|PATENTS)')
        if (-not $files) { throw "no license file in $path $ver" }
        $src = $path -match '/' ? "https://pkg.go.dev/$path@$ver" : "https://go.dev/dl/"
        [void]$out.Append("`n$('=' * 78)`n$path $ver`nSource: $src`n$('=' * 78)`n")
        foreach ($f in $files) { [void]$out.Append("`n" + (Get-Content -Raw $f.FullName).Trim() + "`n") }
    }
    return $out.ToString()
}

function Get-Readme([string]$Name, [bool]$Windows) {
    $ini = $Windows ? "Copy-Item `"C:\Program Files\$Name\$Name.ini.example`" ~\.$Name.ini" : "cp /usr/share/doc/$Name/$Name.ini.example ~/.$Name.ini"
    $remove = $Windows ? "설정 > 앱 > 설치된 앱에서 $Name 을 제거합니다." : "sudo dnf remove $Name"
    return @"
$Name $Version - innotop 스타일 실시간 모니터 ($($tools[$Name].Product))

실행 파일 하나로 동작하며 DB 클라이언트가 필요 없습니다.

실행        새 터미널에서  $Name
옵션        $Name --help   (화면 안에서는 ? 키)
서버 목록   $ini
            편집한 뒤  $Name --list
제거        $remove

사용법: https://github.com/bylee5/dbtop
"@ + "`n"
}

# WiX (NuGet 패키지를 받아 .NET 런타임으로 실행) ------------------------------
function Get-NuGet([string]$Id, [string]$Ver) {
    $dir = Join-Path $build "tools\$Id.$Ver"
    if (-not (Test-Path $dir)) {
        $lid, $pkg = $Id.ToLowerInvariant(), "$dir.zip"
        New-Item -ItemType Directory -Force (Split-Path $dir) | Out-Null
        Say "downloading $Id $Ver"
        Invoke-WebRequest "https://api.nuget.org/v3-flatcontainer/$lid/$Ver/$lid.$Ver.nupkg" -OutFile $pkg
        Expand-Archive $pkg $dir
        Remove-Item $pkg
    }
    return $dir
}
if (-not (Get-Command dotnet -ErrorAction SilentlyContinue)) { throw ".NET runtime (dotnet) is required to run WiX: winget install Microsoft.DotNet.Runtime.8" }
$wixDll = Get-ChildItem (Get-NuGet "wix" $WixVersion) -Recurse -Filter wix.dll | Select-Object -First 1
$uiExt  = Get-ChildItem (Get-NuGet "WixToolset.UI.wixext" $WixVersion) -Recurse -Filter WixToolset.UI.wixext.dll | Select-Object -First 1
$env:DOTNET_ROLL_FORWARD = "Major" # WiX 5는 net6.0 대상: 더 새 런타임에서도 실행

# 설치 화면의 라이선스 (RTF)
$rtf = Join-Path $build "license.rtf"
$body = (Get-Content (Join-Path $root "LICENSE")) | ForEach-Object { ($_ -replace '([\\{}])', '\$1') + '\par' }
Set-Content $rtf -Encoding ascii -Value ("{\rtf1\ansi\deff0{\fonttbl{\f0 Arial;}}\f0\fs18`r`n" + ($body -join "`r`n") + "`r`n}")

$made = @()
foreach ($name in $Tool) {
    $t = $tools[$name]
    $summary = "innotop-style real-time monitor for $($t.Product)"
    $ini = Get-Content -Raw (Join-Path $PSScriptRoot "ini\$name.ini.example")
    $license = Get-Content -Raw (Join-Path $root "LICENSE")

    # --- MSI ---
    $app = Join-Path $build "msi\$name"
    if (Test-Path $app) { Remove-Item -Recurse -Force $app }
    New-Item -ItemType Directory $app | Out-Null
    Copy-Item (Join-Path $root "bin\$name-windows-amd64.exe") (Join-Path $app "$name.exe")
    Write-Text "$app\LICENSE.txt" $license "`r`n"
    Write-Text "$app\THIRD_PARTY_LICENSES.txt" (Get-Notices $name windows amd64) "`r`n"
    Write-Text "$app\README.txt" (Get-Readme $name $true) "`r`n"
    Write-Text "$app\$name.ini.example" $ini "`r`n"
    $msi = Join-Path $dist "$name-$Version-x64.msi"
    Say (Split-Path -Leaf $msi)
    Invoke-Native dotnet @(
        $wixDll.FullName, "build", "-nologo", "-arch", "x64", "-pdbtype", "none", "-ext", $uiExt.FullName,
        "-d", "Name=$name", "-d", "Version=$Version", "-d", "Summary=$summary", "-d", "Comments=Run '$name' in a new terminal.$($t.Note)",
        "-d", "UpgradeCode=$($t.Upgrade)", "-d", "PathGuid=$($t.Path)", "-d", "AppDir=$app", "-d", "LicenseRtf=$rtf",
        "-intermediatefolder", (Join-Path $build "wixobj\$name"), "-o", $msi, (Join-Path $PSScriptRoot "package.wxs"))
    $made += $msi

    # --- RPM ---
    foreach ($arch in "amd64", "arm64") {
        $stage = Join-Path $build "rpm\$name-$arch"
        New-Item -ItemType Directory -Force $stage | Out-Null
        Write-Text "$stage\LICENSE" $license
        Write-Text "$stage\THIRD_PARTY_LICENSES" (Get-Notices $name linux $arch)
        Write-Text "$stage\README" (Get-Readme $name $false)
        Write-Text "$stage\ini" $ini
        $s = $stage -replace '\\', '/'
        $file = { param($src, $dst, $mode, $type) @{ src = $src; dst = $dst; type = $type; file_info = @{ mode = $mode; owner = "root"; group = "root" } } }
        # JSON은 YAML이기도 하다. 8진수 권한은 10진수로 적는다 (493 = 0755, 420 = 0644).
        $conf = @{
            name = $name; arch = $arch; platform = "linux"; version = $Version; release = "1"; vendor = "bylee5"; maintainer = "bylee5"
            homepage = "https://github.com/bylee5/dbtop"; license = $t.License; description = "$summary`n$name shows $($t.About)"
            rpm = @{ summary = $summary; compression = "gzip" }
            contents = @(
                (& $file "$($root -replace '\\', '/')/bin/$name-linux-$arch" "/usr/bin/$name" 493 "file"),
                (& $file "$s/README" "/usr/share/doc/$name/README" 420 "doc"),
                (& $file "$s/ini" "/usr/share/doc/$name/$name.ini.example" 420 "doc"),
                (& $file "$s/LICENSE" "/usr/share/licenses/$name/LICENSE" 420 "license"),
                (& $file "$s/THIRD_PARTY_LICENSES" "/usr/share/licenses/$name/THIRD_PARTY_LICENSES" 420 "license"))
        }
        Write-Text "$stage\nfpm.yaml" ($conf | ConvertTo-Json -Depth 6)
        $rpm = Join-Path $dist "$name-$Version-1.$($arch -eq 'amd64' ? 'x86_64' : 'aarch64').rpm"
        Say (Split-Path -Leaf $rpm)
        Invoke-Native go @("run", "github.com/goreleaser/nfpm/v2/cmd/nfpm@$NfpmVersion", "package", "-f", "$stage\nfpm.yaml", "-p", "rpm", "-t", $rpm)
        $made += $rpm
    }
}

# --- tar.gz (macOS, RPM을 쓰지 않는 Linux) ---
foreach ($target in "darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64") {
    $os, $arch = $target -split "-"
    $dir = Join-Path $build "tar\$target"
    New-Item -ItemType Directory -Force $dir | Out-Null
    $files = @("$(Join-Path $root LICENSE)=LICENSE", "$(Join-Path $root README.md)=README.md")
    foreach ($name in $Tool) {
        Write-Text "$dir\$name.licenses" (Get-Notices $name $os $arch)
        $files += "$(Join-Path $root "bin\$name-$target")=${name}:x", "$(Join-Path $PSScriptRoot "ini\$name.ini.example")=$name.ini.example",
            "$dir\$name.licenses=licenses/$name-THIRD_PARTY_LICENSES"
    }
    $tgz = Join-Path $dist "dbtop-$Version-$target.tar.gz"
    Say (Split-Path -Leaf $tgz)
    Invoke-Native go (@("run", "-C", $root, "./packaging/archive", $tgz, "dbtop-$Version") + $files)
    $made += $tgz
}

$sums = Get-ChildItem $dist -File | Where-Object Extension -In ".msi", ".rpm", ".gz" | Sort-Object Name |
    ForEach-Object { "$((Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower())  $($_.Name)" }
Write-Text (Join-Path $dist "SHA256SUMS") (($sums -join "`n") + "`n")
$made | ForEach-Object { Get-Item $_ } | Select-Object Name, @{ n = "MB"; e = { [math]::Round($_.Length / 1MB, 1) } }
