# ============================================================================
# deploy/scripts/install/install.ps1 - Windows 全新安装包装脚本
# 
# 功能：统一入口，调用 installer 执行全新安装
# 
# 使用方法：
#   .\install.ps1 -Mode lite -SkipPrompt
#   .\install.ps1 -Mode full
#   .\install.ps1 -Action uninstall
#   .\install.ps1 -Action uninstall -Purge
# 
# 注意：
#   - 本脚本是 installer 的包装器，简化调用路径
#   - 所有参数透传给 installer
#   - Linux/macOS 用户请使用 install.sh
# ============================================================================

[CmdletBinding()]
param(
    [Parameter(Position=0)]
    [ValidateSet('install', 'uninstall')]
    [string]$Action = 'install',
    
    [Parameter()]
    [ValidateSet('lite', 'full', '')]
    [string]$Mode = '',
    
    [Parameter()]
    [switch]$SkipPrompt,
    
    [Parameter()]
    [switch]$Purge,
    
    [Parameter()]
    [string]$Dir = '',
    
    [Parameter()]
    [string]$MasterUrl = 'https://llm.kxpms.cn',
    
    [Parameter()]
    [switch]$SkipActivation,
    
    [Parameter()]
    [switch]$FreshConfig
)

$ErrorActionPreference = 'Stop'

# ========== 配置 ==========
$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot = Resolve-Path (Join-Path $ScriptDir "..\..\..") | Select-Object -ExpandProperty Path
$InstallerDir = Join-Path $RepoRoot "installer"
$InstallerBin = Join-Path $InstallerDir "bin\llm-gw-installer.exe"

# ========== 颜色输出 ==========
function Write-Info {
    param([string]$Message)
    Write-Host "[install.ps1] " -ForegroundColor Blue -NoNewline
    Write-Host $Message
}

function Write-Ok {
    param([string]$Message)
    Write-Host "  ✓ " -ForegroundColor Green -NoNewline
    Write-Host $Message
}

function Write-Warn {
    param([string]$Message)
    Write-Host "  ⚠ " -ForegroundColor Yellow -NoNewline
    Write-Host $Message
}

function Write-Error-Custom {
    param([string]$Message)
    Write-Host "  ✗ " -ForegroundColor Red -NoNewline
    Write-Host $Message
}

# ========== 检查 installer ==========
function Test-Installer {
    if (Test-Path $InstallerBin) {
        Write-Ok "找到 installer: $InstallerBin"
        return $true
    }
    
    Write-Warn "installer 二进制不存在，尝试编译..."
    
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        Write-Error-Custom "Go 未安装，无法编译 installer"
        Write-Error-Custom "请先安装 Go 或使用预编译的二进制"
        return $false
    }
    
    Write-Info "编译 installer..."
    Push-Location $InstallerDir
    try {
        $env:CGO_ENABLED = '0'
        & go build -o $InstallerBin ./cmd/llm-gw-installer
        if ($LASTEXITCODE -ne 0) {
            Write-Error-Custom "编译失败"
            return $false
        }
        Write-Ok "编译成功"
        return $true
    } finally {
        Pop-Location
    }
}

# ========== 主函数 ==========
function Main {
    Write-Info "=========================================="
    Write-Info "LLM Gateway 全新安装"
    Write-Info "=========================================="
    Write-Info ""
    Write-Info "仓库根目录: $RepoRoot"
    Write-Info "Installer 目录: $InstallerDir"
    Write-Info ""
    
    # 检查 installer
    if (-not (Test-Installer)) {
        exit 1
    }
    
    # 构建参数
    $args = @()
    $args += $Action
    
    if ($Mode) {
        $args += '--mode'
        $args += $Mode
    }
    
    if ($SkipPrompt) {
        $args += '--skip-prompt'
    }
    
    if ($Dir) {
        $args += '--dir'
        $args += $Dir
    }
    
    if ($MasterUrl -and $Action -eq 'install') {
        $args += '--master-url'
        $args += $MasterUrl
    }
    
    if ($SkipActivation) {
        $args += '--skip-activation'
    }
    
    if ($FreshConfig) {
        $args += '--fresh-config'
    }
    
    if ($Purge -and $Action -eq 'uninstall') {
        $args += '--purge'
    }
    
    # 透传所有参数给 installer
    Write-Info "执行 installer..."
    Write-Info "命令: $InstallerBin $($args -join ' ')"
    Write-Info ""
    
    & $InstallerBin @args
    $exitCode = $LASTEXITCODE
    
    Write-Info ""
    if ($exitCode -eq 0) {
        Write-Ok "✅ 操作完成"
    } else {
        Write-Error-Custom "❌ 操作失败，退出码: $exitCode"
    }
    
    exit $exitCode
}

# 运行主函数
Main
