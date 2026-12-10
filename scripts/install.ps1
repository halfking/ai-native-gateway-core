# PowerShell installer for Windows
# Usage: powershell -ExecutionPolicy Bypass -File install.ps1 [-Version latest] [-MirrorUrl URL]

param(
    [string]$Version = "latest",
    [string]$MirrorUrl = "https://releases.kxpms.cn/llm-gateway",
    [switch]$SkipSignatureCheck
)

function Write-Header {
    param([string]$Text)
    Write-Host ""
    Write-Host "=== $Text ===" -ForegroundColor Green
}

function Test-AdminPrivileges {
    $currentUser = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($currentUser)
    return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

# Check for admin privileges
if (-not (Test-AdminPrivileges)) {
    Write-Host "ERROR: This script requires administrator privileges." -ForegroundColor Red
    Write-Host "Please run PowerShell as Administrator" -ForegroundColor Red
    exit 1
}

Write-Header "LLM Gateway Installer for Windows"
Write-Host "Version: $Version"
Write-Host ""

# Detect Windows version
$osVersion = [System.Environment]::OSVersion.Version
$winVersion = $osVersion.Major
Write-Host "Windows Version: $winVersion (Build $($osVersion.Build))"

if ($winVersion -lt 10) {
    Write-Host "ERROR: Windows 10 or later is required" -ForegroundColor Red
    exit 1
}

# Check available disk space (need at least 500MB)
$drive = Get-PSDrive -Name C
$availableGB = $drive.Free / 1GB
if ($availableGB -lt 0.5) {
    Write-Host "ERROR: Insufficient disk space (need 500MB, have $([Math]::Round($availableGB, 2))GB)" -ForegroundColor Red
    exit 1
}

# Download MSI
$msiFile = "llm-gateway-$Version-amd64.msi"
$downloadUrl = "$MirrorUrl/$msiFile"
$downloadPath = "$env:TEMP\$msiFile"

Write-Header "Downloading installer..."
Write-Host "URL: $downloadUrl"

try {
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    Invoke-WebRequest -Uri $downloadUrl -OutFile $downloadPath -ErrorAction Stop
    Write-Host "✓ Downloaded to $downloadPath" -ForegroundColor Green
} catch {
    Write-Host "ERROR: Failed to download from $downloadUrl" -ForegroundColor Red
    Write-Host "Trying fallback mirror..." -ForegroundColor Yellow

    $fallbackUrl = "https://cdn.aliyuncs.com/llm-gateway/$msiFile"
    try {
        Invoke-WebRequest -Uri $fallbackUrl -OutFile $downloadPath -ErrorAction Stop
 Write-Host "✓ Downloaded from fallback mirror" -ForegroundColor Green
    } catch {
        Write-Host "ERROR: Failed to download from fallback mirror" -ForegroundColor Red
        exit 1
    }
}

# Verify checksum if available
Write-Header "Verifying integrity..."
$checksumUrl = "$downloadUrl.sha256"
$checksumFile = "$env:TEMP\$msiFile.sha256"

try {
    Invoke-WebRequest -Uri $checksumUrl -OutFile $checksumFile -ErrorAction SilentlyContinue

    if (Test-Path $checksumFile) {
        $expectedHash = (Get-Content $checksumFile).Split(' ')[0]
 $actualHash = (Get-FileHash -Path $downloadPath -Algorithm SHA256).Hash

 if ($expectedHash -eq $actualHash) {
     Write-Host "✓ Checksum verified" -ForegroundColor Green
        } else {
     Write-Host "ERROR: Checksum mismatch!" -ForegroundColor Red
     Write-Host "Expected: $expectedHash"
     Write-Host "Actual:   $actualHash"
     Remove-Item $downloadPath -Force
            exit 1
 }
    } else {
        Write-Host "⚠ Checksum file not available, skipping verification" -ForegroundColor Yellow
    }
} catch {
    Write-Host "⚠ Could not verify checksum, proceeding anyway" -ForegroundColor Yellow
}

# Install MSI
Write-Header "Installing..."
Write-Host "Running: msiexec /i $downloadPath /quiet /norestart"

$process = Start-Process -FilePath "msiexec.exe" `
    -ArgumentList "/i", "$downloadPath", "/quiet", "/norestart" `
    -NoNewWindow -Wait -PassThru

if ($process.ExitCode -eq 0 -or $process.ExitCode -eq 3010) {
    Write-Host "✓ Installation completed" -ForegroundColor Green

    # Add to PATH if not already present
    $programFiles = $env:ProgramFiles
    $appPath = "$programFiles\llm-gateway"

    if (-not ($env:Path -like "*$appPath*")) {
        Write-Host "Adding application to PATH..."
        [Environment]::SetEnvironmentVariable(
     "Path",
     "$env:Path;$appPath",
     [EnvironmentVariableTarget]::Machine
        )
    }

    Write-Host ""
    Write-Host "=== Installation Complete ===" -ForegroundColor Green
    Write-Host "Application installed to: $appPath"
    Write-Host "Start from command line: llm-gw-installer"
    Write-Host "Or use the Start Menu shortcut"
    Write-Host ""

    if ($process.ExitCode -eq 3010) {
 Write-Host "⚠ A system restart may be required for all changes to take effect" -ForegroundColor Yellow
    }
} else {
    Write-Host "ERROR: Installation failed with exit code $($process.ExitCode)" -ForegroundColor Red
    exit $process.ExitCode
}

# Cleanup
Remove-Item $downloadPath -Force -ErrorAction SilentlyContinue
Remove-Item $checksumFile -Force -ErrorAction SilentlyContinue
