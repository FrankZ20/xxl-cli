# xxl 安装脚本（Windows PowerShell）：从 GitHub Releases 下载预编译 exe 并强制校验官方 SHA256，无需安装 Go。
param(
    [string]$Version = "",
    [string]$Mirror = "",
    [switch]$NoMirror,
    [string]$Repo = "",
    [string]$BaseUrl = "",
    [string]$InstallDir = ""
)

$prevErrorAction = $ErrorActionPreference
$ErrorActionPreference = "Stop"

try {
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    } catch {}

    if (-not $Repo) {
        if ($env:XXL_GITHUB_REPO) { $Repo = $env:XXL_GITHUB_REPO } else { $Repo = "FrankZ20/xxl-cli" }
    }
    if (-not $Mirror -and $env:XXL_GITHUB_MIRROR) { $Mirror = $env:XXL_GITHUB_MIRROR }
    if (-not $BaseUrl -and $env:BASE_URL) { $BaseUrl = $env:BASE_URL }
    if (-not $Version -and $env:VERSION) { $Version = $env:VERSION }
    if (-not $InstallDir) {
        if ($env:INSTALL_DIR) { $InstallDir = $env:INSTALL_DIR } else { $InstallDir = Join-Path $env:LOCALAPPDATA "xxl\bin" }
    }

    $arch = "amd64"
    $rawArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    if ($rawArch -eq "ARM64") { $arch = "arm64" }
    $file = "xxl_windows_$arch.zip"

    $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("xxl-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Path $tmp | Out-Null

    function Invoke-DownloadWithFallback {
        param([string]$RawUrl, [string]$OutFile)

        $candidates = @()
        if ($Mirror) {
            $m = $Mirror.TrimEnd("/")
            $candidates += "$m/$RawUrl"
            $candidates += $RawUrl
        } else {
            $candidates += $RawUrl
            if (-not $NoMirror) {
                $candidates += "https://ghfast.top/$RawUrl"
                $candidates += "https://gh-proxy.com/$RawUrl"
            }
        }

        for ($i = 0; $i -lt $candidates.Count; $i++) {
            $u = $candidates[$i]
            if ($i -gt 0) {
                Write-Host "提示: 直连超时或失败，尝试加速镜像下载（将强制校验官方 SHA256）..."
            }
            try {
                Invoke-WebRequest -Uri $u -OutFile $OutFile -UseBasicParsing -TimeoutSec 120
                return
            } catch {
                if ($i -eq ($candidates.Count - 1)) {
                    throw "下载失败: $RawUrl ($_)"
                }
            }
        }
    }

    try {
        $expected = ""
        if ($BaseUrl) {
            $BaseUrl = $BaseUrl.TrimEnd("/")
            if (-not $Version) {
                $latest = Invoke-RestMethod -Uri "$BaseUrl/latest.json" -UseBasicParsing -TimeoutSec 20
                $Version = $latest.version
                if (-not $Version) { throw "读取 latest.json 失败" }
            }
            Write-Host "正在下载 $BaseUrl/$Version/$file ..."
            Invoke-WebRequest -Uri "$BaseUrl/$Version/$file" -OutFile (Join-Path $tmp $file) -UseBasicParsing -TimeoutSec 180
            Invoke-WebRequest -Uri "$BaseUrl/$Version/checksums.txt" -OutFile (Join-Path $tmp "checksums.txt") -UseBasicParsing -TimeoutSec 30
            $expected = (Get-Content (Join-Path $tmp "checksums.txt") |
                Where-Object { $_ -match "[ \t]\*?$([regex]::Escape($file))$" } |
                ForEach-Object { ($_ -split '\s+')[0] } |
                Select-Object -First 1)
        } else {
            if ($Version) {
                if (-not $Version.StartsWith("v")) { $Version = "v$Version" }
                $apiUrl = "https://api.github.com/repos/$Repo/releases/tags/$Version"
            } else {
                $apiUrl = "https://api.github.com/repos/$Repo/releases/latest"
            }

            $headers = @{
                "Accept"     = "application/vnd.github+json"
                "User-Agent" = "xxl-cli-installer"
            }
            $rel = Invoke-RestMethod -Uri $apiUrl -Headers $headers -UseBasicParsing -TimeoutSec 20
            $Version = $rel.tag_name
            if (-not $Version) { throw "未解析到 Release 版本号" }

            $asset = $rel.assets | Where-Object { $_.name -eq $file } | Select-Object -First 1
            if (-not $asset) { throw "Release $Version 中没有找到 $file" }

            if ($asset.digest -and $asset.digest.ToLower().StartsWith("sha256:")) {
                $expected = $asset.digest.Substring(7).ToLower()
            }

            Write-Host "正在下载 xxl $Version (windows/$arch) ..."
            Invoke-DownloadWithFallback -RawUrl $asset.browser_download_url -OutFile (Join-Path $tmp $file)

            if (-not $expected) {
                # 安全约束：checksums.txt 仅允许直连 GitHub 官方获取，禁止通过第三方镜像下载校验文件
                $csAsset = $rel.assets | Where-Object { $_.name -eq "checksums.txt" } | Select-Object -First 1
                if (-not $csAsset) { throw "Release $Version 未提供官方 SHA256 摘要或 checksums.txt" }
                Invoke-WebRequest -Uri $csAsset.browser_download_url -OutFile (Join-Path $tmp "checksums.txt") -UseBasicParsing -TimeoutSec 30
                $expected = (Get-Content (Join-Path $tmp "checksums.txt") |
                    Where-Object { $_ -match "[ \t]\*?$([regex]::Escape($file))$" } |
                    ForEach-Object { ($_ -split '\s+')[0] } |
                    Select-Object -First 1)
            }
        }

        if (-not $expected) { throw "未能获取 $file 的 SHA256 校验值" }
        $actual = (Get-FileHash (Join-Path $tmp $file) -Algorithm SHA256).Hash.ToLower()
        if ($actual -ne $expected.ToLower()) {
            throw "SHA256 校验失败：期望 $expected，实际 $actual"
        }

        Expand-Archive -Path (Join-Path $tmp $file) -DestinationPath $tmp -Force
        New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
        Copy-Item (Join-Path $tmp "xxl.exe") (Join-Path $InstallDir "xxl.exe") -Force

        $normTarget = $InstallDir.Trim().TrimEnd("\").ToLowerInvariant()
        $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
        $entries = @()
        if ($userPath) {
            $entries = $userPath -split ';' | Where-Object { $_.Trim() -ne "" }
        }
        $exists = $false
        foreach ($e in $entries) {
            if ($e.Trim().TrimEnd("\").ToLowerInvariant() -eq $normTarget) {
                $exists = $true
                break
            }
        }
        if (-not $exists) {
            $entries += $InstallDir
            [Environment]::SetEnvironmentVariable("Path", ($entries -join ';'), "User")
            Write-Host "已将 $InstallDir 加入当前用户 PATH，重新打开终端后生效"
        }

        Write-Host "已安装 xxl $Version 到 $InstallDir\xxl.exe"
        & (Join-Path $InstallDir "xxl.exe") version
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }
} finally {
    $ErrorActionPreference = $prevErrorAction
}
