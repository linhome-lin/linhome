# M21 remote training runner (staged by `lin adapters train --worker laptop`).
#
# Runs one pinned Soup config inside an isolated lab environment on the remote
# Windows host and writes remote-result.json, version.txt, doctor.txt,
# train.log and the adapter under <RunDir>/adapter. It never touches a live
# Linhome home: USERPROFILE/HOME/TEMP/HF_HOME are redirected to the lab root,
# and the only paths written are under <RunDir> and the lab cache/home.
param(
  [Parameter(Mandatory = $true)][string]$RunDir,
  [string]$LabRoot = 'D:\SoupLab',
  [string]$Soup = '',
  [string]$ExpectedVersion = '0.78.1',
  [int]$TimeoutSeconds = 0
)

$ErrorActionPreference = 'Continue'
$utf8 = New-Object System.Text.UTF8Encoding($false)
function Write-Utf8File([string]$Path, [string]$Text) {
  [System.IO.File]::WriteAllText($Path, $Text, $utf8)
}

# Run one child process with captured UTF-8 stdout/stderr, a reliable exit
# code and an optional wall-clock timeout that kills the process tree. Using
# System.Diagnostics.Process directly avoids Start-Process's empty ExitCode
# quirk when streams are redirected.
function Invoke-SoupProcess {
  param([string]$Exe, [string[]]$Arguments, [string]$WorkingDirectory, [int]$TimeoutSeconds)
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = $Exe
  $psi.WorkingDirectory = $WorkingDirectory
  $psi.UseShellExecute = $false
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.CreateNoWindow = $true
  $psi.StandardOutputEncoding = [System.Text.Encoding]::UTF8
  $psi.StandardErrorEncoding = [System.Text.Encoding]::UTF8
  $quoted = @()
  foreach ($a in $Arguments) {
    if ($a -match '[\s"]') { $quoted += '"' + ($a -replace '"', '\"') + '"' } else { $quoted += $a }
  }
  $psi.Arguments = ($quoted -join ' ')
  $proc = New-Object System.Diagnostics.Process
  $proc.StartInfo = $psi
  [void]$proc.Start()
  $outTask = $proc.StandardOutput.ReadToEndAsync()
  $errTask = $proc.StandardError.ReadToEndAsync()
  $timedOut = $false
  if ($TimeoutSeconds -gt 0) {
    $finished = $proc.WaitForExit($TimeoutSeconds * 1000)
    if (-not $finished) {
      $timedOut = $true
      & taskkill.exe /PID $proc.Id /T /F 2>&1 | Out-Null
      try { [void]$proc.WaitForExit(15000) } catch { }
    }
  } else {
    $proc.WaitForExit()
  }
  try { $stdout = $outTask.GetAwaiter().GetResult() } catch { $stdout = '' }
  try { $stderr = $errTask.GetAwaiter().GetResult() } catch { $stderr = '' }
  $code = 0
  if ($timedOut) { $code = 124 } else { try { $code = $proc.ExitCode } catch { $code = 0 } }
  return @{ ExitCode = $code; TimedOut = $timedOut; Stdout = $stdout; Stderr = $stderr }
}

$started = Get-Date
$versionText = ''
$versionOk = $false
$doctorExit = -1
if ([string]::IsNullOrWhiteSpace($Soup)) {
  $Soup = Join-Path $LabRoot 'venv\Scripts\soup.exe'
}

function Write-Result([string]$Status, [int]$ExitCode, [bool]$TimedOut, [string]$ErrorText) {
  $obj = [ordered]@{
    schemaVersion  = 1
    status         = $Status
    exitCode       = $ExitCode
    timedOut       = $TimedOut
    runDir         = $RunDir
    soup           = $Soup
    soupVersion    = $versionText
    versionPinned  = $versionOk
    doctorExit     = $doctorExit
    startedAt      = $started.ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
    finishedAt     = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
    elapsedSeconds = [math]::Round(((Get-Date) - $started).TotalSeconds, 2)
    error          = $ErrorText
  }
  Write-Utf8File (Join-Path $RunDir 'remote-result.json') (($obj | ConvertTo-Json -Depth 5) + "`n")
}

if (-not (Test-Path -LiteralPath $RunDir)) {
  Write-Output "M21 remote-train: run dir does not exist: $RunDir"
  exit 2
}

$homeDir = Join-Path $LabRoot 'home'
$tmpDir = Join-Path $LabRoot 'tmp'
New-Item -ItemType Directory -Path $homeDir, $tmpDir, (Join-Path $LabRoot 'cache\xdg') -Force | Out-Null

$env:USERPROFILE = $homeDir
$env:HOME = $homeDir
$env:HOMEDRIVE = 'D:'
$env:HOMEPATH = '\SoupLab\home'
$env:TEMP = $tmpDir
$env:TMP = $tmpDir
$env:XDG_CACHE_HOME = Join-Path $LabRoot 'cache\xdg'
$env:HF_HOME = Join-Path $LabRoot 'hf-cache'
$env:HUGGINGFACE_HUB_CACHE = Join-Path $LabRoot 'hf-cache\hub'
$env:HF_HUB_DISABLE_TELEMETRY = '1'
$env:SOUP_TELEMETRY = '0'
$env:SOUP_NO_AUDIT_LOG = '1'
$env:DO_NOT_TRACK = '1'
$env:WANDB_MODE = 'disabled'
$env:TRANSFORMERS_NO_ADVISORY_WARNINGS = '1'
$env:PYTHONUTF8 = '1'
$env:PYTHONUNBUFFERED = '1'
$env:TOKENIZERS_PARALLELISM = 'false'
$env:USE_HUB_KERNELS = '0'
$env:NO_COLOR = '1'
$env:PYTHONIOENCODING = 'utf-8'

$config = Join-Path $RunDir 'config.yaml'
if (-not (Test-Path -LiteralPath $Soup)) {
  Write-Result 'missing-soup' 2 $false "soup binary not found: $Soup"
  exit 2
}
if (-not (Test-Path -LiteralPath $config)) {
  Write-Result 'missing-config' 2 $false "config.yaml not found in run dir: $config"
  exit 2
}

$versionRun = Invoke-SoupProcess -Exe $Soup -Arguments @('--version') -WorkingDirectory $RunDir -TimeoutSeconds 30
$versionText = $versionRun.Stdout.Trim()
Write-Utf8File (Join-Path $RunDir 'version.txt') ($versionText + "`n")
$versionOk = ($versionText -match ('v' + [regex]::Escape($ExpectedVersion) + '(\s|$)'))

$doctorRun = Invoke-SoupProcess -Exe $Soup -Arguments @('doctor') -WorkingDirectory $RunDir -TimeoutSeconds 300
$doctorOut = $doctorRun.Stdout + "`n" + $doctorRun.Stderr
$doctorExit = $doctorRun.ExitCode
Write-Utf8File (Join-Path $RunDir 'doctor.txt') $doctorOut

if (-not $versionOk) {
  Write-Result 'version-mismatch' 4 $false ("soup version mismatch: want v$ExpectedVersion, got '$versionText'")
  exit 4
}
if ($versionRun.ExitCode -ne 0) {
  Write-Result 'version-failed' 3 $false ("soup --version failed with exit $($versionRun.ExitCode)")
  exit 3
}
if ($doctorExit -ne 0) {
  Write-Result 'doctor-failed' 3 $false ("soup doctor failed with exit $doctorExit")
  exit 3
}

$argList = @('train', '--config', $config, '--yes')
$trainRun = Invoke-SoupProcess -Exe $Soup -Arguments $argList -WorkingDirectory $RunDir -TimeoutSeconds $TimeoutSeconds
$timedOut = $trainRun.TimedOut
$code = $trainRun.ExitCode
$combined = $trainRun.Stdout + "`n" + $trainRun.Stderr
Write-Utf8File (Join-Path $RunDir 'train.log') $combined

if ($timedOut) {
  Write-Result 'timeout' 124 $true ("training exceeded ${TimeoutSeconds}s; process tree killed")
  exit 124
}
if ($code -ne 0) {
  Write-Result 'failed' $code $false ("soup train exited with code $code")
  exit $code
}
Write-Result 'ok' 0 $false ''
exit 0
