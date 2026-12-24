# TreeAgent 一行安装（Windows x64）：
#   irm https://update.tree.xcrong.me/install.ps1 | iex
# 脚本与产物都走自建镜像 update.tree.xcrong.me（Cloudflare Worker 边缘缓存，workers/tree-update），
# 镜像不可用时自动回退 GitHub 直连。
# 装出来的命令名是 ta（release 资产仍叫 tree-windows-amd64.exe），避开系统自带的 tree 命令。
# 可选环境变量：TREE_INSTALL_DIR 指定安装目录（默认 %LOCALAPPDATA%\Programs\tree）。
# 整体包在 &{} 里：iex 下不污染会话变量，且出错用 throw（exit 会在 iex 场景关掉用户终端）。
& {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue'
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

  if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') {
    throw "当前架构 $env:PROCESSOR_ARCHITECTURE 暂无预编译产物（仅支持 windows-amd64）"
  }

  $mirror = 'https://update.tree.xcrong.me/download/latest'
  $base = 'https://github.com/xcrong/tree/releases/latest/download'
  $asset = 'tree-windows-amd64.exe'
  $dir = if ($env:TREE_INSTALL_DIR) { $env:TREE_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\tree' }
  $tmp = Join-Path ([IO.Path]::GetTempPath()) ('tree-install-' + [guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Force -Path $dir, $tmp | Out-Null

  # 先打自建镜像（同域代理 + 边缘缓存），失败回退 GitHub 直连。
  function Get-Asset($name, $out) {
    try { Invoke-WebRequest -Uri "$mirror/$name" -OutFile $out -UseBasicParsing }
    catch { Invoke-WebRequest -Uri "$base/$name" -OutFile $out -UseBasicParsing }
  }

  try {
    Write-Host "→ 下载 $asset（latest release）"
    $exe = Join-Path $tmp $asset
    Get-Asset $asset $exe

    # checksums.txt 有则必验（与内置 updater 同口径），旧 release 无此资产则跳过。
    $sums = Join-Path $tmp 'checksums.txt'
    try {
      Get-Asset 'checksums.txt' $sums
    } catch {
      $sums = $null
    }
    if ($sums) {
      $want = (Get-Content $sums | ForEach-Object {
          $f = ($_ -split '\s+') | Where-Object { $_ }
          if ($f.Count -ge 2 -and ($f[1] -eq $asset -or $f[1] -eq "*$asset")) { $f[0].ToLower() }
        } | Select-Object -First 1)
      if ($want) {
        $got = (Get-FileHash -Algorithm SHA256 -Path $exe).Hash.ToLower()
        if ($got -ne $want) { throw "$asset 校验和不匹配（期望 $want，实际 $got）" }
      }
    }

    $dest = Join-Path $dir 'ta.exe'
    try {
      Copy-Item -Path $exe -Destination $dest -Force
    } catch {
      throw "无法覆盖 $dest（可能 ta.exe 正在运行，请先从托盘退出后重试）：$($_.Exception.Message)"
    }

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $entries = @()
    if ($userPath) { $entries = $userPath -split ';' | Where-Object { $_ } }
    if ($entries -notcontains $dir) {
      [Environment]::SetEnvironmentVariable('Path', (@($entries) + $dir) -join ';', 'User')
      Write-Host "已把 $dir 加入用户 PATH（重开终端生效）"
    }
    if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }

    $ver = (& $dest --version 2>$null | Out-String).Trim()
    if ($ver) { Write-Host "✓ 已安装：$dest（$ver）" } else { Write-Host "✓ 已安装：$dest" }
    Write-Host "下一步：ta tray（桌面托盘）或 ta web --open（headless），首次使用先写 %USERPROFILE%\.config\tree\config.toml"
  } finally {
    Remove-Item -Recurse -Force -Path $tmp -ErrorAction SilentlyContinue
  }
}
