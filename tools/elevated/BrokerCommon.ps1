# Shared core for the Linhome elevated broker under tools\elevated.
#
# The broker is a narrow privileged helper. It runs as SYSTEM from a boot
# scheduled task installed by an administrator, serves one JSON job per named
# pipe connection at \\.\pipe\LinhomeElevated, validates the job against a
# strict allowlist and an administrator-owned policy file, executes one fixed
# implementation, appends audit lines, and returns one JSON response. It is not
# a general admin shell: there is no arbitrary command, no script path, no
# wildcard and no free-form argument.
#
# This file is dot-sourced by Start-Broker.ps1 (the SYSTEM host),
# Invoke-Elevated.ps1 (the normal-user client) and Test-Broker.ps1 (the
# unprivileged suite), so the policy reader, validator, audit writer and pipe
# helpers are implemented once. Layout, threat model and install steps are
# documented in docs\ELEVATED-BROKER.md.
#
# Windows PowerShell 5.1 and built-in cmdlets only. This file stays ASCII so 5.1
# reads it without a BOM.
#
# Process exit codes used by the scripts in this directory:
#   0  success
#   1  runtime, I/O or protocol failure
#   2  usage error: invalid argument or parameter
#   3  refused: broker absent, server identity mismatch, elevation required,
#      or a policy/ACL safety rule failed
#   4  denied by the operation allowlist or by job/argument validation
#   5  the allowed operation was attempted and failed

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:BrokerSchemaVersion = 1
$script:BrokerProtocolVersion = 1
$script:BrokerTaskName = 'LinhomeElevatedBroker'
$script:BrokerDefaultPipeName = 'LinhomeElevated'
$script:BrokerDefaultPolicyPath = Join-Path $env:ProgramData 'Linhome\elevated\policy.json'
$script:BrokerDefaultAuditPath = Join-Path $env:ProgramData 'Linhome\elevated\audit.jsonl'
$script:BrokerDefaultBrokerVersion = '1.0.0'
$script:BrokerMaxJobBytes = 65536
$script:BrokerReadTimeoutSeconds = 10
$script:BrokerMaxAuditTail = 500
$script:BrokerDefaultAuditTail = 50
$script:BrokerMaxPolicyBytes = 262144
$script:BrokerMaxResponseBytes = 4194304

$script:BrokerExitOk = 0
$script:BrokerExitRuntime = 1
$script:BrokerExitUsage = 2
$script:BrokerExitRefused = 3
$script:BrokerExitDenied = 4
$script:BrokerExitExecution = 5

$script:BrokerSystemSid = 'S-1-5-18'
$script:BrokerAdministratorsSid = 'S-1-5-32-544'
$script:BrokerTrustedInstallerSid = 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464'
$script:BrokerTrustedSids = @(
  $script:BrokerSystemSid,
  $script:BrokerAdministratorsSid,
  $script:BrokerTrustedInstallerSid
)
# Broad well-known groups that must never appear in allowedCallers or in a
# writable ACE on the policy/install directory.
$script:BrokerRiskySids = @(
  'S-1-1-0',
  'S-1-5-7',
  'S-1-5-11',
  'S-1-5-32-545',
  'S-1-5-32-546',
  'S-1-5-32-547',
  'S-1-5-32-555',
  'S-1-5-32-559'
)
$script:BrokerRiskySidNames = @(
  'Everyone',
  'ANONYMOUS LOGON',
  'Authenticated Users',
  'Users',
  'Guests',
  'Power Users',
  'Remote Desktop Users',
  'Performance Log Users'
)

$script:BrokerOperationNames = @(
  'FormatVolume',
  'MountVeraCrypt',
  'DismountVeraCrypt',
  'SetPowerSetting',
  'RestartService',
  'ReadAudit'
)
$script:BrokerOperationArgumentNames = @{
  'FormatVolume'      = @('letter', 'fileSystem', 'label', 'confirm')
  'MountVeraCrypt'    = @('slot', 'password')
  'DismountVeraCrypt' = @('slot')
  'SetPowerSetting'   = @('setting', 'value')
  'RestartService'    = @('name')
  'ReadAudit'         = @('tail')
}
$script:BrokerPowerSettingNames = @('sleep-ac', 'sleep-dc', 'lid-ac', 'lid-dc')
$script:BrokerFileSystemNames = @('NTFS', 'exFAT', 'FAT32')
$script:BrokerLidActionNames = @('sleep', 'do-nothing')
$script:BrokerSidPattern = '^S-1-[0-9]+(-[0-9]+)+$'
$script:BrokerTokenPattern = '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'
$script:BrokerSlotPattern = '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'
$script:BrokerDriveLetterPattern = '^[A-Za-z]$'
$script:BrokerLabelPattern = '^[A-Za-z0-9][A-Za-z0-9 _-]{0,31}$'
$script:BrokerConfirmPattern = '^FORMAT [A-Z]:$'

$script:BrokerUtf8 = New-Object System.Text.UTF8Encoding($false)
$script:BrokerStartedAtUtc = [DateTime]::UtcNow.ToString('o')

# --- native helpers ---------------------------------------------------------

$script:BrokerNativeSource = @'
using System;
using System.Runtime.InteropServices;
using System.Security.Principal;
using System.Text;

namespace LinhomeElevated
{
    public static class Native
    {
        [DllImport("kernel32.dll", SetLastError = true)]
        public static extern bool GetNamedPipeClientProcessId(IntPtr pipe, out uint clientPid);

        [DllImport("kernel32.dll", SetLastError = true)]
        public static extern bool GetNamedPipeServerProcessId(IntPtr pipe, out uint serverPid);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern IntPtr OpenProcess(uint access, bool inheritHandle, uint processId);

        [DllImport("advapi32.dll", SetLastError = true)]
        private static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);

        [DllImport("advapi32.dll", SetLastError = true)]
        private static extern bool GetTokenInformation(IntPtr token, int infoClass, IntPtr info, uint infoLength, out uint returnLength);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool CloseHandle(IntPtr handle);

        [DllImport("advapi32.dll", SetLastError = true)]
        private static extern uint GetSecurityInfo(IntPtr handle, int objectType, uint securityInfo, out IntPtr owner, out IntPtr group, out IntPtr dacl, out IntPtr sacl, out IntPtr securityDescriptor);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern IntPtr LocalFree(IntPtr handle);

        public static string GetProcessOwnerSid(uint processId, out int error)
        {
            error = 0;
            IntPtr process = OpenProcess(0x1000, false, processId);
            if (process == IntPtr.Zero)
            {
                error = Marshal.GetLastWin32Error();
                return null;
            }
            try
            {
                IntPtr token;
                if (!OpenProcessToken(process, 0x0008, out token))
                {
                    error = Marshal.GetLastWin32Error();
                    return null;
                }
                try
                {
                    uint length = 0;
                    GetTokenInformation(token, 1, IntPtr.Zero, 0, out length);
                    if (length == 0)
                    {
                        error = Marshal.GetLastWin32Error();
                        return null;
                    }
                    IntPtr buffer = Marshal.AllocHGlobal((int)length);
                    try
                    {
                        if (!GetTokenInformation(token, 1, buffer, length, out length))
                        {
                            error = Marshal.GetLastWin32Error();
                            return null;
                        }
                        IntPtr sidPointer = Marshal.ReadIntPtr(buffer);
                        return new SecurityIdentifier(sidPointer).Value;
                    }
                    finally
                    {
                        Marshal.FreeHGlobal(buffer);
                    }
                }
                finally
                {
                    CloseHandle(token);
                }
            }
            finally
            {
                CloseHandle(process);
            }
        }

        public static string GetPipeOwnerSid(IntPtr pipeHandle, out int error)
        {
            error = 0;
            IntPtr owner = IntPtr.Zero;
            IntPtr group = IntPtr.Zero;
            IntPtr dacl = IntPtr.Zero;
            IntPtr sacl = IntPtr.Zero;
            IntPtr descriptor = IntPtr.Zero;
            uint status = GetSecurityInfo(pipeHandle, 6, 1, out owner, out group, out dacl, out sacl, out descriptor);
            if (status != 0)
            {
                error = (int)status;
                return null;
            }
            try
            {
                return owner == IntPtr.Zero ? null : new SecurityIdentifier(owner).Value;
            }
            finally
            {
                if (descriptor != IntPtr.Zero)
                {
                    LocalFree(descriptor);
                }
            }
        }
    }
}
'@

if (-not ('LinhomeElevated.Native' -as [type])) {
  Add-Type -TypeDefinition $script:BrokerNativeSource -ErrorAction Stop
}

# --- small JSON and identity helpers ---------------------------------------

function ConvertTo-BrokerJsonLine {
  param([Parameter(Mandatory = $true)]$Object)
  return (ConvertTo-Json -InputObject $Object -Compress -Depth 8)
}

function Test-BrokerJsonObject {
  # A strict JSON-object check. ConvertFrom-Json in Windows PowerShell 5.1
  # returns PSCustomObject for objects, but arrays and strings can also satisfy
  # the loose [pscustomobject] type accelerator check, so test the real type.
  param($Value)
  if ($null -eq $Value) { return $false }
  if ($Value -is [System.Array]) { return $false }
  if ($Value -is [string]) { return $false }
  if ($Value -is [System.ValueType]) { return $false }
  if ($Value -is [System.Collections.IDictionary]) { return $false }
  return ($Value.GetType().FullName -eq 'System.Management.Automation.PSCustomObject')
}

function Get-BrokerJsonProperty {
  param($Object, [string]$Name)
  if (-not (Test-BrokerJsonObject $Object)) { return $null }
  $property = $Object.PSObject.Properties[$Name]
  if ($null -eq $property) { return $null }
  # PowerShell unrolls single-element arrays returned from a function; keep
  # JSON array values intact for the policy reader and job validator.
  if ($property.Value -is [System.Array]) { return ,$property.Value }
  return $property.Value
}

function Test-BrokerJsonProperty {
  param($Object, [string]$Name)
  if (-not (Test-BrokerJsonObject $Object)) { return $false }
  return ($null -ne $Object.PSObject.Properties[$Name])
}

function Get-BrokerJsonPropertyNames {
  param($Object)
  if (-not (Test-BrokerJsonObject $Object)) { return @() }
  $names = @()
  foreach ($property in $Object.PSObject.Properties) { $names += [string]$property.Name }
  return @($names)
}

function Get-BrokerCurrentUserSid {
  return ([System.Security.Principal.WindowsIdentity]::GetCurrent()).User.Value
}

function Get-BrokerCurrentUserName {
  return ([System.Security.Principal.WindowsIdentity]::GetCurrent()).Name
}

function Test-BrokerIsSystemUser {
  return ((Get-BrokerCurrentUserSid) -eq $script:BrokerSystemSid)
}

function Test-BrokerIsAdministrator {
  $identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
  $principal = New-Object System.Security.Principal.WindowsPrincipal($identity)
  return $principal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Resolve-BrokerSidFromIdentity {
  param([string]$Identity)
  if ([string]::IsNullOrWhiteSpace($Identity)) { return $null }
  if ($Identity -match $script:BrokerSidPattern) { return $Identity }
  try {
    $account = New-Object System.Security.Principal.NTAccount($Identity)
    $sid = $account.Translate([System.Security.Principal.SecurityIdentifier])
    return $sid.Value
  } catch {
    return $null
  }
}

function Get-BrokerAccountNameFromSid {
  param([string]$Sid)
  if ([string]::IsNullOrWhiteSpace($Sid)) { return '' }
  try {
    $sidObject = New-Object System.Security.Principal.SecurityIdentifier($Sid)
    return $sidObject.Translate([System.Security.Principal.NTAccount]).Value
  } catch {
    return $Sid
  }
}

function Test-BrokerSidLike {
  param([string]$Sid)
  if (-not ($Sid -is [string])) { return $false }
  return ($Sid -match $script:BrokerSidPattern)
}

function Get-BrokerProcessOwnerSid {
  param([int]$ProcessId)
  $errorCode = 0
  $sid = [LinhomeElevated.Native]::GetProcessOwnerSid([uint32]$ProcessId, [ref]$errorCode)
  return [pscustomobject]@{ Ok = ($null -ne $sid); Sid = $sid; ErrorCode = $errorCode }
}

function Get-BrokerPipeOwnerSid {
  param([IntPtr]$PipeHandle)
  $errorCode = 0
  $sid = [LinhomeElevated.Native]::GetPipeOwnerSid($PipeHandle, [ref]$errorCode)
  return [pscustomobject]@{ Ok = ($null -ne $sid); Sid = $sid; ErrorCode = $errorCode }
}

function Get-BrokerNamedPipeClientProcessId {
  param([IntPtr]$PipeHandle)
  $clientProcessId = [uint32]0
  $ok = [LinhomeElevated.Native]::GetNamedPipeClientProcessId($PipeHandle, [ref]$clientProcessId)
  return [pscustomobject]@{ Ok = $ok; ProcessId = [int]$clientProcessId; ErrorCode = [Runtime.InteropServices.Marshal]::GetLastWin32Error() }
}

function Get-BrokerNamedPipeServerProcessId {
  param([IntPtr]$PipeHandle)
  $serverProcessId = [uint32]0
  $ok = [LinhomeElevated.Native]::GetNamedPipeServerProcessId($PipeHandle, [ref]$serverProcessId)
  return [pscustomobject]@{ Ok = $ok; ProcessId = [int]$serverProcessId; ErrorCode = [Runtime.InteropServices.Marshal]::GetLastWin32Error() }
}

# --- policy -----------------------------------------------------------------

function Read-BrokerPolicy {
  param([Parameter(Mandatory = $true)][string]$Path)

  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    throw ('policy: file not found: ' + $Path)
  }
  $item = Get-Item -LiteralPath $Path -ErrorAction Stop
  if ($item.Length -gt $script:BrokerMaxPolicyBytes) {
    throw ('policy: file exceeds ' + $script:BrokerMaxPolicyBytes + ' bytes')
  }
  $raw = Get-Content -LiteralPath $Path -Raw -ErrorAction Stop
  try {
    $root = ConvertFrom-Json -InputObject $raw -ErrorAction Stop
  } catch {
    throw ('policy: invalid JSON: ' + $_.Exception.Message)
  }
  if ($null -eq $root -or -not (Test-BrokerJsonObject $root)) {
    throw 'policy: root must be a JSON object'
  }

  $knownTop = @(
    'schemaVersion', 'pipeName', 'auditPath', 'allowedCallers', 'limits',
    'enforceAcl', 'formatVolume', 'veraCrypt', 'power', 'services',
    'description'
  )
  foreach ($name in (Get-BrokerJsonPropertyNames $root)) {
    if ($knownTop -notcontains $name) {
      throw ('policy: unknown top-level field ' + $name)
    }
  }

  $schema = Get-BrokerJsonProperty $root 'schemaVersion'
  if (-not ($schema -is [int] -or $schema -is [long]) -or ([int64]$schema -ne $script:BrokerSchemaVersion)) {
    throw ('policy: schemaVersion must be ' + $script:BrokerSchemaVersion)
  }

  $pipeName = Get-BrokerJsonProperty $root 'pipeName'
  if (-not ($pipeName -is [string]) -or $pipeName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$') {
    throw 'policy: pipeName must be a plain pipe name (no path separators)'
  }

  $auditPath = Get-BrokerJsonProperty $root 'auditPath'
  if (-not ($auditPath -is [string]) -or [string]::IsNullOrWhiteSpace($auditPath) -or -not [System.IO.Path]::IsPathRooted($auditPath)) {
    throw 'policy: auditPath must be an absolute local path'
  }
  $auditPath = [System.IO.Path]::GetFullPath($auditPath)
  if ($auditPath.StartsWith('\\')) {
    throw 'policy: auditPath must not be a UNC path'
  }

  $allowedCallers = @(Read-BrokerPolicyStringArray (Get-BrokerJsonProperty $root 'allowedCallers') 'allowedCallers')
  if ($allowedCallers.Count -eq 0) {
    throw 'policy: allowedCallers must contain at least one SID'
  }
  $seenCallers = @{}
  foreach ($sid in $allowedCallers) {
    if (-not (Test-BrokerSidLike $sid)) {
      throw ('policy: allowedCallers entry is not a SID: ' + $sid)
    }
    if ($script:BrokerRiskySids -contains $sid) {
      throw ('policy: allowedCallers must not contain a broad group SID: ' + $sid)
    }
    if ($seenCallers.ContainsKey($sid)) {
      throw ('policy: duplicate allowedCallers entry: ' + $sid)
    }
    $seenCallers[$sid] = $true
  }

  $maxJobBytes = $script:BrokerMaxJobBytes
  $readTimeoutSeconds = $script:BrokerReadTimeoutSeconds
  $maxAuditTail = $script:BrokerMaxAuditTail
  $limits = Get-BrokerJsonProperty $root 'limits'
  if ($null -ne $limits) {
    if (-not (Test-BrokerJsonObject $limits)) { throw 'policy: limits must be a JSON object' }
    $value = Get-BrokerJsonProperty $limits 'maxJobBytes'
    if ($null -ne $value) {
      if (-not ($value -is [int] -or $value -is [long]) -or [int64]$value -lt 4096 -or [int64]$value -gt 1048576) {
        throw 'policy: limits.maxJobBytes must be an integer between 4096 and 1048576'
      }
      $maxJobBytes = [int]$value
    }
    $value = Get-BrokerJsonProperty $limits 'readTimeoutSeconds'
    if ($null -ne $value) {
      if (-not ($value -is [int] -or $value -is [long]) -or [int64]$value -lt 1 -or [int64]$value -gt 120) {
        throw 'policy: limits.readTimeoutSeconds must be an integer between 1 and 120'
      }
      $readTimeoutSeconds = [int]$value
    }
    $value = Get-BrokerJsonProperty $limits 'maxAuditTail'
    if ($null -ne $value) {
      if (-not ($value -is [int] -or $value -is [long]) -or [int64]$value -lt 1 -or [int64]$value -gt 5000) {
        throw 'policy: limits.maxAuditTail must be an integer between 1 and 5000'
      }
      $maxAuditTail = [int]$value
    }
  }

  $enforceAcl = $true
  $enforceValue = Get-BrokerJsonProperty $root 'enforceAcl'
  if ($null -ne $enforceValue) {
    if ($enforceValue -isnot [bool]) { throw 'policy: enforceAcl must be a boolean' }
    $enforceAcl = [bool]$enforceValue
  }

  $formatLetters = @()
  $formatFileSystems = @()
  $formatVolume = Get-BrokerJsonProperty $root 'formatVolume'
  if ($null -ne $formatVolume) {
    if (-not (Test-BrokerJsonObject $formatVolume)) { throw 'policy: formatVolume must be a JSON object' }
    $letters = @(Read-BrokerPolicyStringArray (Get-BrokerJsonProperty $formatVolume 'allowedLetters') 'formatVolume.allowedLetters')
    $seenLetters = @{}
    foreach ($letter in $letters) {
      if ($letter -notmatch $script:BrokerDriveLetterPattern) {
        throw ('policy: formatVolume.allowedLetters entry is not a drive letter: ' + $letter)
      }
      $upper = $letter.ToUpperInvariant()
      if ($seenLetters.ContainsKey($upper)) { throw ('policy: duplicate format letter: ' + $upper) }
      $seenLetters[$upper] = $true
      $formatLetters += $upper
    }
    $fileSystems = @(Read-BrokerPolicyStringArray (Get-BrokerJsonProperty $formatVolume 'allowedFileSystems') 'formatVolume.allowedFileSystems')
    foreach ($fileSystem in $fileSystems) {
      $canonical = Get-BrokerCanonicalFileSystem $fileSystem
      if ($null -eq $canonical) { throw ('policy: unsupported formatVolume file system: ' + $fileSystem) }
      if ($formatFileSystems -notcontains $canonical) { $formatFileSystems += $canonical }
    }
  }

  $veraCryptExe = ''
  $veraCryptSlots = @{}
  $veraCrypt = Get-BrokerJsonProperty $root 'veraCrypt'
  if ($null -ne $veraCrypt) {
    if (-not (Test-BrokerJsonObject $veraCrypt)) { throw 'policy: veraCrypt must be a JSON object' }
    $exePath = Get-BrokerJsonProperty $veraCrypt 'exePath'
    if ($null -ne $exePath) {
      if (-not ($exePath -is [string])) {
        throw 'policy: veraCrypt.exePath must be a string'
      }
      if (-not [string]::IsNullOrWhiteSpace($exePath)) {
        if (-not [System.IO.Path]::IsPathRooted($exePath) -or $exePath.StartsWith('\\')) {
          throw 'policy: veraCrypt.exePath must be an absolute local path'
        }
        $veraCryptExe = [System.IO.Path]::GetFullPath($exePath)
      }
    }
    $slots = Get-BrokerJsonProperty $veraCrypt 'slots'
    if ($null -ne $slots) {
      if (-not (Test-BrokerJsonObject $slots)) { throw 'policy: veraCrypt.slots must be a JSON object keyed by slot id' }
      foreach ($slotName in (Get-BrokerJsonPropertyNames $slots)) {
        if ($slotName -notmatch $script:BrokerSlotPattern) {
          throw ('policy: invalid veraCrypt slot id: ' + $slotName)
        }
        $slotObject = Get-BrokerJsonProperty $slots $slotName
        if ($null -eq $slotObject -or -not (Test-BrokerJsonObject $slotObject)) {
          throw ('policy: veraCrypt slot ' + $slotName + ' must be a JSON object')
        }
        $container = Get-BrokerJsonProperty $slotObject 'container'
        if (-not ($container -is [string]) -or -not [System.IO.Path]::IsPathRooted($container) -or $container.StartsWith('\\')) {
          throw ('policy: veraCrypt slot ' + $slotName + ' container must be an absolute local path')
        }
        $letter = Get-BrokerJsonProperty $slotObject 'letter'
        if (-not ($letter -is [string]) -or $letter -notmatch $script:BrokerDriveLetterPattern) {
          throw ('policy: veraCrypt slot ' + $slotName + ' letter must be one drive letter')
        }
        $keyfile = Get-BrokerJsonProperty $slotObject 'keyfile'
        if ($null -ne $keyfile) {
          if (-not ($keyfile -is [string])) {
            throw ('policy: veraCrypt slot ' + $slotName + ' keyfile must be a string path')
          }
          if ([string]::IsNullOrWhiteSpace($keyfile)) {
            $keyfile = ''
          } else {
            if (-not [System.IO.Path]::IsPathRooted($keyfile) -or $keyfile.StartsWith('\\')) {
              throw ('policy: veraCrypt slot ' + $slotName + ' keyfile must be an absolute local path')
            }
            $keyfile = [System.IO.Path]::GetFullPath($keyfile)
          }
        } else {
          $keyfile = ''
        }
        $absoluteContainer = [System.IO.Path]::GetFullPath($container)
        $veraCryptSlots[$slotName] = [pscustomobject]@{
          Id        = $slotName
          Container = $absoluteContainer
          Letter    = $letter.ToUpperInvariant()
          Keyfile   = $keyfile
        }
      }
    }
  }

  $powerSettings = @()
  $powerSleepMin = 1
  $powerSleepMax = 180
  $powerLidActions = @()
  $power = Get-BrokerJsonProperty $root 'power'
  if ($null -ne $power) {
    if (-not (Test-BrokerJsonObject $power)) { throw 'policy: power must be a JSON object' }
    $settings = @(Read-BrokerPolicyStringArray (Get-BrokerJsonProperty $power 'allowedSettings') 'power.allowedSettings')
    foreach ($setting in $settings) {
      $canonical = Get-BrokerCanonicalPowerSetting $setting
      if ($null -eq $canonical) { throw ('policy: unsupported power setting: ' + $setting) }
      if ($powerSettings -notcontains $canonical) { $powerSettings += $canonical }
    }
    $value = Get-BrokerJsonProperty $power 'sleepMinutesMin'
    if ($null -ne $value) {
      if (-not ($value -is [int] -or $value -is [long]) -or [int64]$value -lt 1 -or [int64]$value -gt 1440) {
        throw 'policy: power.sleepMinutesMin must be an integer between 1 and 1440'
      }
      $powerSleepMin = [int]$value
    }
    $value = Get-BrokerJsonProperty $power 'sleepMinutesMax'
    if ($null -ne $value) {
      if (-not ($value -is [int] -or $value -is [long]) -or [int64]$value -lt 1 -or [int64]$value -gt 1440) {
        throw 'policy: power.sleepMinutesMax must be an integer between 1 and 1440'
      }
      $powerSleepMax = [int]$value
    }
    if ($powerSleepMin -gt $powerSleepMax) {
      throw 'policy: power.sleepMinutesMin must not exceed power.sleepMinutesMax'
    }
    $actions = @(Read-BrokerPolicyStringArray (Get-BrokerJsonProperty $power 'lidActions') 'power.lidActions')
    foreach ($action in $actions) {
      $canonical = Get-BrokerCanonicalLidAction $action
      if ($null -eq $canonical) { throw ('policy: unsupported lid action: ' + $action) }
      if ($powerLidActions -notcontains $canonical) { $powerLidActions += $canonical }
    }
  }

  $serviceNames = @()
  $services = Get-BrokerJsonProperty $root 'services'
  if ($null -ne $services) {
    if (-not (Test-BrokerJsonObject $services)) { throw 'policy: services must be a JSON object' }
    $names = @(Read-BrokerPolicyStringArray (Get-BrokerJsonProperty $services 'allowedNames') 'services.allowedNames')
    foreach ($name in $names) {
      if ($name -notmatch $script:BrokerTokenPattern) {
        throw ('policy: invalid service name pattern: ' + $name)
      }
      $canonical = ''
      foreach ($known in $serviceNames) {
        if ($known -ieq $name) { $canonical = $known; break }
      }
      if ($canonical -eq '') { $serviceNames += $name }
    }
  }

  return [pscustomobject]@{
    Path                   = [System.IO.Path]::GetFullPath($Path)
    SchemaVersion          = $script:BrokerSchemaVersion
    PipeName               = $pipeName
    AuditPath              = $auditPath
    AllowedCallers         = @($allowedCallers)
    Limits                 = [pscustomobject]@{
      MaxJobBytes        = $maxJobBytes
      ReadTimeoutSeconds = $readTimeoutSeconds
      MaxAuditTail       = $maxAuditTail
    }
    EnforceAcl             = $enforceAcl
    FormatAllowedLetters   = @($formatLetters)
    FormatAllowedFileSystems = @($formatFileSystems)
    VeraCryptExe           = $veraCryptExe
    VeraCryptSlots         = $veraCryptSlots
    PowerAllowedSettings   = @($powerSettings)
    PowerSleepMinutesMin   = $powerSleepMin
    PowerSleepMinutesMax   = $powerSleepMax
    PowerLidActions        = @($powerLidActions)
    ServiceAllowedNames    = @($serviceNames)
  }
}

function Read-BrokerPolicyStringArray {
  param($Value, [string]$Field)
  if ($null -eq $Value) { return @() }
  if ($Value -isnot [System.Array]) {
    throw ('policy: ' + $Field + ' must be a JSON array of strings')
  }
  $items = @()
  foreach ($entry in $Value) {
    if ($entry -isnot [string]) {
      throw ('policy: ' + $Field + ' entries must be strings')
    }
    $items += $entry
  }
  return @($items)
}

function Get-BrokerCanonicalFileSystem {
  param([string]$Value)
  if (-not ($Value -is [string])) { return $null }
  foreach ($known in $script:BrokerFileSystemNames) {
    if ($known -ieq $Value) { return $known }
  }
  return $null
}

function Get-BrokerCanonicalPowerSetting {
  param([string]$Value)
  if (-not ($Value -is [string])) { return $null }
  foreach ($known in $script:BrokerPowerSettingNames) {
    if ($known -ieq $Value) { return $known }
  }
  return $null
}

function Get-BrokerCanonicalLidAction {
  param([string]$Value)
  if (-not ($Value -is [string])) { return $null }
  foreach ($known in $script:BrokerLidActionNames) {
    if ($known -ieq $Value) { return $known }
  }
  return $null
}

# --- ACL safety -------------------------------------------------------------

$script:BrokerLocalAdminMembershipCache = @{}

function Test-BrokerSidIsLocalAdministrator {
  param([string]$Sid)
  if ([string]::IsNullOrEmpty($Sid)) { return $false }
  if ($script:BrokerLocalAdminMembershipCache.ContainsKey($Sid)) {
    return [bool]$script:BrokerLocalAdminMembershipCache[$Sid]
  }
  $isMember = $false
  try {
    $group = Get-CimInstance -ClassName Win32_Group -Filter "LocalAccount=True AND SID='S-1-5-32-544'" -ErrorAction Stop
    if ($null -ne $group) {
      foreach ($member in @(Get-CimAssociatedInstance -InputObject $group -Association Win32_GroupUser -ErrorAction Stop)) {
        $memberProperty = $member.PSObject.Properties['SID']
        if ($null -ne $memberProperty -and [string]$memberProperty.Value -eq $Sid) {
          $isMember = $true
          break
        }
      }
    }
  } catch {
    $isMember = $false
  }
  $script:BrokerLocalAdminMembershipCache[$Sid] = $isMember
  return $isMember
}

function Test-BrokerTrustedIdentity {
  param([string]$Sid)
  if ([string]::IsNullOrEmpty($Sid)) { return $false }
  if ($script:BrokerTrustedSids -contains $Sid) { return $true }
  return (Test-BrokerSidIsLocalAdministrator -Sid $Sid)
}

function Test-BrokerSecuredPath {
  param([Parameter(Mandatory = $true)][string]$Path)

  if (-not (Test-Path -LiteralPath $Path)) {
    return [pscustomobject]@{ Ok = $false; Reason = ('path not found: ' + $Path) }
  }
  try {
    $acl = Get-Acl -LiteralPath $Path -ErrorAction Stop
  } catch {
    return [pscustomobject]@{ Ok = $false; Reason = ('cannot read ACL: ' + $_.Exception.Message) }
  }

  $ownerSid = Resolve-BrokerSidFromIdentity $acl.Owner
  if ($null -eq $ownerSid -or -not (Test-BrokerTrustedIdentity -Sid $ownerSid)) {
    return [pscustomobject]@{ Ok = $false; Reason = ('owner is not SYSTEM/Administrators: ' + $acl.Owner) }
  }

  $rightsMask = [int](
    [System.Security.AccessControl.FileSystemRights]::WriteData -bor
    [System.Security.AccessControl.FileSystemRights]::AppendData -bor
    [System.Security.AccessControl.FileSystemRights]::WriteAttributes -bor
    [System.Security.AccessControl.FileSystemRights]::WriteExtendedAttributes -bor
    [System.Security.AccessControl.FileSystemRights]::Delete -bor
    [System.Security.AccessControl.FileSystemRights]::DeleteSubdirectoriesAndFiles -bor
    [System.Security.AccessControl.FileSystemRights]::ChangePermissions -bor
    [System.Security.AccessControl.FileSystemRights]::TakeOwnership -bor
    [System.Security.AccessControl.FileSystemRights]::Modify -bor
    [System.Security.AccessControl.FileSystemRights]::FullControl
  )
  foreach ($rule in @($acl.Access)) {
    if ($rule.AccessControlType -ne [System.Security.AccessControl.AccessControlType]::Allow) { continue }
    $ruleRights = [int]$rule.FileSystemRights
    if (($ruleRights -band $rightsMask) -eq 0) { continue }
    $identityText = [string]$rule.IdentityReference.Value
    $ruleSid = Resolve-BrokerSidFromIdentity $identityText
    if ($null -eq $ruleSid) {
      return [pscustomobject]@{ Ok = $false; Reason = ('unresolvable ACE identity: ' + $identityText) }
    }
    if (-not (Test-BrokerTrustedIdentity -Sid $ruleSid)) {
      return [pscustomobject]@{ Ok = $false; Reason = ('write access granted to ' + $identityText + ' (' + $ruleSid + ')') }
    }
  }
  return [pscustomobject]@{ Ok = $true; Reason = '' }
}

# --- volume and service probes ---------------------------------------------

function Get-BrokerVolumeInfo {
  param([Parameter(Mandatory = $true)][string]$Letter)

  if ($Letter -notmatch $script:BrokerDriveLetterPattern) {
    throw ('volume: not a drive letter: ' + $Letter)
  }
  $upper = $Letter.ToUpperInvariant()
  $info = [pscustomobject]@{
    Letter         = $upper
    Exists         = $false
    DriveType      = 0
    VolumeName     = ''
    Size           = [int64]0
    IsSystemVolume = $false
    Reason         = ''
  }

  $operatingSystem = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
  $systemDrive = [string]$operatingSystem.SystemDrive
  $systemLetter = ''
  if ($systemDrive.Length -ge 1) { $systemLetter = $systemDrive.Substring(0, 1).ToUpperInvariant() }
  $windowsLetter = $systemLetter
  $windowsDirectory = [string]$operatingSystem.WindowsDirectory
  if ($windowsDirectory.Length -ge 2 -and $windowsDirectory[1] -eq ':') {
    $windowsLetter = $windowsDirectory.Substring(0, 1).ToUpperInvariant()
  }
  if ($upper -eq $systemLetter -or $upper -eq $windowsLetter) {
    $info.IsSystemVolume = $true
    $info.Reason = 'system or boot volume'
    return $info
  }

  $disk = Get-CimInstance -ClassName Win32_LogicalDisk -Filter ("DeviceID='" + $upper + ":'") -ErrorAction SilentlyContinue
  if ($null -eq $disk) {
    $info.Reason = 'no such volume'
    return $info
  }
  $info.Exists = $true
  $info.DriveType = [int]$disk.DriveType
  $info.VolumeName = [string]$disk.VolumeName
  if ($null -ne $disk.Size) { $info.Size = [int64]$disk.Size }
  if (@(2, 3) -notcontains $info.DriveType) {
    $info.Reason = 'drive type ' + $info.DriveType + ' is not fixed or removable'
  }
  return $info
}

# --- audit ------------------------------------------------------------------

function Get-BrokerParamsPreview {
  param($Arguments)
  if ($null -eq $Arguments) { return '' }
  $safe = [ordered]@{}
  $names = @()
  if ($Arguments -is [System.Collections.IDictionary]) {
    $names = @($Arguments.Keys)
  } else {
    foreach ($property in $Arguments.PSObject.Properties) { $names += [string]$property.Name }
  }
  $sensitivePattern = '(?i)^(password|passphrase|secret|token|keyfile|key)$'
  foreach ($name in $names) {
    if ($Arguments -is [System.Collections.IDictionary]) {
      $value = $Arguments[$name]
    } else {
      $value = $Arguments.PSObject.Properties[$name].Value
    }
    if ([string]$name -match $sensitivePattern) {
      $safe[[string]$name] = '<redacted>'
    } else {
      $safe[[string]$name] = $value
    }
  }
  $json = ConvertTo-Json -InputObject $safe -Compress -Depth 4
  $json = [string]$json -replace '[\x00-\x1f]', ' '
  if ($json.Length -gt 240) { $json = $json.Substring(0, 240) + '...' }
  return $json
}

function New-BrokerAuditEntry {
  param(
    [string]$AuditId,
    [string]$RequestId,
    [string]$Operation,
    [string]$Decision,
    [string]$Code,
    [string]$CallerSid,
    [string]$CallerUser,
    [int]$CallerPid,
    $Arguments,
    [string]$Result,
    [string]$Detail,
    [int]$DurationMs
  )
  if ([string]::IsNullOrEmpty($AuditId)) { $AuditId = [guid]::NewGuid().ToString() }
  return [ordered]@{
    schema     = 1
    tsUtc      = [DateTime]::UtcNow.ToString('o')
    auditId    = $AuditId
    requestId  = $RequestId
    operation  = $Operation
    decision   = $Decision
    code       = $Code
    callerSid  = $CallerSid
    callerUser = $CallerUser
    callerPid  = $CallerPid
    params     = (Get-BrokerParamsPreview $Arguments)
    result     = $Result
    detail     = $Detail
    durationMs = $DurationMs
    brokerPid  = $PID
  }
}

function Add-BrokerAuditEntry {
  param(
    [Parameter(Mandatory = $true)][string]$AuditPath,
    [Parameter(Mandatory = $true)]$Entry
  )
  $directory = Split-Path -Parent $AuditPath
  if (-not [string]::IsNullOrWhiteSpace($directory) -and -not (Test-Path -LiteralPath $directory)) {
    New-Item -ItemType Directory -Path $directory -Force -ErrorAction Stop | Out-Null
  }
  $line = ConvertTo-BrokerJsonLine $Entry
  $bytes = $script:BrokerUtf8.GetBytes($line + "`r`n")
  $stream = [System.IO.File]::Open($AuditPath, [System.IO.FileMode]::Append, [System.IO.FileAccess]::Write, [System.IO.FileShare]::Read)
  try {
    $stream.Write($bytes, 0, $bytes.Length)
    $stream.Flush($true)
  } finally {
    $stream.Dispose()
  }
}

function Get-BrokerAuditTail {
  param(
    [Parameter(Mandatory = $true)][string]$AuditPath,
    [Parameter(Mandatory = $true)][int]$Tail
  )
  if ($Tail -lt 1) { throw 'audit: tail must be at least 1' }
  $lines = @()
  if (-not (Test-Path -LiteralPath $AuditPath -PathType Leaf)) { return @() }
  $queue = New-Object 'System.Collections.Generic.Queue[string]'
  $stream = [System.IO.File]::Open($AuditPath, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
  try {
    $reader = New-Object System.IO.StreamReader($stream, $script:BrokerUtf8)
    try {
      while ($true) {
        $line = $reader.ReadLine()
        if ($null -eq $line) { break }
        if ($line.Length -eq 0) { continue }
        $queue.Enqueue($line)
        while ($queue.Count -gt $Tail) { [void]$queue.Dequeue() }
      }
    } finally {
      $reader.Dispose()
    }
  } finally {
    $stream.Dispose()
  }
  return @($queue.ToArray())
}

# --- job parsing and validation --------------------------------------------

function ConvertFrom-BrokerJobJson {
  param(
    [string]$Line,
    [int]$MaxBytes = $script:BrokerMaxJobBytes
  )
  $result = [pscustomobject]@{
    Ok       = $false
    Code     = 'protocol-malformed'
    Error    = ''
    Job      = $null
    RawBytes = 0
  }
  if ($null -eq $Line) {
    $result.Error = 'empty request'
    return $result
  }
  $result.RawBytes = $script:BrokerUtf8.GetByteCount($Line)
  if ($result.RawBytes -gt $MaxBytes) {
    $result.Code = 'protocol-too-large'
    $result.Error = 'job exceeds the maximum request size'
    return $result
  }
  if ([string]::IsNullOrWhiteSpace($Line)) {
    $result.Error = 'empty request'
    return $result
  }
  try {
    $job = ConvertFrom-Json -InputObject $Line -ErrorAction Stop
  } catch {
    $result.Error = 'invalid JSON: ' + $_.Exception.Message
    return $result
  }
  if ($null -eq $job -or -not (Test-BrokerJsonObject $job)) {
    $result.Error = 'job must be a JSON object'
    return $result
  }
  $result.Ok = $true
  $result.Code = 'ok'
  $result.Job = $job
  return $result
}

function New-BrokerArgumentResult {
  param(
    [bool]$Allowed,
    [string]$Code,
    [string]$Error,
    $Arguments
  )
  return [pscustomobject]@{
    Allowed   = $Allowed
    Code      = $Code
    Error     = $Error
    Arguments = $Arguments
  }
}

function Get-BrokerArgumentValue {
  param($Arguments, [string]$Name)
  if ($Arguments -is [System.Collections.IDictionary]) {
    if ($Arguments.Contains($Name)) { return $Arguments[$Name] }
    return $null
  }
  if ($null -eq $Arguments) { return $null }
  $property = $Arguments.PSObject.Properties[$Name]
  if ($null -eq $property) { return $null }
  return $property.Value
}

function Test-BrokerArgumentKeyList {
  param($Arguments, [string[]]$AllowedKeys, [string[]]$RequiredKeys)
  if ($Arguments -isnot [System.Collections.IDictionary] -and -not (Test-BrokerJsonObject $Arguments)) {
    return 'arguments must be a JSON object'
  }
  $names = @()
  if ($Arguments -is [System.Collections.IDictionary]) {
    $names = @($Arguments.Keys)
  } else {
    foreach ($property in $Arguments.PSObject.Properties) { $names += [string]$property.Name }
  }
  foreach ($name in $names) {
    if ($AllowedKeys -notcontains $name) {
      return ('unknown argument ' + $name)
    }
  }
  foreach ($name in $RequiredKeys) {
    $present = $false
    if ($Arguments -is [System.Collections.IDictionary]) {
      $present = $Arguments.Contains($name)
    } else {
      $present = ($null -ne $Arguments.PSObject.Properties[$name])
    }
    if (-not $present) {
      return ('missing required argument ' + $name)
    }
  }
  return ''
}

function Find-BrokerVeraCryptSlot {
  param($Policy, [string]$Slot)
  if ($null -eq $Policy) { return $null }
  foreach ($key in @($Policy.VeraCryptSlots.Keys)) {
    if ([string]$key -ieq $Slot) { return $Policy.VeraCryptSlots[$key] }
  }
  return $null
}

function Test-BrokerFormatVolumeArguments {
  param($Arguments, $Policy, [scriptblock]$VolumeResolver)

  $keyError = Test-BrokerArgumentKeyList -Arguments $Arguments -AllowedKeys $script:BrokerOperationArgumentNames['FormatVolume'] -RequiredKeys @('letter', 'fileSystem')
  if ($keyError -ne '') { return (New-BrokerArgumentResult $false 'denied-invalid-arguments' $keyError $null) }

  $letter = Get-BrokerArgumentValue $Arguments 'letter'
  if (-not ($letter -is [string]) -or $letter -notmatch $script:BrokerDriveLetterPattern) {
    return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'letter must be one ASCII drive letter' $null)
  }
  $letter = $letter.ToUpperInvariant()

  $fileSystem = Get-BrokerArgumentValue $Arguments 'fileSystem'
  $canonicalFileSystem = Get-BrokerCanonicalFileSystem $fileSystem
  if ($null -eq $canonicalFileSystem) {
    return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'fileSystem must be NTFS, exFAT or FAT32' $null)
  }

  $label = Get-BrokerArgumentValue $Arguments 'label'
  if ((Test-BrokerArgumentValuePresent $Arguments 'label') -and (-not ($label -is [string]) -or $label -notmatch $script:BrokerLabelPattern)) {
    return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'label must be 1-32 characters of letters, digits, spaces, underscore or hyphen' $null)
  }

  $confirm = Get-BrokerArgumentValue $Arguments 'confirm'
  $expectedConfirm = 'FORMAT ' + $letter + ':'
  if (-not (Test-BrokerArgumentValuePresent $Arguments 'confirm')) {
    return (New-BrokerArgumentResult $false 'denied-confirm-required' ('FormatVolume requires confirm=' + [char]34 + $expectedConfirm + [char]34) $null)
  }
  if (-not ($confirm -is [string]) -or $confirm -cne $expectedConfirm) {
    return (New-BrokerArgumentResult $false 'denied-confirm-mismatch' ('confirm must be exactly ' + [char]34 + $expectedConfirm + [char]34) $null)
  }

  if ($null -ne $Policy) {
    if ($Policy.FormatAllowedLetters -notcontains $letter) {
      return (New-BrokerArgumentResult $false 'denied-volume-not-allowed' ('volume ' + $letter + ': is not in the policy allowlist') $null)
    }
    if ($Policy.FormatAllowedFileSystems -notcontains $canonicalFileSystem) {
      return (New-BrokerArgumentResult $false 'denied-filesystem-not-allowed' ('file system ' + $canonicalFileSystem + ' is not in the policy allowlist') $null)
    }
    $resolver = $VolumeResolver
    if ($null -eq $resolver) {
      $resolver = { param([string]$DriveLetter) Get-BrokerVolumeInfo -Letter $DriveLetter }
    }
    $volume = $null
    try {
      $volume = & $resolver $letter
    } catch {
      return (New-BrokerArgumentResult $false 'denied-volume-unavailable' ('volume probe failed: ' + $_.Exception.Message) $null)
    }
    if ($null -eq $volume -or -not [bool]$volume.Exists) {
      return (New-BrokerArgumentResult $false 'denied-volume-unavailable' ('no volume at ' + $letter + ':') $null)
    }
    if ([bool]$volume.IsSystemVolume) {
      return (New-BrokerArgumentResult $false 'denied-system-volume' ('refusing to format the system/boot volume ' + $letter + ':') $null)
    }
    if (@(2, 3) -notcontains [int]$volume.DriveType) {
      return (New-BrokerArgumentResult $false 'denied-volume-not-allowed' ('volume ' + $letter + ': is not a fixed or removable drive') $null)
    }
  }

  $normalized = [ordered]@{
    letter     = $letter
    fileSystem = $canonicalFileSystem
    confirm    = $confirm
  }
  if (Test-BrokerArgumentValuePresent $Arguments 'label') { $normalized['label'] = [string]$label }
  return (New-BrokerArgumentResult $true 'ok' '' $normalized)
}

function Test-BrokerMountVeraCryptArguments {
  param($Arguments, $Policy)

  $keyError = Test-BrokerArgumentKeyList -Arguments $Arguments -AllowedKeys $script:BrokerOperationArgumentNames['MountVeraCrypt'] -RequiredKeys @('slot')
  if ($keyError -ne '') { return (New-BrokerArgumentResult $false 'denied-invalid-arguments' $keyError $null) }

  $slot = Get-BrokerArgumentValue $Arguments 'slot'
  if (-not ($slot -is [string]) -or $slot -notmatch $script:BrokerSlotPattern) {
    return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'slot must be a plain slot id' $null)
  }
  $password = Get-BrokerArgumentValue $Arguments 'password'
  if ($null -ne $password) {
    if (-not ($password -is [string])) {
      return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'password must be a string' $null)
    }
    if ($password -match '[\x00-\x1f]') {
      return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'password must not contain control characters' $null)
    }
    if ($password.Length -gt 256) {
      return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'password is longer than 256 characters' $null)
    }
  }

  $normalized = [ordered]@{ slot = $slot }
  if ($null -ne $password) { $normalized['password'] = [string]$password }

  if ($null -ne $Policy) {
    $policySlot = Find-BrokerVeraCryptSlot -Policy $Policy -Slot $slot
    if ($null -eq $policySlot) {
      return (New-BrokerArgumentResult $false 'denied-slot-not-allowed' ('VeraCrypt slot ' + $slot + ' is not in the policy allowlist') $null)
    }
    if ([string]::IsNullOrEmpty($password) -and [string]::IsNullOrEmpty($policySlot.Keyfile)) {
      return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'slot has no keyfile in policy, so password is required' $null)
    }
    if ([string]::IsNullOrEmpty($Policy.VeraCryptExe) -or -not [System.IO.File]::Exists($Policy.VeraCryptExe)) {
      return (New-BrokerArgumentResult $false 'denied-slot-not-allowed' 'VeraCrypt executable is not configured or not installed' $null)
    }
    if (-not [System.IO.File]::Exists($policySlot.Container)) {
      return (New-BrokerArgumentResult $false 'denied-slot-not-allowed' ('container not found: ' + $policySlot.Container) $null)
    }
    if (-not [string]::IsNullOrEmpty($policySlot.Keyfile) -and -not [System.IO.File]::Exists($policySlot.Keyfile)) {
      return (New-BrokerArgumentResult $false 'denied-slot-not-allowed' ('keyfile not found: ' + $policySlot.Keyfile) $null)
    }
    $normalized['slot'] = $policySlot.Id
    $normalized['container'] = $policySlot.Container
    $normalized['letter'] = $policySlot.Letter
    $normalized['keyfile'] = $policySlot.Keyfile
    $normalized['exePath'] = $Policy.VeraCryptExe
  }
  return (New-BrokerArgumentResult $true 'ok' '' $normalized)
}

function Test-BrokerDismountVeraCryptArguments {
  param($Arguments, $Policy)

  $keyError = Test-BrokerArgumentKeyList -Arguments $Arguments -AllowedKeys $script:BrokerOperationArgumentNames['DismountVeraCrypt'] -RequiredKeys @('slot')
  if ($keyError -ne '') { return (New-BrokerArgumentResult $false 'denied-invalid-arguments' $keyError $null) }

  $slot = Get-BrokerArgumentValue $Arguments 'slot'
  if (-not ($slot -is [string]) -or $slot -notmatch $script:BrokerSlotPattern) {
    return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'slot must be a plain slot id' $null)
  }
  $normalized = [ordered]@{ slot = $slot }
  if ($null -ne $Policy) {
    $policySlot = Find-BrokerVeraCryptSlot -Policy $Policy -Slot $slot
    if ($null -eq $policySlot) {
      return (New-BrokerArgumentResult $false 'denied-slot-not-allowed' ('VeraCrypt slot ' + $slot + ' is not in the policy allowlist') $null)
    }
    if ([string]::IsNullOrEmpty($Policy.VeraCryptExe) -or -not [System.IO.File]::Exists($Policy.VeraCryptExe)) {
      return (New-BrokerArgumentResult $false 'denied-slot-not-allowed' 'VeraCrypt executable is not configured or not installed' $null)
    }
    $normalized['slot'] = $policySlot.Id
    $normalized['letter'] = $policySlot.Letter
    $normalized['exePath'] = $Policy.VeraCryptExe
  }
  return (New-BrokerArgumentResult $true 'ok' '' $normalized)
}

function Test-BrokerSetPowerSettingArguments {
  param($Arguments, $Policy)

  $keyError = Test-BrokerArgumentKeyList -Arguments $Arguments -AllowedKeys $script:BrokerOperationArgumentNames['SetPowerSetting'] -RequiredKeys @('setting', 'value')
  if ($keyError -ne '') { return (New-BrokerArgumentResult $false 'denied-invalid-arguments' $keyError $null) }

  $settingValue = Get-BrokerArgumentValue $Arguments 'setting'
  $canonicalSetting = Get-BrokerCanonicalPowerSetting $settingValue
  if ($null -eq $canonicalSetting) {
    return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'setting must be sleep-ac, sleep-dc, lid-ac or lid-dc' $null)
  }

  $sleepMin = 1
  $sleepMax = 180
  if ($null -ne $Policy) {
    if ($Policy.PowerAllowedSettings -notcontains $canonicalSetting) {
      return (New-BrokerArgumentResult $false 'denied-setting-not-allowed' ('power setting ' + $canonicalSetting + ' is not in the policy allowlist') $null)
    }
    $sleepMin = $Policy.PowerSleepMinutesMin
    $sleepMax = $Policy.PowerSleepMinutesMax
  }

  $rawValue = Get-BrokerArgumentValue $Arguments 'value'
  if ($canonicalSetting.StartsWith('sleep-')) {
    if (-not ($rawValue -is [int] -or $rawValue -is [long])) {
      return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'value for a sleep setting must be an integer number of minutes' $null)
    }
    $minutes = [int]$rawValue
    if ($minutes -lt $sleepMin -or $minutes -gt $sleepMax) {
      return (New-BrokerArgumentResult $false 'denied-invalid-arguments' ('sleep minutes must be between ' + $sleepMin + ' and ' + $sleepMax) $null)
    }
    $normalized = [ordered]@{ setting = $canonicalSetting; value = $minutes }
    return (New-BrokerArgumentResult $true 'ok' '' $normalized)
  }

  $lidAction = Get-BrokerCanonicalLidAction $rawValue
  if ($null -eq $lidAction) {
    return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'value for a lid setting must be sleep or do-nothing' $null)
  }
  if ($null -ne $Policy -and $Policy.PowerLidActions -notcontains $lidAction) {
    return (New-BrokerArgumentResult $false 'denied-setting-not-allowed' ('lid action ' + $lidAction + ' is not in the policy allowlist') $null)
  }
  $normalized = [ordered]@{ setting = $canonicalSetting; value = $lidAction }
  return (New-BrokerArgumentResult $true 'ok' '' $normalized)
}

function Test-BrokerRestartServiceArguments {
  param($Arguments, $Policy)

  $keyError = Test-BrokerArgumentKeyList -Arguments $Arguments -AllowedKeys $script:BrokerOperationArgumentNames['RestartService'] -RequiredKeys @('name')
  if ($keyError -ne '') { return (New-BrokerArgumentResult $false 'denied-invalid-arguments' $keyError $null) }

  $name = Get-BrokerArgumentValue $Arguments 'name'
  if (-not ($name -is [string]) -or $name -notmatch $script:BrokerTokenPattern) {
    return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'service name must be a plain service token' $null)
  }
  $canonicalName = $name
  if ($null -ne $Policy) {
    $matched = $null
    foreach ($allowed in @($Policy.ServiceAllowedNames)) {
      if ([string]$allowed -ieq $name) { $matched = [string]$allowed; break }
    }
    if ($null -eq $matched) {
      return (New-BrokerArgumentResult $false 'denied-service-not-allowed' ('service ' + $name + ' is not in the policy allowlist') $null)
    }
    $canonicalName = $matched
  }
  $normalized = [ordered]@{ name = $canonicalName }
  return (New-BrokerArgumentResult $true 'ok' '' $normalized)
}

function Test-BrokerReadAuditArguments {
  param($Arguments, $Policy)

  $keyError = Test-BrokerArgumentKeyList -Arguments $Arguments -AllowedKeys $script:BrokerOperationArgumentNames['ReadAudit'] -RequiredKeys @()
  if ($keyError -ne '') { return (New-BrokerArgumentResult $false 'denied-invalid-arguments' $keyError $null) }

  $maxTail = 5000
  if ($null -ne $Policy) { $maxTail = $Policy.Limits.MaxAuditTail }
  $tail = $script:BrokerDefaultAuditTail
  if (Test-BrokerArgumentValuePresent $Arguments 'tail') {
    $rawTail = Get-BrokerArgumentValue $Arguments 'tail'
    if (-not ($rawTail -is [int] -or $rawTail -is [long])) {
      return (New-BrokerArgumentResult $false 'denied-invalid-arguments' 'tail must be an integer' $null)
    }
    $tail = [int]$rawTail
    if ($tail -lt 1 -or $tail -gt $maxTail) {
      return (New-BrokerArgumentResult $false 'denied-invalid-arguments' ('tail must be between 1 and ' + $maxTail) $null)
    }
  }
  $normalized = [ordered]@{ tail = $tail }
  return (New-BrokerArgumentResult $true 'ok' '' $normalized)
}

function Test-BrokerArgumentValuePresent {
  param($Arguments, [string]$Name)
  if ($null -eq $Arguments) { return $false }
  if ($Arguments -is [System.Collections.IDictionary]) { return $Arguments.Contains($Name) }
  return ($null -ne $Arguments.PSObject.Properties[$Name])
}

function Test-BrokerOperationArguments {
  param(
    [string]$Operation,
    $Arguments,
    $Policy,
    [scriptblock]$VolumeResolver
  )
  switch ($Operation) {
    'FormatVolume' { return (Test-BrokerFormatVolumeArguments -Arguments $Arguments -Policy $Policy -VolumeResolver $VolumeResolver) }
    'MountVeraCrypt' { return (Test-BrokerMountVeraCryptArguments -Arguments $Arguments -Policy $Policy) }
    'DismountVeraCrypt' { return (Test-BrokerDismountVeraCryptArguments -Arguments $Arguments -Policy $Policy) }
    'SetPowerSetting' { return (Test-BrokerSetPowerSettingArguments -Arguments $Arguments -Policy $Policy) }
    'RestartService' { return (Test-BrokerRestartServiceArguments -Arguments $Arguments -Policy $Policy) }
    'ReadAudit' { return (Test-BrokerReadAuditArguments -Arguments $Arguments -Policy $Policy) }
    default {
      return (New-BrokerArgumentResult $false 'denied-unknown-operation' ('unknown operation ' + $Operation) $null)
    }
  }
}

function Test-BrokerJob {
  param(
    [Parameter(Mandatory = $true)]$Job,
    $Policy,
    [string]$CallerSid,
    [int]$CallerPid,
    [scriptblock]$VolumeResolver
  )

  $deny = {
    param([string]$Code, [string]$Message)
    return [pscustomobject]@{ Allowed = $false; Code = $Code; Error = $Message; Operation = $null; Arguments = $null }
  }

  if ($null -eq $Job -or -not (Test-BrokerJsonObject $Job)) {
    return (& $deny 'denied-invalid-job' 'job must be a JSON object')
  }

  $protocol = Get-BrokerJsonProperty $Job 'protocol'
  if (-not ($protocol -is [int] -or $protocol -is [long]) -or ([int64]$protocol -ne $script:BrokerProtocolVersion)) {
    return (& $deny 'denied-invalid-job' ('protocol must be ' + $script:BrokerProtocolVersion))
  }

  $operation = Get-BrokerJsonProperty $Job 'operation'
  if (-not ($operation -is [string]) -or [string]::IsNullOrWhiteSpace($operation)) {
    return (& $deny 'denied-invalid-job' 'operation must be a non-empty string')
  }
  if ($script:BrokerOperationNames -cnotcontains $operation) {
    $caseMatch = $null
    foreach ($known in $script:BrokerOperationNames) { if ($known -ieq $operation) { $caseMatch = $known; break } }
    if ($null -ne $caseMatch) {
      return (& $deny 'denied-unknown-operation' ('operation must use canonical name ' + $caseMatch))
    }
    return (& $deny 'denied-unknown-operation' ('unknown operation ' + $operation))
  }

  $requestId = Get-BrokerJsonProperty $Job 'id'
  if (-not ($requestId -is [string]) -or $requestId -notmatch '^[A-Za-z0-9-]{8,64}$') {
    return (& $deny 'denied-invalid-job' 'id must be 8-64 characters of letters, digits or hyphen')
  }

  $client = Get-BrokerJsonProperty $Job 'client'
  if ($null -eq $client -or -not (Test-BrokerJsonObject $client)) {
    return (& $deny 'denied-invalid-job' 'client must be a JSON object')
  }
  $knownClientFields = @('sid', 'pid', 'user', 'machine', 'requestedAtUtc')
  foreach ($name in (Get-BrokerJsonPropertyNames $client)) {
    if ($knownClientFields -notcontains $name) {
      return (& $deny 'denied-invalid-job' ('unknown client field ' + $name))
    }
  }
  $clientSid = Get-BrokerJsonProperty $client 'sid'
  if (-not (Test-BrokerSidLike $clientSid)) {
    return (& $deny 'denied-invalid-job' 'client.sid must be a SID string')
  }
  $clientPid = Get-BrokerJsonProperty $client 'pid'
  if (-not ($clientPid -is [int] -or $clientPid -is [long]) -or [int64]$clientPid -lt 1 -or [int64]$clientPid -gt 2147483647) {
    return (& $deny 'denied-invalid-job' 'client.pid must be a positive integer')
  }

  if (-not [string]::IsNullOrEmpty($CallerSid)) {
    if (-not (Test-BrokerSidLike $CallerSid)) {
      return (& $deny 'caller-unverifiable' 'the pipe client identity could not be verified')
    }
    if ($clientSid -ne $CallerSid) {
      return (& $deny 'caller-mismatch' 'job client.sid does not match the verified pipe client')
    }
    if ($CallerPid -gt 0 -and [int64]$clientPid -ne [int64]$CallerPid) {
      return (& $deny 'caller-mismatch' 'job client.pid does not match the verified pipe client')
    }
    if ($null -ne $Policy -and $Policy.AllowedCallers -notcontains $CallerSid) {
      return (& $deny 'caller-not-allowed' ('caller ' + (Get-BrokerAccountNameFromSid $CallerSid) + ' is not in the policy allowedCallers list'))
    }
  }

  $arguments = Get-BrokerJsonProperty $Job 'arguments'
  if ($null -eq $arguments) {
    $arguments = [pscustomobject]@{}
  }
  if (-not (Test-BrokerJsonObject $arguments)) {
    return (& $deny 'denied-invalid-job' 'arguments must be a JSON object')
  }

  $argumentResult = Test-BrokerOperationArguments -Operation $operation -Arguments $arguments -Policy $Policy -VolumeResolver $VolumeResolver
  if (-not $argumentResult.Allowed) {
    return [pscustomobject]@{
      Allowed   = $false
      Code      = $argumentResult.Code
      Error     = $argumentResult.Error
      Operation = $operation
      Arguments = $null
    }
  }
  return [pscustomobject]@{
    Allowed   = $true
    Code      = 'ok'
    Error     = ''
    Operation = $operation
    Arguments = $argumentResult.Arguments
  }
}

# --- fixed operation implementations ---------------------------------------

function ConvertTo-BrokerWindowsArgument {
  param([string]$Value)
  if ([string]::IsNullOrEmpty($Value)) { return '""' }
  if ($Value -notmatch '[\s"]') { return $Value }
  $builder = New-Object System.Text.StringBuilder
  [void]$builder.Append('"')
  $backslashes = 0
  foreach ($character in $Value.ToCharArray()) {
    if ($character -eq '\') {
      $backslashes++
      continue
    }
    if ($character -eq [char]34) {
      [void]$builder.Append(('\' * (($backslashes * 2) + 1)))
      [void]$builder.Append('"')
      $backslashes = 0
      continue
    }
    if ($backslashes -gt 0) {
      [void]$builder.Append(('\' * $backslashes))
      $backslashes = 0
    }
    [void]$builder.Append($character)
  }
  if ($backslashes -gt 0) {
    [void]$builder.Append(('\' * ($backslashes * 2)))
  }
  [void]$builder.Append('"')
  return $builder.ToString()
}

function Invoke-BrokerExternalProcess {
  param(
    [Parameter(Mandatory = $true)][string]$FilePath,
    [Parameter(Mandatory = $true)][string[]]$Arguments,
    [int]$TimeoutSeconds = 120
  )
  if (-not [System.IO.File]::Exists($FilePath)) {
    throw ('executable not found: ' + $FilePath)
  }
  $startInfo = New-Object System.Diagnostics.ProcessStartInfo
  $startInfo.FileName = $FilePath
  $startInfo.Arguments = (($Arguments | ForEach-Object { ConvertTo-BrokerWindowsArgument ([string]$_) }) -join ' ')
  $startInfo.UseShellExecute = $false
  $startInfo.CreateNoWindow = $true
  $startInfo.WindowStyle = [System.Diagnostics.ProcessWindowStyle]::Hidden
  $startInfo.RedirectStandardOutput = $true
  $startInfo.RedirectStandardError = $true
  $process = New-Object System.Diagnostics.Process
  $process.StartInfo = $startInfo
  $started = $process.Start()
  if (-not $started) { throw ('failed to start ' + $FilePath) }
  $standardOutputTask = $process.StandardOutput.ReadToEndAsync()
  $standardErrorTask = $process.StandardError.ReadToEndAsync()
  $finished = $process.WaitForExit($TimeoutSeconds * 1000)
  if (-not $finished) {
    try { $process.Kill() } catch { }
    throw ('process timed out after ' + $TimeoutSeconds + ' seconds: ' + $FilePath)
  }
  [void]$process.WaitForExit()
  $standardOutput = $standardOutputTask.Result
  $standardError = $standardErrorTask.Result
  $exitCode = $process.ExitCode
  $process.Dispose()
  return [pscustomobject]@{
    ExitCode = $exitCode
    StdOut   = $standardOutput
    StdErr   = $standardError
  }
}

function Invoke-BrokerFormatVolume {
  param($Arguments, $Policy)
  $letter = [string]$Arguments['letter']
  $fileSystem = [string]$Arguments['fileSystem']
  $volume = Get-BrokerVolumeInfo -Letter $letter
  if (-not $volume.Exists) { throw ('volume ' + $letter + ': disappeared before formatting') }
  if ($volume.IsSystemVolume) { throw ('refusing to format system volume ' + $letter + ':') }
  if (@(2, 3) -notcontains [int]$volume.DriveType) { throw ('volume ' + $letter + ': is no longer fixed or removable') }
  $parameters = @{
    DriveLetter = $letter
    FileSystem  = $fileSystem
    Confirm     = $false
    Force       = $true
    Full        = $false
  }
  if ($Arguments.Contains('label')) {
    $parameters['NewFileSystemLabel'] = [string]$Arguments['label']
  }
  Format-Volume @parameters -ErrorAction Stop | Out-Null
  return [pscustomobject]@{ letter = $letter; fileSystem = $fileSystem; formatted = $true }
}

function Invoke-BrokerVeraCryptMount {
  param($Arguments, $Policy)
  $exePath = [string]$Arguments['exePath']
  $container = [string]$Arguments['container']
  $letter = [string]$Arguments['letter']
  if (-not [System.IO.File]::Exists($container)) { throw ('container not found: ' + $container) }
  $launchArguments = @('/volume', $container, '/letter', $letter, '/quit', '/silent')
  $keyfile = [string]$Arguments['keyfile']
  if (-not [string]::IsNullOrEmpty($keyfile)) {
    $launchArguments += @('/keyfiles', $keyfile)
  }
  $password = [string]$Arguments['password']
  if (-not [string]::IsNullOrEmpty($password)) {
    $launchArguments += @('/password', $password)
  }
  $result = Invoke-BrokerExternalProcess -FilePath $exePath -Arguments $launchArguments -TimeoutSeconds 120
  if ($result.ExitCode -ne 0) {
    throw ('VeraCrypt exited with code ' + $result.ExitCode)
  }
  $mounted = $false
  $deadline = (Get-Date).AddSeconds(20)
  while ((Get-Date) -lt $deadline) {
    if (Test-Path -LiteralPath ($letter + ':\')) { $mounted = $true; break }
    Start-Sleep -Milliseconds 250
  }
  if (-not $mounted) { throw ('VeraCrypt reported success but drive ' + $letter + ': did not appear') }
  return [pscustomobject]@{ slot = [string]$Arguments['slot']; letter = $letter; mounted = $true }
}

function Invoke-BrokerVeraCryptDismount {
  param($Arguments, $Policy)
  $exePath = [string]$Arguments['exePath']
  $letter = [string]$Arguments['letter']
  $result = Invoke-BrokerExternalProcess -FilePath $exePath -Arguments @('/dismount', $letter, '/quit', '/silent') -TimeoutSeconds 120
  if ($result.ExitCode -ne 0) {
    throw ('VeraCrypt dismount exited with code ' + $result.ExitCode)
  }
  $dismounted = $false
  $deadline = (Get-Date).AddSeconds(20)
  while ((Get-Date) -lt $deadline) {
    if (-not (Test-Path -LiteralPath ($letter + ':\'))) { $dismounted = $true; break }
    Start-Sleep -Milliseconds 250
  }
  if (-not $dismounted) { throw ('drive ' + $letter + ': is still present after dismount') }
  return [pscustomobject]@{ slot = [string]$Arguments['slot']; letter = $letter; mounted = $false }
}

function Invoke-BrokerSetPowerSetting {
  param($Arguments, $Policy)
  $setting = [string]$Arguments['setting']
  $value = $Arguments['value']
  $powerCfg = Join-Path $env:SystemRoot 'System32\powercfg.exe'
  if (-not [System.IO.File]::Exists($powerCfg)) { throw 'powercfg.exe not found' }
  $arguments = @()
  switch ($setting) {
    'sleep-ac' {
      $arguments = @('/setacvalueindex', 'SCHEME_CURRENT', 'SUB_SLEEP', 'STANDBYIDLE', [string]([int]$value * 60))
    }
    'sleep-dc' {
      $arguments = @('/setdcvalueindex', 'SCHEME_CURRENT', 'SUB_SLEEP', 'STANDBYIDLE', [string]([int]$value * 60))
    }
    'lid-ac' {
      $lidValue = '0'
      if ([string]$value -eq 'sleep') { $lidValue = '1' }
      $arguments = @('/setacvalueindex', 'SCHEME_CURRENT', 'SUB_BUTTONS', 'LIDACTION', $lidValue)
    }
    'lid-dc' {
      $lidValue = '0'
      if ([string]$value -eq 'sleep') { $lidValue = '1' }
      $arguments = @('/setdcvalueindex', 'SCHEME_CURRENT', 'SUB_BUTTONS', 'LIDACTION', $lidValue)
    }
    default { throw ('unsupported power setting: ' + $setting) }
  }
  $apply = & $powerCfg @arguments 2>&1
  if ($LASTEXITCODE -ne 0) {
    throw ('powercfg failed with exit code ' + $LASTEXITCODE + ': ' + (($apply | Out-String).Trim()))
  }
  $activate = & $powerCfg '/setactive' 'SCHEME_CURRENT' 2>&1
  if ($LASTEXITCODE -ne 0) {
    throw ('powercfg /setactive failed with exit code ' + $LASTEXITCODE)
  }
  return [pscustomobject]@{ setting = $setting; value = $value; applied = $true }
}

function Invoke-BrokerRestartService {
  param($Arguments, $Policy)
  $name = [string]$Arguments['name']
  $service = Get-Service -Name $name -ErrorAction Stop
  $previousStatus = [string]$service.Status
  Restart-Service -Name $name -Force -ErrorAction Stop
  $deadline = (Get-Date).AddSeconds(60)
  $currentStatus = $previousStatus
  while ((Get-Date) -lt $deadline) {
    $current = Get-Service -Name $name -ErrorAction SilentlyContinue
    if ($null -eq $current) { throw ('service ' + $name + ' disappeared during restart') }
    $currentStatus = [string]$current.Status
    if ($currentStatus -eq 'Running') { break }
    Start-Sleep -Milliseconds 500
  }
  if ($currentStatus -ne 'Running') { throw ('service ' + $name + ' is ' + $currentStatus + ' after restart') }
  return [pscustomobject]@{ name = $name; previousStatus = $previousStatus; status = $currentStatus; restarted = $true }
}

function Invoke-BrokerReadAudit {
  param($Arguments, $Policy)
  $tail = [int]$Arguments['tail']
  $lines = @(Get-BrokerAuditTail -AuditPath $Policy.AuditPath -Tail $tail)
  return [pscustomobject]@{
    path         = $Policy.AuditPath
    requestedTail = $tail
    returned     = $lines.Count
    lines        = @($lines)
  }
}

function Invoke-BrokerOperation {
  param(
    [Parameter(Mandatory = $true)][string]$Operation,
    [Parameter(Mandatory = $true)]$Arguments,
    [Parameter(Mandatory = $true)]$Policy
  )
  switch ($Operation) {
    'FormatVolume' { return (Invoke-BrokerFormatVolume -Arguments $Arguments -Policy $Policy) }
    'MountVeraCrypt' { return (Invoke-BrokerVeraCryptMount -Arguments $Arguments -Policy $Policy) }
    'DismountVeraCrypt' { return (Invoke-BrokerVeraCryptDismount -Arguments $Arguments -Policy $Policy) }
    'SetPowerSetting' { return (Invoke-BrokerSetPowerSetting -Arguments $Arguments -Policy $Policy) }
    'RestartService' { return (Invoke-BrokerRestartService -Arguments $Arguments -Policy $Policy) }
    'ReadAudit' { return (Invoke-BrokerReadAudit -Arguments $Arguments -Policy $Policy) }
    default { throw ('unknown operation: ' + $Operation) }
  }
}

# --- response helper --------------------------------------------------------

function New-BrokerResponse {
  param(
    [string]$RequestId,
    [bool]$Ok,
    [string]$Operation,
    [string]$Code,
    [string]$Error,
    $Data,
    [string]$AuditId
  )
  return [ordered]@{
    protocol  = $script:BrokerProtocolVersion
    id        = $RequestId
    ok        = $Ok
    operation = $Operation
    code      = $Code
    error     = $Error
    data      = $Data
    auditId   = $AuditId
    broker    = [ordered]@{
      pid          = $PID
      version      = $script:BrokerDefaultBrokerVersion
      startedAtUtc = $script:BrokerStartedAtUtc
    }
  }
}
