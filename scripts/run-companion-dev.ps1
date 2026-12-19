# Builds and starts the Cage Companion development harness: the desktop pet,
# progress bubble, input panel and screen edge glow, driven by simulated events.
# It needs no Claude account, virtual machine or Cage backend, does not touch the
# running Cage, and never sends input to other programs.
#
# The pet is found in this order (the source folder is only read, never written):
#   -PetDir <folder with pet.json>
#   $env:CAGE_COMPANION_PET_DIR
#   ..\YueXinMiaoPet\hatch-coding-cat-gif\final beside this repository
#   ~\.codex\pets\coding-cat-gif
# A copy is imported into the harness data folder
# (%LOCALAPPDATA%\Cage\companion-dev\pets) so it can be selected and removed there.
#
# Examples:
#   .\scripts\run-companion-dev.ps1
#   .\scripts\run-companion-dev.ps1 -Workflow
#   .\scripts\run-companion-dev.ps1 -PetDir D:\pets\my-pet -PetName "My Pet"
#   .\scripts\run-companion-dev.ps1 -SelfTest -ExitAfter 90
[CmdletBinding()]
param(
    [string]$PetDir,
    [string]$PetName,
    [string]$GifDir,
    [string]$DataDir,
    [switch]$Workflow,
    [switch]$SelfTest,
    [int]$ExitAfter = 0,
    # Lets screenshots see the overlays, for visual checks; the default keeps them out.
    [switch]$CaptureVisible,
    [switch]$NoBuild,
    [ValidateSet('Debug', 'Release')]
    [string]$Configuration = 'Debug'
)
$ErrorActionPreference = 'Stop'
$repository = Split-Path $PSScriptRoot -Parent
$project = Join-Path $repository 'desktop\windows.companion.dev\Cage.Companion.Dev.csproj'

function Find-PetFolder {
    $candidates = @()
    if ($env:CAGE_COMPANION_PET_DIR) { $candidates += $env:CAGE_COMPANION_PET_DIR }
    $candidates += Join-Path (Split-Path $repository -Parent) 'YueXinMiaoPet\hatch-coding-cat-gif\final'
    $candidates += Join-Path $HOME '.codex\pets\coding-cat-gif'
    foreach ($candidate in $candidates) {
        if ($candidate -and (Test-Path -LiteralPath (Join-Path $candidate 'pet.json'))) { return (Resolve-Path -LiteralPath $candidate).Path }
    }
    return $null
}

if (-not $PetDir) { $PetDir = Find-PetFolder }
$arguments = @()
if ($PetDir) {
    $PetDir = (Resolve-Path -LiteralPath $PetDir).Path
    $arguments += @('--pet-dir', $PetDir, '--import')
    if (-not $GifDir) {
        # Pets made from GIFs (such as the YueXinMiao repository) keep them two levels up.
        $root = Split-Path (Split-Path $PetDir -Parent) -Parent
        if ($root -and (Test-Path -LiteralPath (Join-Path $root 'idle.gif'))) { $GifDir = $root }
    }
    if ($GifDir) { $arguments += @('--gif-dir', (Resolve-Path -LiteralPath $GifDir).Path) }
    if (-not $PetName) {
        $manifest = Get-Content -LiteralPath (Join-Path $PetDir 'pet.json') -Raw | ConvertFrom-Json
        # The YueXinMiao pet is shown with its Chinese name; others keep their own.
        if ($manifest.id -eq 'coding-cat-gif') { $PetName = [string][char]0x6708 + [char]0x85AA + [char]0x55B5 }
    }
    if ($PetName) { $arguments += @('--pet-name', $PetName) }
    Write-Host "Pet: $PetDir"
} else {
    Write-Host 'No pet folder found; import one from the harness (Pet tab).'
}
if ($DataDir) { $arguments += @('--data-dir', $DataDir) }
if ($Workflow) { $arguments += '--workflow' }
if ($SelfTest) { $arguments += '--self-test' }
if ($ExitAfter -gt 0) { $arguments += @('--exit-after', "$ExitAfter") }
if ($CaptureVisible) { $arguments += '--capture-visible' }

if (-not $NoBuild) {
    & dotnet build $project -c $Configuration -nologo -v q
    if ($LASTEXITCODE -ne 0) { throw "Build failed ($LASTEXITCODE)" }
}
$exe = Join-Path $repository "desktop\windows.companion.dev\bin\$Configuration\net10.0-windows10.0.19041.0\Cage.Companion.Dev.exe"
if (-not (Test-Path -LiteralPath $exe)) { throw "Not built: $exe" }
Write-Host "Starting $exe"
# Windows PowerShell joins arguments without quoting them.
$quoted = $arguments | ForEach-Object { if ($_ -match '[\s"]') { '"' + ($_ -replace '"', '\"') + '"' } else { $_ } }
$process = if ($quoted) { Start-Process -FilePath $exe -ArgumentList $quoted -PassThru } else { Start-Process -FilePath $exe -PassThru }
Write-Host "Cage Companion dev harness running (PID $($process.Id))."
