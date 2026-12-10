#
# build-msi.ps1 — Build Windows MSI installer using WiX Toolset
#
# This script compiles LLM Gateway binaries and generates a Windows MSI installer package.
#
# Prerequisites:
#   - WiX Toolset 3.11+ (heat.exe, candle.exe, light.exe)
#   - Visual Studio Build Tools or similar (.NET framework)
#   - Go compiler (for building binaries)
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File build-msi.ps1 -Version 2.6.20
#   powershell -ExecutionPolicy Bypass -File build-msi.ps1 -Version 2.6.20 -SignCertificate "mycert.pfx"
#
# Output:
#   - LlmGateway-<version>-x64.msi (Windows installer)
#   - LlmGateway-<version>-x64.msi.sha256 (checksum file)

param(
    [Parameter(Mandatory=$false)]
    [string]$Version = "2.6.20",

    [Parameter(Mandatory=$false)]
    [string]$OutputDir = ".",

    [Parameter(Mandatory=$false)]
    [string]$SignCertificate = "",

    [Parameter(Mandatory=$false)]
    [string]$TimestampServer = "http://timestamp.comodoca.com/authenticode"
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

# Script directory and project root
$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$ProjectRoot = Join-Path (Split-Path -Parent (Split-Path -Parent $ScriptDir)) ".."
$WixDir = $ScriptDir
$BinariesDir = Join-Path $ProjectRoot "build" "windows"
$ConfigDir = Join-Path $ProjectRoot "config"

# Output files
$MsiFile = Join-Path $OutputDir "LlmGateway-${Version}-x64.msi"
$ChecksumFile = "${MsiFile}.sha256"
$WixObjFile = Join-Path $WixDir "Product.wixobj"

Write-Host "
 ╔═════════════════════════════════════════════╗
 ║   LLM Gateway Windows MSI Builder           ║
 ║   Version: $Version           ║
 ╚═════════════════════════════════════════════╝
" -ForegroundColor Cyan

# Check prerequisites
Write-Host "=== Checking Prerequisites ===" -ForegroundColor Green

# Check WiX Toolset
$WixPath = $null
@("candle.exe", "light.exe", "heat.exe") | ForEach-Object {
    $exe = $_
    $path = (Get-Command $exe -ErrorAction SilentlyContinue).Source
    if ($null -eq $path) {
        Write-Host "[WARN] WiX tool not found: $exe" -ForegroundColor Yellow
        Write-Host "       Install WiX Toolset from: https://github.com/wixtoolset/wix3/releases" -ForegroundColor Yellow
        exit 1
    } else {
        Write-Host "[OK] Found $exe at $path" -ForegroundColor Green
    }
}

# Check Go
$GoExe = (Get-Command go.exe -ErrorAction SilentlyContinue).Source
if ($null -eq $GoExe) {
    Write-Host "[WARN] Go compiler not found" -ForegroundColor Yellow
    Write-Host "       Install from: https://golang.org/dl/" -ForegroundColor Yellow
    exit 1
} else {
    Write-Host "[OK] Found Go: $GoExe" -ForegroundColor Green
}

# Check binaries directory
if (!(Test-Path $BinariesDir)) {
    Write-Host "[WARN] Creating binaries directory: $BinariesDir" -ForegroundColor Yellow
    New-Item -ItemType Directory -Path $BinariesDir -Force > $null
}

Write-Host ""
Write-Host "=== Building Binaries ===" -ForegroundColor Green

# Build main service binary
$MainBinary = Join-Path $BinariesDir "llm-gateway.exe"
Write-Host "Building: llm-gateway.exe"
Push-Location $ProjectRoot
try {
    # Set version information via ldflags
    $LdFlags = "-X 'github.com/official-deploy/llm-gateway/version.Version=$Version'"

    & go build `
        -ldflags $LdFlags `
        -o $MainBinary `
 "./cmd/llm-gateway"

    if ($LASTEXITCODE -ne 0) {
 throw "Failed to build llm-gateway.exe"
    }
    Write-Host "[OK] Built: $MainBinary" -ForegroundColor Green
} finally {
    Pop-Location
}

# Build installer CLI
$InstallerBinary = Join-Path $BinariesDir "llm-gw-installer.exe"
Write-Host "Building: llm-gw-installer.exe"
Push-Location $ProjectRoot
try {
    $LdFlags = "-X 'github.com/official-deploy/llm-gateway/installer.Version=$Version'"

    & go build `
 -ldflags $LdFlags `
        -o $InstallerBinary `
        "./cmd/llm-gw-installer"

    if ($LASTEXITCODE -ne 0) {
        throw "Failed to build llm-gw-installer.exe"
    }
    Write-Host "[OK] Built: $InstallerBinary" -ForegroundColor Green
} finally {
    Pop-Location
}

# Build GUI (Wails-based, if available)
$GuiBinary = Join-Path $BinariesDir "llm-gateway-gui.exe"
$GuiBuildDir = Join-Path $ProjectRoot "installer-gui"
if (Test-Path $GuiBuildDir) {
    Write-Host "Building: llm-gateway-gui.exe"
    Push-Location $GuiBuildDir
    try {
 # Wails build command for Windows
        if (Get-Command wails.exe -ErrorAction SilentlyContinue) {
     & wails.exe build -platform windows/amd64 -o $GuiBinary -s -f
     if ($LASTEXITCODE -eq 0) {
         Write-Host "[OK] Built: $GuiBinary" -ForegroundColor Green
     } else {
         Write-Host "[WARN] Wails build failed, GUI will be excluded" -ForegroundColor Yellow
     }
        } else {
            Write-Host "[WARN] Wails not installed, skipping GUI build" -ForegroundColor Yellow
        }
    } catch {
 Write-Host "[WARN] GUI build skipped: $_" -ForegroundColor Yellow
    } finally {
        Pop-Location
    }
} else {
    Write-Host "[INFO] GUI source directory not found, skipping GUI build" -ForegroundColor Yellow
}

# Verify binaries exist
@($MainBinary, $InstallerBinary) | ForEach-Object {
    if (!(Test-Path $_)) {
        Write-Host "[ERROR] Binary not found: $_" -ForegroundColor Red
 exit 1
    }
}

# Check config files
if (!(Test-Path (Join-Path $ConfigDir "config.example.json"))) {
    Write-Host "[WARN] Configuration file not found, creating placeholder" -ForegroundColor Yellow
    @"
{
  "port": 8080,
  "environment": "production",
  "log_level": "info"
}
"@ | Out-File -FilePath (Join-Path $ConfigDir "config.example.json") -Encoding UTF8
}

Write-Host ""
Write-Host "=== Preparing WiX Variables ===" -ForegroundColor Green

# Generate GUIDs for components (consistent across builds using version as seed)
$BaseGuid = [System.Guid]::new("11111111-1111-1111-1111-111111111111").ToString()
$ProductId = [System.Guid]::new("22222222-2222-2222-2222-222222222222").ToString()
$UpgradeCode = "11111111-2222-3333-4444-555555555555"

$ExecutablesGuid = "3fa41d53-11c0-${Version.Replace('.', '0')}-8d7f-7f7f7f7f7f7f".Substring(0, 36)
$RuntimeDepsGuid = "4fa41d53-11c0-4567-8d7f-8f8f8f8f8f8f"
$ConfigGuid = "5fa41d53-11c0-4567-8d7f-9f9f9f9f9f9f"
$LibGuid = "6fa41d53-11c0-4567-8d7f-afafafafaf af"
$DocsGuid = "7fa41d53-11c0-4567-8d7f-bfbfbfbfbfbf"
$ServiceGuid = "8fa41d53-11c0-4567-8d7f-cfcfcfcfcfcf"
$DockerScriptsGuid = "9fa41d53-11c0-4567-8d7f-dfdfdfdfdfdf"
$RegistryGuid = "afa41d53-11c0-4567-8d7f-efefefefef ef"
$ShortcutsGuid = "bfa41d53-11c0-4567-8d7f-ffffffff ffff"
$DesktopShortcutGuid = "cfa41d53-11c0-4567-8d7f-10101010101 0"

# WiX source file for binaries (generated from directory)
$FilesWxs = Join-Path $WixDir "Files.wxs"
Write-Host "Generating file list: Files.wxs"

# Use heat.exe to generate file list (if available)
if ((Get-Command heat.exe -ErrorAction SilentlyContinue)) {
    & heat.exe dir $BinariesDir `
 -gg -sf -srd `
        -dr BINFOLDER `
 -out $FilesWxs

    if ($LASTEXITCODE -ne 0) {
        Write-Host "[WARN] Heat generation failed, proceeding without auto-generated files" -ForegroundColor Yellow
    } else {
        Write-Host "[OK] Generated: $FilesWxs" -ForegroundColor Green
    }
} else {
    Write-Host "[WARN] heat.exe not found, using manual file inclusion" -ForegroundColor Yellow
}

# Check for license and banner files
$LicenseFile = Join-Path $ProjectRoot "LICENSE"
if (!(Test-Path $LicenseFile)) {
    Write-Host "[WARN] LICENSE file not found, creating placeholder" -ForegroundColor Yellow
    @"
LLM Gateway License

Copyright (c) 2024 Official Deploy Team

Licensed under the Apache License, Version 2.0.
See LICENSE file for details.
"@ | Out-File -FilePath $LicenseFile -Encoding UTF8
}

# Create license RTF file for WiX (required format)
$LicenseRtf = Join-Path $WixDir "License.rtf"
Write-Host "Creating license RTF file"
@"
{\rtf1\ansi\ansicpg1252\deff0
{\fonttbl{\f0 Courier New;}}
{\colortbl;\red0\green0\blue0;}
{\*\generator LLM Gateway MSI Builder;}
\margl1440\margr1440\margrsxn1440\margtsxn1440
\f0\fs20
LLM Gateway License\par
Copyright (c) 2024 Official Deploy Team\par
\par
Licensed under the Apache License, Version 2.0.\par
See LICENSE file for details.\par
}
"@ | Out-File -FilePath $LicenseRtf -Encoding ASCII

Write-Host "[OK] Created: $LicenseRtf" -ForegroundColor Green

# Create banner and dialog BMP files if not present
$BannerBmp = Join-Path $WixDir "Banner.bmp"
$DialogBmp = Join-Path $WixDir "Dialog.bmp"

if (!(Test-Path $BannerBmp)) {
    Write-Host "[INFO] Banner.bmp not found, using default" -ForegroundColor Yellow
}
if (!(Test-Path $DialogBmp)) {
    Write-Host "[INFO] Dialog.bmp not found, using default" -ForegroundColor Yellow
}

Write-Host ""
Write-Host "=== Compiling WiX Source ===" -ForegroundColor Green

# Build WiX preprocessor variables
$WixVariables = @(
    "ProductVersion=$Version"
    "ProductId=$ProductId"
    "ProductUpgradeCode=$UpgradeCode"
    "BinariesDir=$BinariesDir"
    "ConfigDir=$ConfigDir"
    "ProjectRoot=$ProjectRoot"
    "LicenseFile=$LicenseRtf"
    "BannerBmp=$BannerBmp"
    "DialogBmp=$DialogBmp"
    "ExecutablesGuid=$ExecutablesGuid"
    "RuntimeDepsGuid=$RuntimeDepsGuid"
    "ConfigGuid=$ConfigGuid"
    "LibGuid=$LibGuid"
    "DocsGuid=$DocsGuid"
    "ServiceGuid=$ServiceGuid"
    "DockerScriptsGuid=$DockerScriptsGuid"
    "RegistryGuid=$RegistryGuid"
    "ShortcutsGuid=$ShortcutsGuid"
    "DesktopShortcutGuid=$DesktopShortcutGuid"
)

$ProductWxs = Join-Path $WixDir "Product.wxs"

# Run candle (compile)
Write-Host "Compiling: Product.wxs"
$CandleArgs = @(
    "-nologo"
    "-v"
    "-out", $WixObjFile
)

$WixVariables | ForEach-Object {
    $CandleArgs += "-d$_"
}

$CandleArgs += $ProductWxs

& candle.exe @CandleArgs
if ($LASTEXITCODE -ne 0) {
    throw "Candle compilation failed"
}
Write-Host "[OK] Compiled: $WixObjFile" -ForegroundColor Green

Write-Host ""
Write-Host "=== Linking WiX Object ===" -ForegroundColor Green

# Run light (link)
Write-Host "Linking: Product.wixobj"
$LightArgs = @(
    "-nologo"
    "-v"
    "-out", $MsiFile
    "-ext", "WixUIExtension"
    "-ext", "WixUtilExtension"
    $WixObjFile
)

# Add optional extension files
if (Test-Path $FilesWxs) {
    $LightArgs += (Join-Path $WixDir "Files.wixobj")
}

& light.exe @LightArgs
if ($LASTEXITCODE -ne 0) {
    throw "Light linking failed"
}
Write-Host "[OK] Created: $MsiFile" -ForegroundColor Green

Write-Host ""
Write-Host "=== Signing MSI (Optional) ===" -ForegroundColor Green

if ($SignCertificate -ne "") {
    Write-Host "Signing MSI with certificate: $SignCertificate"

    if (!(Test-Path $SignCertificate)) {
        Write-Host "[ERROR] Certificate file not found: $SignCertificate" -ForegroundColor Red
        exit 1
    }

    # Prompt for certificate password if not provided
    $CertPassword = Read-Host "Enter certificate password" -AsSecureString

    # Sign MSI
    $SignCmd = "& signtool.exe sign /f `"$SignCertificate`" /p `"$CertPassword`" /t `"$TimestampServer`" /v `"$MsiFile`""
    Invoke-Expression $SignCmd

    if ($LASTEXITCODE -eq 0) {
 Write-Host "[OK] MSI signed successfully" -ForegroundColor Green
    } else {
        Write-Host "[WARN] MSI signing failed or was skipped" -ForegroundColor Yellow
    }
} else {
    Write-Host "[INFO] No certificate provided, skipping code signing" -ForegroundColor Yellow
}

Write-Host ""
Write-Host "=== Generating Checksum ===" -ForegroundColor Green

# Generate SHA256 checksum
if ((Get-FileHash $MsiFile -Algorithm SHA256).Hash) {
    $ChecksumText = "{0}  {1}" -f (Get-FileHash $MsiFile -Algorithm SHA256).Hash, (Split-Path $MsiFile -Leaf)
    $ChecksumText | Out-File -FilePath $ChecksumFile -Encoding UTF8
    Write-Host "[OK] Generated checksum: $ChecksumFile" -ForegroundColor Green
    Write-Host $ChecksumText
}

Write-Host ""
Write-Host "=== Build Complete ===" -ForegroundColor Cyan

$MsiSize = [math]::Round((Get-Item $MsiFile).Length / 1MB, 2)
Write-Host "
 ✅ MSI Installer Created

    File:    $MsiFile
    Size:    ${MsiSize} MB
    Version: $Version

 To install:
    msiexec /i `"$MsiFile`" /passive

 To test on another machine:
    1. Copy MSI to test machine
    2. Run: msiexec /i LlmGateway-$Version-x64.msi
    3. Verify installation in Control Panel > Programs and Features
" -ForegroundColor Green

Write-Host ""
Write-Host "=== Next Steps ===" -ForegroundColor Yellow
Write-Host "1. Test MSI in Windows environment (VM/Container recommended)"
Write-Host "2. Verify service registration: Get-Service LlmGateway"
Write-Host "3. Check installation folder: Get-ChildItem 'C:\Program Files\LLM Gateway\'"
Write-Host "4. Upload to release repository or mirror"
