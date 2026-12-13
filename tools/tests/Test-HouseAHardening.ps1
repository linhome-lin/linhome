#requires -Version 5.1
<#
.SYNOPSIS
Read-only hardening audit for a Linhome portable kit ("house A").

.DESCRIPTION
Inspects a kit root (default C:\Linhome, override with -KitRoot or
LINHOME_KIT_ROOT) and reports issues from docs/HOUSE-A-HARDENING.md:

  * launcher binds loopback only;
  * the web token is not persisted in start.txt / launcher.log;
  * the home and .credentials.yaml do not grant read/write to other local
    accounts (BUILTIN\Users, NT AUTHORITY\Authenticated Users, Everyone);
  * the newest session projection does not record danger-full-access;
  * the compaction policy is manual-only and its restore-point tooling resolves;
  * autostart does not open a browser;
  * the web listener is loopback-only and go2rtc is not wildcard-bound;
  * installed plugins are not file: links outside the kit;
  * .credentials.yaml does not carry a plaintext sk- API key ref.

It is read-only: it never writes to the kit, never starts or stops processes and
never prints a token, key or password. Exit code 0 = no FAIL, 1 = FAIL.

-PassThru returns the finding objects instead of printing the summary.
-Json prints the findings as JSON.
-SelfTest builds temporary good/bad fixtures under $env:TEMP, proves the checks
fire offline, then removes them; it needs no live kit and no network.

.EXAMPLE
powershell -NoProfile -File tools\tests\Test-HouseAHardening.ps1 -KitRoot C:\Linhome

.EXAMPLE
powershell -NoProfile -File tools\tests\Test-HouseAHardening.ps1 -SelfTest
#>
[CmdletBinding()]
param(
  [string]$KitRoot,
  [switch]$SelfTest,
  [switch]$PassThru,
  [switch]$Json
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:Findings = New-Object 'System.Collections.Generic.List[object]'

function Add-Finding {
  param(
    [Parameter(Mandatory = $true)][string]$Id,
    [Parameter(Mandatory = $true)][ValidateSet('FAIL', 'WARN', 'INFO')][string]$Severity,
    [Parameter(Mandatory = $true)][string]$Message,
    [string]$Evidence = ''
  )
  $script:Findings.Add([pscustomobject]@{
    Id = $Id
    Severity = $Severity
    Message = $Message
    Evidence = $Evidence
  })
}

function Read-TextFile {
  param([string]$Path)
  try { return [System.IO.File]::ReadAllText($Path) } catch { return $null }
}

function Get-AclFindings {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string]$FindingId,
    [Parameter(Mandatory = $true)][string]$Label,
    [switch]$ReadIsCritical
  )
  if (-not (Test-Path -LiteralPath $Path)) {
    Add-Finding -Id $FindingId -Severity 'WARN' -Message "$Label is missing: $Path"
    return
  }
  $acl = Get-Acl -LiteralPath $Path
  $inherited = @($acl.Access | Where-Object { $_.IsInherited }).Count
  $loose = @()
  foreach ($ace in $acl.Access) {
    if ($ace.AccessControlType -ne 'Allow') { continue }
    $who = [string]$ace.IdentityReference
    $isOtherLocal = $who -match 'Authenticated Users|BUILTIN\\Users|Everyone|INTERACTIVE|NT AUTHORITY\\LOCAL'
    if (-not $isOtherLocal) { continue }
    $rights = [string]$ace.FileSystemRights
    $isRead = $rights -match 'Read'
    $isWrite = $rights -match 'Write|Modify|FullControl|CreateFiles|AppendData'
    if ($isWrite -or ($ReadIsCritical -and $isRead)) {
      $loose += "$who=$rights"
    }
  }
  if ($loose.Count -gt 0) {
    Add-Finding -Id $FindingId -Severity 'FAIL' `
      -Message "$Label grants other local accounts access: $($loose -join '; ')" `
      -Evidence "$Path (owner $($acl.Owner), $inherited inherited ACEs)"
  } else {
    Add-Finding -Id $FindingId -Severity 'INFO' `
      -Message "$Label ACL is owner/SYSTEM/Administrators only" `
      -Evidence "$Path (owner $($acl.Owner), $inherited inherited ACEs)"
  }
}

function Test-LauncherBind {
  param([string]$Root)
  $launcher = Join-Path $Root 'tools\portable\launcher.ps1'
  if (-not (Test-Path -LiteralPath $launcher)) {
    Add-Finding -Id 'launcher-missing' -Severity 'WARN' -Message "launcher.ps1 not found: $launcher"
    return
  }
  $text = Read-TextFile $launcher
  if ($null -eq $text) {
    Add-Finding -Id 'launcher-unreadable' -Severity 'WARN' -Message "launcher.ps1 could not be read: $launcher"
    return
  }
  if ($text -match "--host'\s*,\s*'127\.0\.0\.1'" -or $text -match '--host\s+127\.0\.0\.1') {
    Add-Finding -Id 'launcher-bind' -Severity 'INFO' -Message "launcher binds 127.0.0.1" -Evidence $launcher
  } else {
    Add-Finding -Id 'launcher-bind' -Severity 'FAIL' -Message "launcher does not pin --host 127.0.0.1" -Evidence $launcher
  }
  if ($text -match "0\.0\.0\.0|--host'\s*,\s*'::" -or $text -match '--host\s+0\.0\.0\.0') {
    Add-Finding -Id 'launcher-wildcard' -Severity 'FAIL' -Message "launcher text mentions a wildcard bind address" -Evidence $launcher
  }
}

function Test-TokenArtifacts {
  param([string]$Root)
  $start = Join-Path $Root 'start.txt'
  if (Test-Path -LiteralPath $start) {
    $text = Read-TextFile $start
    $hits = if ($null -ne $text) { ([regex]::Matches($text, 'token=')).Count } else { 0 }
    Add-Finding -Id 'token-start-txt' -Severity 'FAIL' `
      -Message "start.txt is a stdout capture and contains $hits token= occurrence(s)" `
      -Evidence $start
  }
  $log = Join-Path $Root 'launcher.log'
  if (Test-Path -LiteralPath $log) {
    $lineNo = 0
    $tokenLines = New-Object 'System.Collections.Generic.List[int]'
    foreach ($line in [System.IO.File]::ReadLines($log)) {
      $lineNo++
      if ($line -match 'token=') { $tokenLines.Add($lineNo) }
    }
    if ($tokenLines.Count -gt 0) {
      Add-Finding -Id 'token-launcher-log' -Severity 'FAIL' `
        -Message "launcher.log persists the web token on $($tokenLines.Count) line(s)" `
        -Evidence "$log lines $($tokenLines -join ',')"
    } else {
      Add-Finding -Id 'token-launcher-log' -Severity 'INFO' -Message "launcher.log has no token lines"
    }
  }
}

function Test-SessionPermission {
  param([string]$Root)
  $dir = Join-Path $Root 'home\storages\session_projcache\sessions'
  if (-not (Test-Path -LiteralPath $dir)) {
    Add-Finding -Id 'session-preset' -Severity 'INFO' -Message "no session projection cache yet"
    return
  }
  $files = @(Get-ChildItem -LiteralPath $dir -Filter '*.json' -File | Sort-Object LastWriteTime -Descending)
  if ($files.Count -eq 0) {
    Add-Finding -Id 'session-preset' -Severity 'INFO' -Message "no session projections found"
    return
  }
  $danger = 0
  foreach ($file in $files) {
    $text = Read-TextFile $file.FullName
    if ($null -ne $text -and $text -match '"sandboxMode"\s*:\s*\{[^}]*"danger-full-access"') { $danger++ }
  }
  $newest = $files[0]
  $newestText = Read-TextFile $newest.FullName
  $newestDanger = $null -ne $newestText -and $newestText -match '"sandboxMode"\s*:\s*\{[^}]*"danger-full-access"'
  if ($newestDanger) {
    Add-Finding -Id 'session-preset' -Severity 'FAIL' `
      -Message "the newest session (and $danger of $($files.Count) projections) records danger-full-access" `
      -Evidence "$($newest.FullName)"
  } elseif ($danger -gt 0) {
    Add-Finding -Id 'session-preset' -Severity 'WARN' `
      -Message "$danger older session projection(s) record danger-full-access; the newest does not"
  } else {
    Add-Finding -Id 'session-preset' -Severity 'INFO' -Message "no session projection records danger-full-access"
  }
}

function Test-CompactionPolicy {
  param([string]$Root)
  $patch = Join-Path $Root 'home\profiles\web\cordis.patch.yml'
  if (-not (Test-Path -LiteralPath $patch)) {
    Add-Finding -Id 'compaction-policy' -Severity 'WARN' -Message "profile patch not found: $patch"
    return
  }
  $text = Read-TextFile $patch
  if ($null -eq $text) {
    Add-Finding -Id 'compaction-policy' -Severity 'WARN' -Message "profile patch could not be read"
    return
  }
  if ($text -match 'autoCompact\s*:\s*false') {
    Add-Finding -Id 'compaction-policy' -Severity 'INFO' -Message "compaction is manual-only (autoCompact: false)"
  } else {
    Add-Finding -Id 'compaction-policy' -Severity 'WARN' -Message "autoCompact is not explicitly false" -Evidence $patch
  }
  if ($text -match 'guardPercent\s*:\s*72') {
    Add-Finding -Id 'compaction-guard' -Severity 'INFO' -Message "pre-request guard at 72%"
  } else {
    Add-Finding -Id 'compaction-guard' -Severity 'WARN' -Message "guardPercent: 72 not found" -Evidence $patch
  }
  $scriptMatch = [regex]::Match($text, "backupScript\s*:\s*'([^']+)'")
  if (-not $scriptMatch.Success) {
    Add-Finding -Id 'compaction-restorepoint' -Severity 'WARN' -Message "restorePoint.backupScript not configured"
  } else {
    $scriptPath = $scriptMatch.Groups[1].Value
    if (Test-Path -LiteralPath $scriptPath) {
      Add-Finding -Id 'compaction-restorepoint' -Severity 'INFO' -Message "restore-point backup script exists" -Evidence $scriptPath
    } else {
      Add-Finding -Id 'compaction-restorepoint' -Severity 'FAIL' -Message "restorePoint.backupScript does not exist" -Evidence $scriptPath
    }
  }
  $dirMatch = [regex]::Match($text, "snapshotsDir\s*:\s*'([^']+)'")
  if ($dirMatch.Success -and -not (Test-Path -LiteralPath $dirMatch.Groups[1].Value)) {
    Add-Finding -Id 'compaction-snapshots-dir' -Severity 'WARN' `
      -Message "restore-point snapshotsDir does not exist yet; exercise -DryRun before the first real compaction" `
      -Evidence $dirMatch.Groups[1].Value
  }
}

function Test-Autostart {
  param([string]$Root)
  $folders = @(
    (Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\Startup'),
    (Join-Path $env:ProgramData 'Microsoft\Windows\Start Menu\Programs\Startup')
  )
  $found = 0
  foreach ($folder in $folders) {
    if (-not (Test-Path -LiteralPath $folder)) { continue }
    foreach ($link in @(Get-ChildItem -LiteralPath $folder -Filter '*.lnk' -File -ErrorAction SilentlyContinue)) {
      if ($link.Name -notmatch 'linhome') { continue }
      $found++
      $shell = New-Object -ComObject WScript.Shell
      try {
        $shortcut = $shell.CreateShortcut($link.FullName)
        $shortcutArgs = [string]$shortcut.Arguments
        if ($shortcutArgs -notmatch '(-NoOpen|--no-open)') {
          Add-Finding -Id 'autostart-browser' -Severity 'WARN' `
            -Message "startup shortcut opens a browser (no -NoOpen): $($link.Name)" `
            -Evidence "target $($shortcut.TargetPath) args $shortcutArgs"
        } else {
          Add-Finding -Id 'autostart-browser' -Severity 'INFO' -Message "startup shortcut uses -NoOpen: $($link.Name)"
        }
      } finally {
        [void][System.Runtime.InteropServices.Marshal]::ReleaseComObject($shell)
      }
    }
  }
  if ($found -eq 0) {
    Add-Finding -Id 'autostart-browser' -Severity 'INFO' -Message "no Linhome startup shortcut found"
  }
}

function Test-Listeners {
  param([string]$Root)
  if ($env:OS -ne 'Windows_NT') { return }
  $nodes = @(Get-CimInstance Win32_Process -Filter "Name='node.exe'" -ErrorAction SilentlyContinue |
    Where-Object { $_.CommandLine -match 'Linhome' -and $_.CommandLine -match 'bin\.js' -and $_.CommandLine -match 'web' })
  if ($nodes.Count -eq 0) {
    Add-Finding -Id 'listener-bind' -Severity 'INFO' -Message "no Linhome web server process is running"
  } else {
    $bad = @()
    foreach ($node in $nodes) {
      $listeners = @(Get-NetTCPConnection -State Listen -OwningProcess $node.ProcessId -ErrorAction SilentlyContinue)
      foreach ($listener in $listeners) {
        if ($listener.LocalAddress -notin @('127.0.0.1', '::1')) {
          $bad += "$($listener.LocalAddress):$($listener.LocalPort)"
        }
      }
    }
    if ($bad.Count -gt 0) {
      Add-Finding -Id 'listener-bind' -Severity 'FAIL' -Message "Linhome web listener is not loopback-only: $($bad -join ', ')"
    } else {
      Add-Finding -Id 'listener-bind' -Severity 'INFO' -Message "Linhome web listeners are loopback-only"
    }
  }
  $go2rtc = @(Get-CimInstance Win32_Process -Filter "Name LIKE 'go2rtc%'" -ErrorAction SilentlyContinue)
  if ($go2rtc.Count -gt 0) {
    $wild = @()
    foreach ($proc in $go2rtc) {
      foreach ($listener in @(Get-NetTCPConnection -State Listen -OwningProcess $proc.ProcessId -ErrorAction SilentlyContinue)) {
        if ($listener.LocalAddress -in @('0.0.0.0', '::')) { $wild += "$($listener.LocalAddress):$($listener.LocalPort)" }
      }
    }
    if ($wild.Count -gt 0) {
      Add-Finding -Id 'go2rtc-network' -Severity 'FAIL' `
        -Message "go2rtc listens on all interfaces: $($wild -join ', '); check its firewall allow rules and bind it to 127.0.0.1"
    } else {
      Add-Finding -Id 'go2rtc-network' -Severity 'INFO' -Message "go2rtc is loopback-bound"
    }
  }
}

function Test-Plugins {
  param([string]$Root)
  $manifest = Join-Path $Root 'home\profiles\web\package.json'
  if (-not (Test-Path -LiteralPath $manifest)) {
    Add-Finding -Id 'plugin-sources' -Severity 'WARN' -Message "profile package.json not found: $manifest"
    return
  }
  try {
    $json = Read-TextFile $manifest | ConvertFrom-Json
  } catch {
    Add-Finding -Id 'plugin-sources' -Severity 'WARN' -Message "profile package.json is not valid JSON"
    return
  }
  $outside = @()
  if ($null -ne $json.dependencies) {
    foreach ($property in $json.dependencies.PSObject.Properties) {
      $spec = [string]$property.Value
      if ($spec -match '^file:') {
        $target = $spec.Substring(5)
        $resolved = if ([System.IO.Path]::IsPathRooted($target)) { $target } else { Join-Path (Split-Path -Parent $manifest) $target }
        $resolvedFull = [System.IO.Path]::GetFullPath($resolved)
        $rootFull = [System.IO.Path]::GetFullPath($Root).TrimEnd('\') + '\'
        if (-not $resolvedFull.StartsWith($rootFull, [System.StringComparison]::OrdinalIgnoreCase)) {
          $outside += "$($property.Name) -> $resolvedFull"
        }
      }
    }
  }
  if ($outside.Count -gt 0) {
    Add-Finding -Id 'plugin-sources' -Severity 'WARN' `
      -Message "$($outside.Count) plugin(s) load from outside the kit; treat them as host code" `
      -Evidence ($outside -join '; ')
  } else {
    Add-Finding -Id 'plugin-sources' -Severity 'INFO' -Message "file: plugins resolve inside the kit (or none are installed)"
  }
}

function Test-CredentialShape {
  param([string]$Root)
  $cred = Join-Path $Root 'home\.credentials.yaml'
  if (-not (Test-Path -LiteralPath $cred)) {
    Add-Finding -Id 'credential-shape' -Severity 'INFO' -Message "no .credentials.yaml"
    return
  }
  $text = Read-TextFile $cred
  if ($null -eq $text) {
    Add-Finding -Id 'credential-shape' -Severity 'WARN' -Message ".credentials.yaml could not be read"
    return
  }
  if ($text -match '(?m)^\s*DEEPSEEK_API_KEY:\s*sk-') {
    Add-Finding -Id 'credential-shape' -Severity 'FAIL' `
      -Message ".credentials.yaml holds a plaintext API key ref (sk- shape); Windows ACL is the only fence" `
      -Evidence $cred
  }
  $secretCount = ([regex]::Matches($text, '(?m)^\s+secret:\s*[A-Za-z0-9_\-]{43}\s*$')).Count
  if ($secretCount -gt 0) {
    Add-Finding -Id 'credential-session-secrets' -Severity 'WARN' `
      -Message "$secretCount browser-session signing secret(s) are stored in plain YAML (base64, not encrypted)" `
      -Evidence $cred
  }
}

function Invoke-HouseAudit {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [switch]$SkipLiveChecks
  )
  $script:Findings.Clear()
  if (-not (Test-Path -LiteralPath $Root)) {
    Add-Finding -Id 'kit-missing' -Severity 'FAIL' -Message "kit root does not exist: $Root"
    return
  }
  $Root = [System.IO.Path]::GetFullPath($Root)
  Test-LauncherBind -Root $Root
  Test-TokenArtifacts -Root $Root
  Get-AclFindings -Path (Join-Path $Root 'home') -FindingId 'home-acl' -Label 'home' -ReadIsCritical
  Get-AclFindings -Path (Join-Path $Root 'home\.credentials.yaml') -FindingId 'credential-acl' -Label '.credentials.yaml' -ReadIsCritical
  Get-AclFindings -Path (Join-Path $Root 'launcher.log') -FindingId 'log-acl' -Label 'launcher.log' -ReadIsCritical
  Test-SessionPermission -Root $Root
  Test-CompactionPolicy -Root $Root
  if (-not $SkipLiveChecks) {
    Test-Autostart -Root $Root
    Test-Listeners -Root $Root
  }
  Test-Plugins -Root $Root
  Test-CredentialShape -Root $Root
}

function Write-Report {
  param([switch]$AsJson, [switch]$SuppressOutput)
  $fails = @($script:Findings | Where-Object { $_.Severity -eq 'FAIL' })
  $warns = @($script:Findings | Where-Object { $_.Severity -eq 'WARN' })
  if ($AsJson) {
    $payload = [pscustomobject]@{
      ok = ($fails.Count -eq 0)
      failCount = $fails.Count
      warnCount = $warns.Count
      findings = $script:Findings
    }
    $payload | ConvertTo-Json -Depth 5
  } elseif (-not $SuppressOutput) {
    foreach ($finding in $script:Findings) {
      $line = '[' + $finding.Severity + '] ' + $finding.Id + ': ' + $finding.Message
      if ($finding.Evidence -ne '') { $line += ' (' + $finding.Evidence + ')' }
      Write-Output $line
    }
    Write-Output ''
    Write-Output ("house-a-hardening: {0} FAIL, {1} WARN" -f $fails.Count, $warns.Count)
  }
}

# --- SelfTest: offline proof that the checks fire ---------------------------

function Set-OwnerOnlyAcl {
  param([string]$Path)
  # Keep fixtures independent of the machine's %TEMP% inheritance: owner, SYSTEM
  # and Administrators only. This mirrors the recommended live-home ACL.
  $owner = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
  & icacls.exe $Path /inheritance:r /grant:r "${owner}:(OI)(CI)F" /grant:r '*S-1-5-18:(OI)(CI)F' /grant:r '*S-1-5-32-544:(OI)(CI)F' *> $null
}

function New-FixtureKit {
  param(
    [Parameter(Mandatory = $true)][string]$Dir,
    [switch]$Clean
  )
  New-Item -ItemType Directory -Path (Join-Path $Dir 'tools\portable') -Force | Out-Null
  New-Item -ItemType Directory -Path (Join-Path $Dir 'home\profiles\web') -Force | Out-Null
  New-Item -ItemType Directory -Path (Join-Path $Dir 'home\storages\session_projcache\sessions') -Force | Out-Null
  Set-OwnerOnlyAcl -Path (Join-Path $Dir 'home')
  $hostLine = if ($Clean) { "'web', '--host', '127.0.0.1'" } else { "'web', '--host', '0.0.0.0'" }
  $launcher = "# fixture launcher`n`$arguments = @($hostLine)`n"
  Set-Content -LiteralPath (Join-Path $Dir 'tools\portable\launcher.ps1') -Value $launcher -Encoding Ascii
  $patch = "autoCompact: false`nguardPercent: 72`nsnapshotsDir: '$Dir\snaps'`n"
  Set-Content -LiteralPath (Join-Path $Dir 'home\profiles\web\cordis.patch.yml') -Value $patch -Encoding Ascii
  if (-not $Clean) {
    Set-Content -LiteralPath (Join-Path $Dir 'start.txt') -Value 'dsh web: http://127.0.0.1:1/?token=fixture-token' -Encoding Ascii
    Set-Content -LiteralPath (Join-Path $Dir 'launcher.log') -Value 'prefix`ndsh web: http://127.0.0.1:1/?token=fixture-token' -Encoding Ascii
    $cred = "version: 1`nrefs:`n  DEEPSEEK_API_KEY: sk-fixture-not-a-real-key`n"
    Set-Content -LiteralPath (Join-Path $Dir 'home\.credentials.yaml') -Value $cred -Encoding Ascii
    $manifest = '{ "dependencies": { "@local/x": "file:D:/outside/x" } }'
    Set-Content -LiteralPath (Join-Path $Dir 'home\profiles\web\package.json') -Value $manifest -Encoding Ascii
    $session = '{ "sandboxMode": { "val": "danger-full-access" } }'
    Set-Content -LiteralPath (Join-Path $Dir 'home\storages\session_projcache\sessions\a.json') -Value $session -Encoding Ascii
  }
}

function Invoke-SelfTest {
  $root = Join-Path $env:TEMP ('house-a-hardening-selftest-' + [guid]::NewGuid().ToString('N'))
  $bad = Join-Path $root 'bad'
  $good = Join-Path $root 'good'
  try {
    New-FixtureKit -Dir $bad
    New-FixtureKit -Dir $good -Clean
    Invoke-HouseAudit -Root $bad -SkipLiveChecks
    $badFindings = @($script:Findings | ForEach-Object { $_.Id })
    $expected = @('token-start-txt', 'token-launcher-log', 'session-preset', 'plugin-sources', 'credential-shape', 'launcher-wildcard')
    $missing = @($expected | Where-Object { $badFindings -notcontains $_ })
    if ($missing.Count -gt 0) {
      Write-Output ("SELFTEST FAIL: bad fixture was not detected for: " + ($missing -join ', '))
      return 1
    }
    Invoke-HouseAudit -Root $good -SkipLiveChecks
    $goodFails = @($script:Findings | Where-Object { $_.Severity -eq 'FAIL' })
    if ($goodFails.Count -gt 0) {
      Write-Output ("SELFTEST FAIL: clean fixture produced " + $goodFails.Count + " FAIL finding(s):")
      $goodFails | ForEach-Object { Write-Output ("  " + $_.Id + ": " + $_.Message) }
      return 1
    }
    Write-Output "SELFTEST PASS: bad fixture detected, clean fixture clean"
    return 0
  } finally {
    Remove-Item -LiteralPath $root -Recurse -Force -ErrorAction SilentlyContinue
  }
}

# --- main ------------------------------------------------------------------

if ($SelfTest) {
  $exit = Invoke-SelfTest
  exit $exit
}

if ([string]::IsNullOrWhiteSpace($KitRoot)) {
  if (-not [string]::IsNullOrWhiteSpace($env:LINHOME_KIT_ROOT)) { $KitRoot = $env:LINHOME_KIT_ROOT }
  elseif (Test-Path -LiteralPath 'C:\Linhome') { $KitRoot = 'C:\Linhome' }
  else {
    Write-Error 'no -KitRoot given and C:\Linhome does not exist'
    exit 2
  }
}

Invoke-HouseAudit -Root $KitRoot
if ($PassThru) { $script:Findings } else { Write-Report -AsJson:$Json }
$fails = @($script:Findings | Where-Object { $_.Severity -eq 'FAIL' })
if ($fails.Count -gt 0) { exit 1 }
exit 0
