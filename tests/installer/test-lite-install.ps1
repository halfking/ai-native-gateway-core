# LLM Gateway Lite 模式安装测试脚本
# 功能：验证 lite 模式的完整安装/更新/卸载流程

$ErrorActionPreference = 'Stop'

# ========== 配置 ==========
$TestRoot = "C:\temp\llm-gw-test-$(Get-Date -Format 'yyyyMMdd-HHmmss')"
$InstallerBin = Join-Path $PSScriptRoot "..\..\installer\bin\llm-gw-installer.exe"
$RepoRoot = Join-Path $PSScriptRoot "..\..\"

# ========== 工具函数 ==========
function Write-TestStep {
    param([string]$Message)
    Write-Host ""
    Write-Host "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" -ForegroundColor Cyan
    Write-Host "▶ $Message" -ForegroundColor Cyan
    Write-Host "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" -ForegroundColor Cyan
}

function Write-TestPass {
    param([string]$Message)
    Write-Host "✅ PASS: $Message" -ForegroundColor Green
}

function Write-TestFail {
    param([string]$Message)
    Write-Host "❌ FAIL: $Message" -ForegroundColor Red
}

function Assert-Equal {
    param(
        [string]$Actual,
        [string]$Expected,
        [string]$TestName
    )
    if ($Actual -eq $Expected) {
        Write-TestPass $TestName
    } else {
        Write-TestFail "$TestName (Expected: $Expected, Actual: $Actual)"
        throw "Assertion failed"
    }
}

function Assert-FileExists {
    param([string]$Path, [string]$TestName)
    if (Test-Path $Path) {
        Write-TestPass $TestName
    } else {
        Write-TestFail "$TestName (File not found: $Path)"
        throw "File not found"
    }
}

function Assert-FileNotExists {
    param([string]$Path, [string]$TestName)
    if (-not (Test-Path $Path)) {
        Write-TestPass $TestName
    } else {
        Write-TestFail "$TestName (File should not exist: $Path)"
        throw "File should not exist"
    }
}

function Assert-ContainerRunning {
    param([string]$Name, [string]$TestName)
    $container = docker ps --filter "name=$Name" --format "{{.Names}}"
    if ($container -eq $Name) {
        Write-TestPass $TestName
    } else {
        Write-TestFail "$TestName (Container not running: $Name)"
        throw "Container not running"
    }
}

function Assert-ContainerNotRunning {
    param([string]$Name, [string]$TestName)
    $container = docker ps --filter "name=$Name" --format "{{.Names}}"
    if ($container -ne $Name) {
        Write-TestPass $TestName
    } else {
        Write-TestFail "$TestName (Container should not be running: $Name)"
        throw "Container should not be running"
    }
}

function Assert-EnvVariable {
    param(
        [string]$EnvFile,
        [string]$Key,
        [string]$ExpectedValue,
        [string]$TestName
    )
    $content = Get-Content $EnvFile -Raw
    $pattern = "^$Key=(.*)$"
    if ($content -match $pattern) {
        $value = $Matches[1]
        if ($value -eq $ExpectedValue) {
            Write-TestPass $TestName
        } else {
            Write-TestFail "$TestName (Expected: $ExpectedValue, Actual: $value)"
            throw "Env variable mismatch"
        }
    } else {
        Write-TestFail "$TestName (Key not found: $Key)"
        throw "Env variable not found"
    }
}

function Cleanup-TestEnv {
    Write-TestStep "清理测试环境"
    
    # 停止所有测试容器
    $containers = @("kx-llm-gateway-go", "kx-citus", "kx-redis")
    foreach ($name in $containers) {
        $existing = docker ps -a --filter "name=$name" --format "{{.Names}}"
        if ($existing -eq $name) {
            Write-Host "停止并删除容器: $name"
            docker stop $name 2>&1 | Out-Null
            docker rm $name 2>&1 | Out-Null
        }
    }
    
    # 删除测试目录
    if (Test-Path $TestRoot) {
        Write-Host "删除测试目录: $TestRoot"
        Remove-Item -Path $TestRoot -Recurse -Force
    }
}

# ========== 测试场景 ==========

function Test-BuildInstaller {
    Write-TestStep "场景 0：编译 installer"
    
    Push-Location (Join-Path $RepoRoot "installer")
    try {
        Write-Host "编译 installer..."
        $env:CGO_ENABLED = "0"
        & go build -o $InstallerBin ./cmd/llm-gw-installer
        if ($LASTEXITCODE -ne 0) {
            throw "编译失败"
        }
        
        Assert-FileExists $InstallerBin "installer 二进制已生成"
        
        # 验证版本
        $version = & $InstallerBin version 2>&1 | Out-String
        Write-Host "Installer 版本信息:"
        Write-Host $version
    } finally {
        Pop-Location
    }
}

function Test-LiteFreshInstall {
    Write-TestStep "场景 A：Lite 模式全新安装"
    
    # 准备测试目录
    New-Item -ItemType Directory -Path $TestRoot -Force | Out-Null
    Push-Location $TestRoot
    
    try {
        # 执行安装
        Write-Host "执行 lite 模式安装..."
        & $InstallerBin install --mode lite --skip-prompt --dir . --master-url "https://llm.kxpms.cn" --skip-activation
        
        if ($LASTEXITCODE -ne 0) {
            throw "安装失败，退出码: $LASTEXITCODE"
        }
        
        # 验证文件
        Assert-FileExists ".\.env" "配置文件已生成"
        Assert-FileExists ".\compose.yml" "Docker Compose 文件已生成"
        
        # 验证 .env 内容
        Assert-EnvVariable ".\.env" "LLM_GATEWAY_STORAGE_MODE" "lite" ".env 包含正确的 STORAGE_MODE"
        
        # 验证容器
        Start-Sleep -Seconds 10  # 等待容器启动
        Assert-ContainerRunning "kx-llm-gateway-go" "Gateway 容器正在运行"
        Assert-ContainerNotRunning "kx-citus" "Citus 容器未运行（lite 模式）"
        Assert-ContainerNotRunning "kx-redis" "Redis 容器未运行（lite 模式）"
        
        # 验证 compose.yml 内容
        $composeContent = Get-Content ".\compose.yml" -Raw
        if ($composeContent -notmatch "citus:") {
            Write-TestPass "compose.yml 不包含 citus 服务"
        } else {
            Write-TestFail "compose.yml 仍包含 citus 服务"
            throw "compose.yml validation failed"
        }
        
        # 验证健康检查
        Write-Host "等待健康检查..."
        Start-Sleep -Seconds 15
        
        try {
            $response = Invoke-WebRequest -Uri "http://localhost:8781/healthz" -UseBasicParsing -TimeoutSec 5
            if ($response.StatusCode -eq 200) {
                Write-TestPass "健康检查端点返回 200"
            } else {
                Write-TestFail "健康检查端点返回 $($response.StatusCode)"
            }
        } catch {
            Write-TestFail "健康检查端点无法访问: $_"
        }
        
    } finally {
        Pop-Location
    }
}

function Test-LiteUpdateWithConfigPreserve {
    Write-TestStep "场景 B：Lite 模式更新安装（保留配置）"
    
    Push-Location $TestRoot
    
    try {
        # 修改 .env 添加自定义键
        $customKey = "TEST_CUSTOM_KEY=preserve-this-value-123"
        Add-Content -Path ".\.env" -Value $customKey
        
        Write-Host "添加自定义配置: $customKey"
        
        # 再次安装（不带 --fresh-config）
        Write-Host "执行更新安装..."
        & $InstallerBin install --mode lite --skip-prompt --dir . --master-url "https://llm.kxpms.cn" --skip-activation
        
        if ($LASTEXITCODE -ne 0) {
            throw "更新安装失败，退出码: $LASTEXITCODE"
        }
        
        # 验证自定义键未被覆盖
        $envContent = Get-Content ".\.env" -Raw
        if ($envContent -match "TEST_CUSTOM_KEY=preserve-this-value-123") {
            Write-TestPass "自定义配置已保留"
        } else {
            Write-TestFail "自定义配置被覆盖"
            throw "Config preservation failed"
        }
        
        # 验证容器仍在运行
        Assert-ContainerRunning "kx-llm-gateway-go" "Gateway 容器仍在运行"
        
    } finally {
        Pop-Location
    }
}

function Test-UninstallPreserveData {
    Write-TestStep "场景 C：卸载（保留数据）"
    
    Push-Location $TestRoot
    
    try {
        # 创建一些测试数据
        $testFile = ".\attachments\test-file.txt"
        New-Item -ItemType File -Path $testFile -Force | Out-Null
        "Test data" | Out-File -FilePath $testFile
        
        # 执行卸载（不带 --purge）
        Write-Host "执行卸载（保留数据）..."
        & $InstallerBin uninstall
        
        if ($LASTEXITCODE -ne 0) {
            throw "卸载失败，退出码: $LASTEXITCODE"
        }
        
        # 验证容器已停止
        Assert-ContainerNotRunning "kx-llm-gateway-go" "Gateway 容器已停止"
        
        # 验证数据文件仍存在
        Assert-FileExists ".\.env" ".env 文件已保留"
        Assert-FileExists ".\attachments\test-file.txt" "附件数据已保留"
        
    } finally {
        Pop-Location
    }
}

function Test-UninstallPurge {
    Write-TestStep "场景 D：卸载（彻底清理）"
    
    Push-Location $TestRoot
    
    try {
        # 重新安装
        Write-Host "重新安装以测试 --purge..."
        & $InstallerBin install --mode lite --skip-prompt --dir . --master-url "https://llm.kxpms.cn" --skip-activation
        Start-Sleep -Seconds 10
        
        # 执行彻底卸载
        Write-Host "执行卸载（彻底清理）..."
        & $InstallerBin uninstall --purge
        
        if ($LASTEXITCODE -ne 0) {
            throw "彻底卸载失败，退出码: $LASTEXITCODE"
        }
        
        # 验证容器已停止
        Assert-ContainerNotRunning "kx-llm-gateway-go" "Gateway 容器已停止"
        
        # 验证数据已删除
        Assert-FileNotExists ".\.env" ".env 文件已删除"
        Assert-FileNotExists ".\db\data" "db/data 目录已删除"
        Assert-FileNotExists ".\redis\data" "redis/data 目录已删除"
        Assert-FileNotExists ".\attachments" "attachments 目录已删除"
        
    } finally {
        Pop-Location
    }
}

# ========== 主流程 ==========

try {
    Write-Host "========================================"
    Write-Host "LLM Gateway Lite 模式安装测试套件"
    Write-Host "========================================"
    Write-Host ""
    Write-Host "测试目录: $TestRoot"
    Write-Host "Installer: $InstallerBin"
    Write-Host ""
    
    # 执行测试
    Test-BuildInstaller
    Test-LiteFreshInstall
    Test-LiteUpdateWithConfigPreserve
    Test-UninstallPreserveData
    Test-UninstallPurge
    
    Write-Host ""
    Write-Host "========================================"
    Write-Host "✅ 所有测试通过！" -ForegroundColor Green
    Write-Host "========================================"
    
} catch {
    Write-Host ""
    Write-Host "========================================"
    Write-Host "❌ 测试失败！" -ForegroundColor Red
    Write-Host "错误: $_" -ForegroundColor Red
    Write-Host "========================================"
    exit 1
    
} finally {
    # 清理
    Write-Host ""
    Read-Host "按 Enter 清理测试环境..."
    Cleanup-TestEnv
}
