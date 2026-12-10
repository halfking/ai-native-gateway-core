#
# variables.ps1 — Windows MSI build variables and configuration
#
# This file defines paths, GUIDs, and other configuration used by build-msi.ps1
# Source this file in PowerShell scripts: . .\variables.ps1

# Project locations
$global:ProjectRoot = Join-Path (Split-Path -Parent $PSScriptRoot) ".."
$global:WindowsDir = $PSScriptRoot
$global:WixDir = Join-Path $WindowsDir "wix"
$global:BinariesDir = Join-Path $ProjectRoot "build" "windows"
$global:ConfigDir = Join-Path $ProjectRoot "config"
$global:DocDir = Join-Path $ProjectRoot "docs"

# WiX Toolset paths (auto-detect)
$global:WixPath = $null
@("C:\Program Files (x86)\WiX Toolset v3.11",
  "C:\Program Files\WiX Toolset v3.11",
  "C:\Program Files (x86)\WiX Toolset v3.14",
  "C:\Program Files\WiX Toolset v3.14") | ForEach-Object {
    if (Test-Path $_) {
 $global:WixPath = $_
    }
}

# Component GUIDs (must be consistent across versions)
$global:GUIDs = @{
    "ProductId" = "11111111-2222-3333-4444-555555555555"
    "UpgradeCode" = "11111111-2222-3333-4444-4444-555555555555"
    "Executables" = "3fa41d53-11c0-4567-8d7f-7f7f7f7f7f7f"
    "RuntimeDeps" = "4fa41d53-11c0-4567-8d7f-8f8f8f8f8f8f"
    "Config" = "5fa41d53-11c0-4567-8d7f-9f9f9f9f9f9f"
    "Lib" = "6fa41d53-11c0-4567-8d7f-afafafafafaf"
    "Docs" = "7fa41d53-11c0-4567-8d7f-bfbfbfbfbfbf"
    "Service" = "8fa41d53-11c0-4567-8d7f-cfcfcfcfcfcf"
    "DockerScripts" = "9fa41d53-11c0-4567-8d7f-dfdfdfdfdfdf"
    "Registry" = "afa41d53-11c0-4567-8d7f-efefefefef ef"
    "Shortcuts" = "bfa41d53-11c0-4567-8d7f-ffffffffffff"
    "DesktopShortcut" = "cfa41d53-11c0-4567-8d7f-10101010101 0"
}

# Package information
$global:PackageInfo = @{
    "Name" = "LLM Gateway"
    "Manufacturer" = "Official Deploy"
    "Description" = "LLM API Gateway for Large Language Models"
    "URL" = "https://github.com/official-deploy/llm-gateway"
    "Support" = "https://github.com/official-deploy/llm-gateway/issues"
}

# Windows registry paths
$global:RegistryPaths = @{
    "UninstallKey" = "HKLM\Software\Microsoft\Windows\CurrentVersion\Uninstall"
    "AppPaths" = "HKLM\Software\Microsoft\Windows\CurrentVersion\App Paths"
    "LlmGatewayKey" = "HKCU\Software\Official Deploy\LLM Gateway"
}

# Service configuration
$global:ServiceConfig = @{
    "ServiceName" = "LlmGateway"
    "DisplayName" = "LLM Gateway API Server"
    "Description" = "LLM API Gateway for Large Language Models"
    "StartType" = "auto"  # auto, demand, disabled
    "ErrorControl" = "normal"  # normal, critical
}

# Features
$global:Features = @{
    "Core" = @{
 "Title" = "Core Application"
 "Level" = 1
        "Required" = $true
    }
    "GUI" = @{
        "Title" = "GUI Application"
 "Level" = 2
        "Required" = $false
    }
    "Service" = @{
 "Title" = "Windows Service"
        "Level" = 2
 "Required" = $false
    }
    "Docker" = @{
        "Title" = "Docker Integration"
        "Level" = 3
 "Required" = $false
    }
    "DevTools" = @{
        "Title" = "Development Tools"
 "Level" = 3
        "Required" = $false
    }
}

# Default installation options
$global:InstallationDefaults = @{
    "InstallPath" = "C:\Program Files\LLM Gateway"
    "DataPath" = "C:\ProgramData\LLM Gateway"
    "LogPath" = "C:\ProgramData\LLM Gateway\logs"
    "ConfigPath" = "C:\ProgramData\LLM Gateway\config"
    "StartMenuPrograms" = $true
    "DesktopShortcut" = $false
    "StartService" = $false
}

# Signing options (if using code signing)
$global:SigningConfig = @{
    "TimestampServer" = "http://timestamp.comodoca.com/authenticode"
    "DigestAlgorithm" = "SHA256"
    "SignatureAlgorithm" = "RSA"
}

# Build output configuration
$global:BuildOutput = @{
    "MsiFile" = "LlmGateway-{VERSION}-x64.msi"
    "PdbFile" = "LlmGateway-{VERSION}-x64.wixpdb"
    "ChecksumFile" = "LlmGateway-{VERSION}-x64.msi.sha256"
    "LogFile" = "build-msi-{VERSION}.log"
}

# Validation rules
$global:Validation = @{
    "MinMsiSize" = 10 * 1MB  # Minimum 10 MB
    "MaxMsiSize" = 200 * 1MB  # Maximum 200 MB (should not exceed this)
    "RequiredBinaries" = @(
        "llm-gateway.exe"
        "llm-gw-installer.exe"
    )
    "RequiredFiles" = @(
        "LICENSE.txt"
        "README.md"
        "CHANGELOG.md"
    )
}

# Export paths for easy access
Export-ModuleMember -Variable * -Function *
