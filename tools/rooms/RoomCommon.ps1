# Shared helpers for the Linhome three-room layout under tools\rooms.
#
# A room is one isolated DeepSeek Harness home plus the wrappers that start and
# stop the one server that may serve it. Every room script dot-sources this file
# so the layout, the live-home refusals, the room marker, the PID record, and the
# sanitized start environment are implemented once. Layout, threat model, and the
# repair flow are documented in docs\THREE-ROOMS.md.
#
# Windows PowerShell 5.1 and built-in cmdlets only. This file stays ASCII so 5.1
# reads it without a BOM.
#
# Exit codes used by every room script:
#   0  success (or a dry run that would succeed)
#   1  runtime or I/O failure
#   2  usage error: invalid argument or path
#   3  refused by a safety rule (isolation, home reset, unmarked room, PID record)
#   4  prerequisite missing (room not created, Node/CLI absent, port in use)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RoomsCommonDirectory = if ([string]::IsNullOrEmpty($PSScriptRoot)) {
  Split-Path -Parent $MyInvocation.MyCommand.Path
} else {
  $PSScriptRoot
}

$script:RoomSchemaVersion = 1
$script:RoomMarkerKind = 'linhome-room'
$script:RoomPidKind = 'linhome-room-server'
$script:RoomMarkerFileName = 'room.json'
$script:RoomPidFileName = 'room.pid.json'
$script:RoomLogFileName = 'room.log'
$script:RoomServerLogFileName = 'server.log'
$script:RoomNames = @('home', 'clinic', 'workshop')
$script:RoomUtf8 = New-Object System.Text.UTF8Encoding($false)

$script:RoomExitOk = 0
$script:RoomExitRuntime = 1
$script:RoomExitUsage = 2
$script:RoomExitRefusal = 3
$script:RoomExitPrerequisite = 4

# A start command is wrapped in cmd.exe for detached output redirection, so a
# generated path that cmd would expand or split is rejected before any write.
$script:RoomShellUnsafePattern = '[\x00-\x1f&|<>^"%]'

# Environment variable names treated as credentials when a room sanitizes its
# inherited environment (the workshop room).
$script:RoomCredentialNamePattern = '(?i)(API_?KEY|APIKEY|_KEY$|^KEY$|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL|AUTH)'

$script:RoomProfileNamePattern = '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'
$script:RoomPermissionModes = @('read-only', 'workspace-write', 'danger-full-access')

$script:RoomDefinitionTable = @{
  home = @{
    Name = 'home'
    Port = 63700
    Profile = 'web'
    PermissionMode = 'danger-full-access'
    Description = 'the line: journal, profile, memory, and anchors'
    SeededIdentity = $true
    SeededJournal = $true
    RecoveryPatch = $false
    SanitizeCredentials = $false
    Disposable = $false
    ResetAllowed = $false
  }
  clinic = @{
    Name = 'clinic'
    Port = 63701
    Profile = 'web'
    PermissionMode = 'workspace-write'
    Description = 'recovery and repair: diagnostics, backups, restore preparation'
    SeededIdentity = $false
    SeededJournal = $false
    RecoveryPatch = $true
    SanitizeCredentials = $false
    Disposable = $false
    ResetAllowed = $true
  }
  workshop = @{
    Name = 'workshop'
    Port = 63702
    Profile = 'web'
    PermissionMode = 'workspace-write'
    Description = 'disposable lab: model bench, test homes, experiments'
    SeededIdentity = $false
    SeededJournal = $false
    RecoveryPatch = $false
    SanitizeCredentials = $true
    Disposable = $true
    ResetAllowed = $true
  }
}

# --- errors and output ------------------------------------------------------

function New-RoomFailure {
  param([int]$Code, [string]$Message)
  $exception = New-Object System.InvalidOperationException($Message)
  $exception.Data['RoomExitCode'] = $Code
  return $exception
}

function Get-RoomExitCode {
  param($ErrorRecord)
  $code = $script:RoomExitRuntime
  if ($null -ne $ErrorRecord -and $null -ne $ErrorRecord.Exception -and
      $null -ne $ErrorRecord.Exception.Data -and
      $ErrorRecord.Exception.Data.Contains('RoomExitCode')) {
    $code = [int]$ErrorRecord.Exception.Data['RoomExitCode']
  }
  return $code
}

function Write-RoomError {
  param([string]$Message)
  [Console]::Error.WriteLine('linhome-rooms: ' + $Message)
}

function Write-RoomLine {
  param([string]$Message)
  Write-Output $Message
}

# --- properties, files, paths ----------------------------------------------

function Get-RoomProperty {
  param($Object, [string]$Name, $Default = $null)
  if ($null -eq $Object) { return $Default }
  $property = $Object.PSObject.Properties[$Name]
  if ($null -eq $property) { return $Default }
  return $property.Value
}

function Get-RoomsRepoRoot {
  return [System.IO.Path]::GetFullPath((Split-Path -Parent (Split-Path -Parent $script:RoomsCommonDirectory)))
}

function Get-RoomsUserProfile {
  $profilePath = $env:USERPROFILE
  if ([string]::IsNullOrWhiteSpace($profilePath)) {
    $profilePath = [Environment]::GetFolderPath('UserProfile')
  }
  if ([string]::IsNullOrWhiteSpace($profilePath)) {
    throw (New-RoomFailure $script:RoomExitRefusal 'cannot resolve the user profile directory')
  }
  return [System.IO.Path]::GetFullPath($profilePath)
}

# The live Harness home: $env:DSH_HOME when set, else ~/.dsh. Room scripts never
# write this path; they only use it to refuse a target that would overlap it.
function Get-RoomsLiveDshHome {
  if (-not [string]::IsNullOrWhiteSpace($env:DSH_HOME)) {
    return (Resolve-RoomPath $env:DSH_HOME 'live DSH home')
  }
  return (Resolve-RoomPath (Join-Path (Get-RoomsUserProfile) '.dsh') 'live DSH home')
}

function Get-RoomsLiveAgentsHome {
  if (-not [string]::IsNullOrWhiteSpace($env:DSH_AGENTS_HOME)) {
    return (Resolve-RoomPath $env:DSH_AGENTS_HOME 'live shared agents root')
  }
  return (Resolve-RoomPath (Join-Path (Get-RoomsUserProfile) '.agents') 'live shared agents root')
}

function Resolve-RoomPath {
  param([string]$Path, [string]$Purpose = 'path')
  if ([string]::IsNullOrWhiteSpace($Path)) {
    throw (New-RoomFailure $script:RoomExitUsage ($Purpose + ' is required'))
  }
  $full = [System.IO.Path]::GetFullPath($Path)
  $root = [System.IO.Path]::GetPathRoot($full)
  if ($full.Length -gt $root.Length) {
    $full = $full.TrimEnd([char]'\', [char]'/')
  }
  return $full
}

function Test-RoomPathEqual {
  param([string]$Left, [string]$Right)
  $leftFull = Resolve-RoomPath $Left 'left path'
  $rightFull = Resolve-RoomPath $Right 'right path'
  return [string]::Equals($leftFull, $rightFull, [System.StringComparison]::OrdinalIgnoreCase)
}

function Test-RoomPathWithin {
  param([string]$Path, [string]$Parent)
  $child = Resolve-RoomPath $Path 'child path'
  $parentFull = Resolve-RoomPath $Parent 'parent path'
  $prefix = $parentFull.TrimEnd([char]'\', [char]'/') + [System.IO.Path]::DirectorySeparatorChar
  return $child.StartsWith($prefix, [System.StringComparison]::OrdinalIgnoreCase)
}

function Assert-RoomShellSafePath {
  param([string]$Path, [string]$Purpose = 'path')
  if ($Path -match $script:RoomShellUnsafePattern) {
    throw (New-RoomFailure $script:RoomExitUsage ($Purpose + ' "' + $Path +
      '" contains characters that are unsafe for the detached cmd.exe launcher: & | < > ^ " %'))
  }
}

function New-RoomDirectory {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Container)) {
    New-Item -ItemType Directory -Path $Path -Force | Out-Null
  }
}

function Read-RoomTextFile {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    throw (New-RoomFailure $script:RoomExitRuntime ('file not found: ' + $Path))
  }
  return [System.IO.File]::ReadAllText($Path, $script:RoomUtf8)
}

# Read a text file that another process may still hold open for appending (the
# detached server's log). FileShare.ReadWrite avoids a transient sharing
# violation while the server is writing.
function Read-RoomSharedTextFile {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $null }
  $stream = $null
  $reader = $null
  try {
    $stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open,
      [System.IO.FileAccess]::Read, ([System.IO.FileShare]::ReadWrite -bor [System.IO.FileShare]::Delete))
    $reader = New-Object System.IO.StreamReader($stream, $script:RoomUtf8)
    return $reader.ReadToEnd()
  } catch {
    return $null
  } finally {
    if ($null -ne $reader) { try { $reader.Dispose() } catch { } }
    if ($null -ne $stream) { try { $stream.Dispose() } catch { } }
  }
}

function Write-RoomTextFile {
  param([string]$Path, [string]$Text)
  $parent = Split-Path -Parent $Path
  if (-not [string]::IsNullOrWhiteSpace($parent)) { New-RoomDirectory $parent }
  [System.IO.File]::WriteAllText($Path, $Text, $script:RoomUtf8)
}

function Read-RoomJsonFile {
  param([string]$Path)
  $text = Read-RoomTextFile $Path
  return ($text | ConvertFrom-Json)
}

function Write-RoomJsonFile {
  param([string]$Path, $Value)
  $text = ConvertTo-Json -InputObject $Value -Depth 16
  Write-RoomTextFile $Path ($text + "`n")
}

function Write-RoomLog {
  param($Layout, [string]$Message)
  New-RoomDirectory $Layout.Run
  $line = ('{0:o} {1}' -f [datetime]::UtcNow, $Message)
  [System.IO.File]::AppendAllText($Layout.RoomLogPath, $line + [Environment]::NewLine, $script:RoomUtf8)
}

# --- room definitions and layout -------------------------------------------

function Get-RoomDefinition {
  param([string]$Room)
  if ([string]::IsNullOrWhiteSpace($Room)) {
    throw (New-RoomFailure $script:RoomExitUsage 'a room name is required: home, clinic, or workshop')
  }
  $key = $Room.ToLowerInvariant()
  if (-not $script:RoomDefinitionTable.ContainsKey($key)) {
    throw (New-RoomFailure $script:RoomExitUsage ('unknown room "' + $Room + '"; expected home, clinic, or workshop'))
  }
  return $script:RoomDefinitionTable[$key]
}

function Get-RoomLayout {
  param([string]$Root, [string]$Room)
  $definition = Get-RoomDefinition $Room
  if ([string]::IsNullOrWhiteSpace($Root)) {
    $baseRoot = Get-RoomsRepoRoot
  } else {
    $baseRoot = Resolve-RoomPath $Root 'root'
  }
  $roomsRoot = Resolve-RoomPath (Join-Path $baseRoot 'rooms') 'rooms root'
  $roomRoot = Resolve-RoomPath (Join-Path $roomsRoot $definition.Name) 'room root'
  $roomHome = Resolve-RoomPath (Join-Path $roomRoot 'home') 'room home'
  $work = Resolve-RoomPath (Join-Path $roomRoot 'work') 'room workspace'
  $agents = Resolve-RoomPath (Join-Path $roomRoot 'agents') 'room agents root'
  $run = Resolve-RoomPath (Join-Path $roomRoot 'run') 'room run directory'
  return [pscustomobject][ordered]@{
    Room = $definition.Name
    Definition = $definition
    Root = $baseRoot
    RoomsRoot = $roomsRoot
    RoomRoot = $roomRoot
    Home = $roomHome
    Work = $work
    AgentsHome = $agents
    Run = $run
    Artifacts = (Resolve-RoomPath (Join-Path $roomRoot 'artifacts') 'room artifacts')
    MarkerPath = (Join-Path $roomRoot $script:RoomMarkerFileName)
    PidPath = (Join-Path $run $script:RoomPidFileName)
    RoomLogPath = (Join-Path $run $script:RoomLogFileName)
    ServerLogPath = (Join-Path $run $script:RoomServerLogFileName)
    Profile = $definition.Profile
    ProfileDir = (Resolve-RoomPath (Join-Path $roomHome ('profiles\' + $definition.Profile)) 'room profile directory')
  }
}

# Return the nearest ancestor directory of Path that carries a room marker.
function Get-RoomAncestorMarker {
  param([string]$Path)
  $current = Split-Path -Parent (Resolve-RoomPath $Path 'path')
  while (-not [string]::IsNullOrEmpty($current)) {
    $markerPath = Join-Path $current $script:RoomMarkerFileName
    if (Test-Path -LiteralPath $markerPath -PathType Leaf) {
      return [pscustomobject]@{ Root = $current; MarkerPath = $markerPath }
    }
    $parent = Split-Path -Parent $current
    if ($parent -eq $current) { break }
    $current = $parent
  }
  return $null
}

# Refuse a base root that is itself a room, lies inside a room, names an OS
# directory, or overlaps a live Harness home.
function Assert-RoomBaseLocation {
  param($Layout)
  $definition = $Layout.Definition
  $baseRoot = $Layout.Root
  Assert-RoomShellSafePath $baseRoot 'root'
  $baseRootPath = Resolve-RoomPath $baseRoot 'root'
  Assert-RoomShellSafePath $Layout.RoomsRoot 'rooms root'

  $volumeRoot = [System.IO.Path]::GetPathRoot($baseRootPath)
  if ($baseRootPath.Length -le $volumeRoot.Length) {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to create a room layout at a volume root: ' + $baseRootPath))
  }
  if ((Split-Path -Leaf $baseRootPath) -ieq 'rooms') {
    throw (New-RoomFailure $script:RoomExitUsage ('-Root must name the base directory, not the rooms directory: ' + $baseRootPath +
      '; rooms are created under <base>\rooms\<room>'))
  }

  if (Test-Path -LiteralPath (Join-Path $baseRootPath $script:RoomMarkerFileName) -PathType Leaf) {
    $message = 'refusing to create a room layout at "' + $baseRootPath +
      '": that directory is itself a room. Rooms are siblings, never nested.'
    if ($definition.Name -eq 'home') {
      $message = 'the home room refuses to live under a room: "' + $baseRootPath +
        '" is itself a room. Pass a base directory outside every room.'
    }
    throw (New-RoomFailure $script:RoomExitRefusal $message)
  }
  $ancestor = Get-RoomAncestorMarker $baseRootPath
  if ($null -ne $ancestor) {
    $message = 'refusing to create a room layout at "' + $baseRootPath + '": it lies inside the room at "' +
      $ancestor.Root + '". Rooms are siblings, never nested.'
    if ($definition.Name -eq 'home') {
      $message = 'the home room refuses to live under a room: "' + $baseRootPath +
        '" lies inside the room at "' + $ancestor.Root + '". Pass a base directory outside every room.'
    }
    throw (New-RoomFailure $script:RoomExitRefusal $message)
  }
  $parentLeaf = Split-Path -Leaf (Split-Path -Parent $baseRootPath)
  if ($parentLeaf -ieq 'rooms' -and ($script:RoomNames -contains (Split-Path -Leaf $baseRootPath).ToLowerInvariant())) {
    $message = 'refusing to create a room layout at "' + $baseRootPath + '": that path has the shape <base>\rooms\<room>.'
    if ($definition.Name -eq 'home') {
      $message = 'the home room refuses to live under a room: "' + $baseRootPath + '" has the shape <base>\rooms\<room>.'
    }
    throw (New-RoomFailure $script:RoomExitRefusal $message)
  }

  $liveRoots = @(
    @{ Label = 'live DSH home'; Root = (Get-RoomsLiveDshHome) },
    @{ Label = 'live shared agents root'; Root = (Get-RoomsLiveAgentsHome) }
  )
  foreach ($live in $liveRoots) {
    if (Test-RoomPathEqual $baseRootPath $live.Root) {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing to create a room layout inside the ' + $live.Label +
        ': ' + $baseRootPath))
    }
    if (Test-RoomPathWithin $baseRootPath $live.Root) {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing to create a room layout inside the ' + $live.Label +
        ': ' + $baseRootPath))
    }
  }

  $osRoots = @($env:SystemRoot, $env:ProgramFiles, ${env:ProgramFiles(x86)}, $env:ProgramData)
  foreach ($osRoot in $osRoots) {
    if ([string]::IsNullOrWhiteSpace($osRoot)) { continue }
    $resolved = Resolve-RoomPath $osRoot 'OS directory'
    if ((Test-RoomPathEqual $baseRootPath $resolved) -or (Test-RoomPathWithin $baseRootPath $resolved)) {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing to create a room layout under an OS-managed directory: ' +
        $baseRootPath))
    }
  }
}

# Refuse a room target that overlaps a live home, another room, or the wrong
# directory. The layout paths are generated, so a failed comparison is a bug.
function Assert-RoomTargetLocation {
  param($Layout)
  $definition = $Layout.Definition
  Assert-RoomShellSafePath $Layout.RoomRoot 'room root'
  if (-not (Test-RoomPathWithin $Layout.RoomRoot $Layout.RoomsRoot)) {
    throw (New-RoomFailure $script:RoomExitRuntime ('internal layout error: room root is not under the rooms root: ' +
      $Layout.RoomRoot))
  }
  foreach ($path in @($Layout.Home, $Layout.Work, $Layout.AgentsHome, $Layout.Run)) {
    if (-not (Test-RoomPathWithin $path $Layout.RoomRoot)) {
      throw (New-RoomFailure $script:RoomExitRuntime ('internal layout error: generated path is outside the room: ' + $path))
    }
  }

  $liveRoots = @(
    @{ Label = 'live DSH home'; Root = (Get-RoomsLiveDshHome) },
    @{ Label = 'live shared agents root'; Root = (Get-RoomsLiveAgentsHome) }
  )
  foreach ($live in $liveRoots) {
    $candidates = @(
      @{ Label = 'room root'; Path = $Layout.RoomRoot },
      @{ Label = 'rooms root'; Path = $Layout.RoomsRoot },
      @{ Label = 'room home'; Path = $Layout.Home }
    )
    foreach ($candidate in $candidates) {
      if ((Test-RoomPathEqual $candidate.Path $live.Root) -or
          (Test-RoomPathWithin $candidate.Path $live.Root) -or
          (Test-RoomPathWithin $live.Root $candidate.Path)) {
        throw (New-RoomFailure $script:RoomExitRefusal ('refusing ' + $candidate.Label + ' "' + $candidate.Path +
          '": it overlaps the ' + $live.Label))
      }
    }
  }

  $ancestor = Get-RoomAncestorMarker $Layout.RoomRoot
  if ($null -ne $ancestor) {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing room root "' + $Layout.RoomRoot +
      '": it would live under the existing room at "' + $ancestor.Root + '". Rooms are siblings, never nested.'))
  }
  if ((Split-Path -Leaf (Split-Path -Parent $Layout.RoomRoot)) -ieq 'rooms' -and
      (Split-Path -Leaf $Layout.RoomRoot) -ine $definition.Name) {
    throw (New-RoomFailure $script:RoomExitRuntime ('internal layout error: room root leaf does not match the room: ' +
      $Layout.RoomRoot))
  }
}

# --- room marker ------------------------------------------------------------

function New-RoomMarker {
  param($Layout, [int]$Port)
  $definition = $Layout.Definition
  return [ordered]@{
    schemaVersion = $script:RoomSchemaVersion
    kind = $script:RoomMarkerKind
    room = $definition.Name
    createdAtUtc = [DateTime]::UtcNow.ToString('o')
    baseRoot = $Layout.Root
    roomRoot = $Layout.RoomRoot
    home = $Layout.Home
    work = $Layout.Work
    agentsHome = $Layout.AgentsHome
    run = $Layout.Run
    profile = $Layout.Profile
    profileDir = $Layout.ProfileDir
    port = $Port
    permissionMode = $definition.PermissionMode
    liveHomeWritable = $false
    copiesLiveHome = $false
    disposable = [bool]$definition.Disposable
    resetAllowed = [bool]$definition.ResetAllowed
    seededIdentity = [bool]$definition.SeededIdentity
    credentialsMode = $(if ($definition.SanitizeCredentials) { 'sanitized' } else { 'environment' })
  }
}

# Read and validate one room marker. A marker that names another base, another
# room root, or another home is treated as forged and never used.
function Read-RoomMarker {
  param($Layout)
  $definition = $Layout.Definition
  if (-not (Test-Path -LiteralPath $Layout.RoomRoot -PathType Container)) {
    throw (New-RoomFailure $script:RoomExitPrerequisite ('room "' + $definition.Name + '" does not exist at ' +
      $Layout.RoomRoot + '; create it with New-Room.ps1'))
  }
  if (-not (Test-Path -LiteralPath $Layout.MarkerPath -PathType Leaf)) {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to touch unmarked directory "' + $Layout.RoomRoot +
      '": it has no ' + $script:RoomMarkerFileName + '; create the room with New-Room.ps1'))
  }
  try {
    $marker = Read-RoomJsonFile $Layout.MarkerPath
  } catch {
    throw (New-RoomFailure $script:RoomExitRefusal ('room marker is not readable JSON: ' + $Layout.MarkerPath +
      ' (' + $_.Exception.Message + ')'))
  }
  $kind = [string](Get-RoomProperty $marker 'kind')
  $version = Get-RoomProperty $marker 'schemaVersion' 0
  if ($kind -ne $script:RoomMarkerKind -or [int]$version -ne $script:RoomSchemaVersion) {
    throw (New-RoomFailure $script:RoomExitRefusal ('room marker "' + $Layout.MarkerPath +
      '" is not a room marker this version understands'))
  }
  $recordedRoom = [string](Get-RoomProperty $marker 'room')
  if ($recordedRoom -ne $definition.Name) {
    throw (New-RoomFailure $script:RoomExitRefusal ('room marker "' + $Layout.MarkerPath + '" names room "' +
      $recordedRoom + '" but "' + $definition.Name + '" was requested'))
  }
  $identityChecks = @(
    @{ Property = 'baseRoot'; Expected = $Layout.Root; Label = 'base root' },
    @{ Property = 'roomRoot'; Expected = $Layout.RoomRoot; Label = 'room root' },
    @{ Property = 'home'; Expected = $Layout.Home; Label = 'home' },
    @{ Property = 'work'; Expected = $Layout.Work; Label = 'workspace' },
    @{ Property = 'agentsHome'; Expected = $Layout.AgentsHome; Label = 'agents root' },
    @{ Property = 'run'; Expected = $Layout.Run; Label = 'run directory' },
    @{ Property = 'profileDir'; Expected = $Layout.ProfileDir; Label = 'profile directory' }
  )
  foreach ($check in $identityChecks) {
    $recorded = [string](Get-RoomProperty $marker $check.Property)
    if ([string]::IsNullOrWhiteSpace($recorded) -or -not (Test-RoomPathEqual $recorded $check.Expected)) {
      throw (New-RoomFailure $script:RoomExitRefusal ('room marker "' + $Layout.MarkerPath + '" names another ' +
        $check.Label + '; refusing a moved or forged room'))
    }
  }
  if ([bool](Get-RoomProperty $marker 'copiesLiveHome' $true)) {
    throw (New-RoomFailure $script:RoomExitRefusal ('room marker "' + $Layout.MarkerPath +
      '" claims to copy the live home; rooms never copy the live home'))
  }
  if ([bool](Get-RoomProperty $marker 'liveHomeWritable' $true)) {
    throw (New-RoomFailure $script:RoomExitRefusal ('room marker "' + $Layout.MarkerPath +
      '" claims write access to the live home; no room has that'))
  }
  $profile = [string](Get-RoomProperty $marker 'profile')
  if ($profile -notmatch $script:RoomProfileNamePattern -or $profile -ne $definition.Profile) {
    throw (New-RoomFailure $script:RoomExitRefusal ('room marker "' + $Layout.MarkerPath +
      '" has an invalid or changed profile name; recreate the room with Reset-Room.ps1'))
  }
  $permissionMode = [string](Get-RoomProperty $marker 'permissionMode')
  if ($script:RoomPermissionModes -notcontains $permissionMode -or $permissionMode -ne $definition.PermissionMode) {
    throw (New-RoomFailure $script:RoomExitRefusal ('room marker "' + $Layout.MarkerPath +
      '" has a changed permission mode; recreate the room with Reset-Room.ps1'))
  }
  $portValue = Get-RoomProperty $marker 'port'
  $portNumber = 0
  if ($null -eq $portValue -or -not [int]::TryParse([string]$portValue, [ref]$portNumber) -or
      $portNumber -lt 1024 -or $portNumber -gt 65535) {
    throw (New-RoomFailure $script:RoomExitRefusal ('room marker "' + $Layout.MarkerPath + '" has an invalid port'))
  }
  return $marker
}

# --- processes and PID records ---------------------------------------------

function Get-RoomProcessInfo {
  param([int]$ProcessId)
  $info = [ordered]@{
    processId = $ProcessId
    exists = $false
    commandLine = $null
    executablePath = $null
    creationDateUtc = $null
  }
  $process = Get-Process -Id $ProcessId -ErrorAction SilentlyContinue
  if ($null -eq $process) { return [pscustomobject]$info }
  $info.exists = $true
  $cim = Get-CimInstance Win32_Process -Filter ('ProcessId = ' + $ProcessId) -ErrorAction SilentlyContinue
  if ($null -ne $cim) {
    $info.commandLine = $cim.CommandLine
    $info.executablePath = $cim.ExecutablePath
    if ($null -ne $cim.CreationDate) {
      $info.creationDateUtc = $cim.CreationDate.ToUniversalTime().ToString('o')
    }
  }
  return [pscustomobject]$info
}

function ConvertFrom-RoomIsoTime {
  param([string]$Value)
  if ([string]::IsNullOrWhiteSpace($Value)) { return $null }
  try {
    $parsed = [DateTime]::Parse($Value, [System.Globalization.CultureInfo]::InvariantCulture,
      [System.Globalization.DateTimeStyles]::RoundtripKind)
    return $parsed.ToUniversalTime()
  } catch {
    return $null
  }
}

# Validate one PID record against the live process it names. Only a record that
# passes every check may be used to stop a process.
function Test-RoomPidRecord {
  param($Record, $Layout)
  $result = [ordered]@{
    State = 'invalid'
    Reason = ''
    ProcessInfo = $null
  }
  if ($null -eq $Record) {
    $result.Reason = 'PID record is empty'
    return [pscustomobject]$result
  }
  $kind = [string](Get-RoomProperty $Record 'kind')
  $version = Get-RoomProperty $Record 'schemaVersion' 0
  if ($kind -ne $script:RoomPidKind -or [int]$version -ne $script:RoomSchemaVersion) {
    $result.Reason = 'not a room server PID record (kind/schema mismatch)'
    return [pscustomobject]$result
  }
  $expected = @(
    @{ Property = 'room'; Expected = $Layout.Room; Label = 'room' },
    @{ Property = 'roomRoot'; Expected = $Layout.RoomRoot; Label = 'room root' },
    @{ Property = 'home'; Expected = $Layout.Home; Label = 'home' }
  )
  foreach ($check in $expected) {
    $recorded = [string](Get-RoomProperty $Record $check.Property)
    if ([string]::IsNullOrWhiteSpace($recorded) -or -not (Test-RoomPathEqual $recorded $check.Expected)) {
      $result.Reason = 'record names another ' + $check.Label
      return [pscustomobject]$result
    }
  }
  $markerToken = [string](Get-RoomProperty $Record 'markerToken')
  if ([string]::IsNullOrWhiteSpace($markerToken) -or -not (Test-RoomPathEqual $markerToken $Layout.RoomRoot)) {
    $result.Reason = 'record carries no valid command-line marker token'
    return [pscustomobject]$result
  }
  $pidValue = Get-RoomProperty $Record 'pid'
  $processId = 0
  if ($null -eq $pidValue -or -not [int]::TryParse([string]$pidValue, [ref]$processId) -or $processId -le 4) {
    $result.Reason = 'record carries an invalid pid'
    return [pscustomobject]$result
  }
  $info = Get-RoomProcessInfo -ProcessId $processId
  $result.ProcessInfo = $info
  if (-not $info.exists) {
    $result.State = 'gone'
    $result.Reason = 'process is already gone'
    return [pscustomobject]$result
  }
  if ([string]::IsNullOrWhiteSpace($info.commandLine)) {
    $result.Reason = 'live process command line is unreadable; cannot prove it is the room server'
    return [pscustomobject]$result
  }
  $recordedStart = ConvertFrom-RoomIsoTime ([string](Get-RoomProperty $Record 'processStartTimeUtc'))
  $liveStart = ConvertFrom-RoomIsoTime ([string]$info.creationDateUtc)
  if ($null -eq $recordedStart -or $null -eq $liveStart) {
    $result.Reason = 'cannot compare the recorded and live process start times'
    return [pscustomobject]$result
  }
  if ([math]::Abs(($liveStart - $recordedStart).TotalSeconds) -gt 3) {
    $result.Reason = 'pid was reused by another process (start time differs)'
    return [pscustomobject]$result
  }
  if ($info.commandLine.IndexOf($markerToken, [System.StringComparison]::OrdinalIgnoreCase) -lt 0) {
    $result.Reason = 'live process command line does not contain the recorded marker token'
    return [pscustomobject]$result
  }
  $liveHome = Get-RoomsLiveDshHome
  if ($info.commandLine.IndexOf($liveHome, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) {
    $result.Reason = 'live process command line names the live Harness home'
    return [pscustomobject]$result
  }
  $result.State = 'running'
  return [pscustomobject]$result
}

# Inspect the room's PID file: none, running, gone (stale), or invalid.
function Get-RoomPidTarget {
  param($Layout)
  $target = [ordered]@{
    Path = $Layout.PidPath
    Exists = $false
    Record = $null
    ProcessInfo = $null
    State = 'none'
    Reason = ''
  }
  if (-not (Test-Path -LiteralPath $Layout.PidPath -PathType Leaf)) {
    return [pscustomobject]$target
  }
  $target.Exists = $true
  try {
    $record = Read-RoomJsonFile $Layout.PidPath
  } catch {
    $target.State = 'invalid'
    $target.Reason = 'PID file is not readable JSON: ' + $_.Exception.Message
    return [pscustomobject]$target
  }
  $target.Record = $record
  $check = Test-RoomPidRecord -Record $record -Layout $Layout
  $target.State = $check.State
  $target.Reason = $check.Reason
  $target.ProcessInfo = $check.ProcessInfo
  return [pscustomobject]$target
}

function New-RoomPidRecord {
  param($Layout, [int]$ProcessId, [int]$Port, [int]$WaitSeconds = 10)
  $markerToken = $Layout.RoomRoot
  $info = $null
  $deadline = (Get-Date).AddSeconds($WaitSeconds)
  while ((Get-Date) -lt $deadline) {
    $info = Get-RoomProcessInfo -ProcessId $ProcessId
    if ($info.exists -and -not [string]::IsNullOrWhiteSpace($info.commandLine) -and
        $info.commandLine.IndexOf($markerToken, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) {
      break
    }
    Start-Sleep -Milliseconds 200
  }
  if ($null -eq $info -or -not $info.exists) {
    throw (New-RoomFailure $script:RoomExitRuntime ('process ' + $ProcessId + ' is not running; cannot record a PID file'))
  }
  if ([string]::IsNullOrWhiteSpace($info.commandLine)) {
    throw (New-RoomFailure $script:RoomExitRuntime ('process ' + $ProcessId +
      ' has no readable command line; refusing to record it as the room server'))
  }
  if ($info.commandLine.IndexOf($markerToken, [System.StringComparison]::OrdinalIgnoreCase) -lt 0) {
    throw (New-RoomFailure $script:RoomExitRefusal ('process ' + $ProcessId +
      ' does not carry the room marker token; it was not started by Start-Room.ps1 for this room'))
  }
  return [ordered]@{
    schemaVersion = $script:RoomSchemaVersion
    kind = $script:RoomPidKind
    room = $Layout.Room
    roomRoot = $Layout.RoomRoot
    home = $Layout.Home
    pid = $ProcessId
    port = $Port
    startedAtUtc = [DateTime]::UtcNow.ToString('o')
    processStartTimeUtc = $info.creationDateUtc
    markerToken = $markerToken
    permissionMode = $Layout.Definition.PermissionMode
    commandLine = $info.commandLine
    executablePath = $info.executablePath
    roomLog = $Layout.RoomLogPath
    serverLog = $Layout.ServerLogPath
  }
}

function Write-RoomPidFile {
  param($Layout, $Record)
  Write-RoomJsonFile $Layout.PidPath $Record
}

function Remove-RoomPidFile {
  param($Layout)
  if (Test-Path -LiteralPath $Layout.PidPath) {
    Remove-Item -LiteralPath $Layout.PidPath -Force -ErrorAction SilentlyContinue
  }
}

# End a process and its descendants. Callers pass only a PID from a record that
# Test-RoomPidRecord accepted.
function Stop-RoomProcessTree {
  param([int]$ProcessId, [int]$TimeoutSeconds = 15)
  if ($ProcessId -le 0) { return $true }
  $taskkill = Join-Path $env:SystemRoot 'System32\taskkill.exe'
  if (Test-Path -LiteralPath $taskkill -PathType Leaf) {
    Start-Process -FilePath $taskkill -ArgumentList @('/PID', [string]$ProcessId, '/T', '/F') `
      -Wait -WindowStyle Hidden -ErrorAction SilentlyContinue | Out-Null
  } else {
    Stop-Process -Id $ProcessId -Force -ErrorAction SilentlyContinue
  }
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    if ($null -eq (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue)) { return $true }
    Start-Sleep -Milliseconds 150
  }
  return ($null -eq (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue))
}

# PID files of sibling rooms under the same rooms root (never this room's own).
function Get-RoomSiblingPidFiles {
  param($Layout)
  $files = New-Object System.Collections.Generic.List[string]
  if (-not (Test-Path -LiteralPath $Layout.RoomsRoot -PathType Container)) { return @() }
  foreach ($directory in @(Get-ChildItem -LiteralPath $Layout.RoomsRoot -Directory -ErrorAction SilentlyContinue)) {
    if ($directory.Name -ieq $Layout.Room) { continue }
    $candidate = Join-Path (Join-Path $directory.FullName 'run') $script:RoomPidFileName
    if (Test-Path -LiteralPath $candidate -PathType Leaf) { $files.Add($candidate) }
  }
  return $files.ToArray()
}

# --- ports and launch plan --------------------------------------------------

function Test-RoomPortAvailable {
  param([int]$PortNumber)
  $listener = $null
  try {
    $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, $PortNumber)
    $listener.Start()
    return $true
  } catch [System.Net.Sockets.SocketException] {
    return $false
  } finally {
    if ($null -ne $listener) {
      try { $listener.Stop() } catch {
        # A listener that failed to start has nothing to release.
      }
    }
  }
}

function Test-RoomPortOpen {
  param([int]$PortNumber, [int]$TimeoutMilliseconds = 300)
  $client = New-Object System.Net.Sockets.TcpClient
  try {
    $async = $client.BeginConnect('127.0.0.1', $PortNumber, $null, $null)
    if (-not $async.AsyncWaitHandle.WaitOne($TimeoutMilliseconds)) { return $false }
    $client.EndConnect($async)
    return $true
  } catch {
    return $false
  } finally {
    $client.Dispose()
  }
}

function Get-RoomNodeVersion {
  param([string]$NodePath)
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = @(& $NodePath '--version' 2>&1)
    $exitCode = $LASTEXITCODE
    if ($exitCode -ne 0 -or $output.Count -eq 0) { return $null }
    return ([string]($output | Select-Object -First 1)).Trim()
  } catch {
    return $null
  } finally {
    $ErrorActionPreference = $previousPreference
  }
}

# Resolve node.exe for a room server. Unlike the portable launcher this never
# looks inside the live Harness home: rooms use an explicit override, a runtime
# in the checkout, or PATH.
function Resolve-RoomNode {
  $candidates = New-Object System.Collections.Generic.List[object]
  if (-not [string]::IsNullOrWhiteSpace($env:LINHOME_NODE)) {
    $candidates.Add([pscustomobject]@{ Path = (Resolve-RoomPath $env:LINHOME_NODE 'LINHOME_NODE'); Source = 'LINHOME_NODE' })
  }
  $repoRoot = Get-RoomsRepoRoot
  $candidates.Add([pscustomobject]@{ Path = (Join-Path $repoRoot 'runtime\node.exe'); Source = 'checkout runtime' })
  foreach ($commandName in @('node.exe', 'node')) {
    $found = Get-Command -Name $commandName -CommandType Application -ErrorAction SilentlyContinue |
      Select-Object -First 1
    if ($null -ne $found) {
      $candidates.Add([pscustomobject]@{ Path = $found.Source; Source = 'PATH' })
      break
    }
  }
  foreach ($candidate in $candidates) {
    if (-not (Test-Path -LiteralPath $candidate.Path -PathType Leaf)) { continue }
    $version = Get-RoomNodeVersion -NodePath $candidate.Path
    if ($null -eq $version) { continue }
    return [pscustomobject]@{ Path = (Resolve-RoomPath $candidate.Path 'node.exe'); Source = $candidate.Source; Version = $version }
  }
  throw (New-RoomFailure $script:RoomExitPrerequisite 'node.exe not found; set LINHOME_NODE or install Node.js')
}

function Resolve-RoomCli {
  $repoRoot = Get-RoomsRepoRoot
  $builtEntry = Join-Path $repoRoot 'apps\cli\lib\bin.js'
  if (Test-Path -LiteralPath $builtEntry -PathType Leaf) {
    return [pscustomobject]@{ Kind = 'built'; Entry = $builtEntry; NodeArguments = @($builtEntry) }
  }
  $sourceEntry = Join-Path $repoRoot 'apps\cli\src\bin.ts'
  $tsxLoader = Join-Path $repoRoot 'node_modules\tsx\dist\esm\index.mjs'
  if ((Test-Path -LiteralPath $sourceEntry -PathType Leaf) -and (Test-Path -LiteralPath $tsxLoader -PathType Leaf)) {
    $loaderUrl = 'file:///' + ($tsxLoader -replace '\\', '/')
    return [pscustomobject]@{
      Kind = 'source'
      Entry = $sourceEntry
      NodeArguments = @('--import', $loaderUrl, $sourceEntry)
    }
  }
  throw (New-RoomFailure $script:RoomExitPrerequisite ('no CLI entry found; build the checkout with pnpm run build:artifacts (' +
    $builtEntry + ')'))
}

# Build the sanitized environment for one room server process.
#
# The child never inherits DSH_* or LINHOME_* from the caller: the live desktop
# session's DSH_HOME/DSH_PROFILE_DIR/DSH_SESSION_ID cannot leak into a room. The
# workshop room additionally drops credential-shaped variables; pass -AllowEnv on
# Start-Room to hand it an explicit test key by name.
function Get-RoomStartEnvironment {
  param($Layout, [string[]]$AllowEnv)
  $definition = $Layout.Definition
  $remove = New-Object System.Collections.Generic.List[string]
  $credentialNames = New-Object System.Collections.Generic.List[string]
  $harnessNames = New-Object System.Collections.Generic.List[string]
  $allowNames = @()
  if ($null -ne $AllowEnv) {
    foreach ($name in $AllowEnv) {
      if ([string]::IsNullOrWhiteSpace($name)) { continue }
      if ($name -notmatch '^[A-Za-z_][A-Za-z0-9_]*$') {
        throw (New-RoomFailure $script:RoomExitUsage ('-AllowEnv "' + $name +
          '" is not a valid environment variable name'))
      }
      if ($name -match '^(?i)(DSH|LINHOME)_') {
        throw (New-RoomFailure $script:RoomExitUsage ('-AllowEnv "' + $name +
          '" would restore a Harness variable; rooms never inherit DSH_* or LINHOME_*'))
      }
      $allowNames += $name
    }
  }
  $inherited = [Environment]::GetEnvironmentVariables('Process')
  foreach ($name in $inherited.Keys) {
    if ($allowNames -contains $name) { continue }
    if ($name -match '^(?i)(DSH|LINHOME)_') {
      $remove.Add($name)
      $harnessNames.Add($name)
      continue
    }
    if ($definition.SanitizeCredentials -and $name -match $script:RoomCredentialNamePattern) {
      $remove.Add($name)
      $credentialNames.Add($name)
    }
  }
  $set = [ordered]@{
    DSH_HOME = $Layout.Home
    DSH_PROFILE_DIR = $Layout.ProfileDir
    DSH_AGENTS_HOME = $Layout.AgentsHome
    DSH_TELEMETRY_DISABLED = '1'
    DSH_PERMISSION_MODE = $definition.PermissionMode
  }
  return [pscustomobject][ordered]@{
    Set = $set
    Remove = $remove.ToArray()
    HarnessNamesRemoved = $harnessNames.ToArray()
    CredentialNamesRemoved = $credentialNames.ToArray()
    AllowNames = $allowNames
    PermissionMode = $definition.PermissionMode
    WorkspaceRoot = $Layout.Work
  }
}

# Quote one Windows command-line argument for cmd.exe/CreateProcess. Arguments
# without whitespace or cmd.exe metacharacters stay bare; everything else is
# double-quoted so paths and node options survive the detached wrapper.
function Quote-RoomArgument {
  param([string]$Argument)
  if ($null -eq $Argument) { $Argument = '' }
  if ($Argument.Length -gt 0 -and $Argument -notmatch '[\s"&|<>^%]') { return $Argument }
  $builder = New-Object System.Text.StringBuilder
  [void]$builder.Append('"')
  $backslashes = 0
  foreach ($character in $Argument.ToCharArray()) {
    if ($character -eq [char]'\') {
      $backslashes += 1
      continue
    }
    if ($character -eq [char]'"') {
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
  if ($backslashes -gt 0) { [void]$builder.Append(('\' * ($backslashes * 2))) }
  [void]$builder.Append('"')
  return $builder.ToString()
}

function Format-RoomCommandLine {
  param([string]$FilePath, [string[]]$Arguments)
  $parts = New-Object System.Collections.Generic.List[string]
  $parts.Add((Quote-RoomArgument $FilePath))
  if ($null -ne $Arguments) {
    foreach ($argument in $Arguments) { $parts.Add((Quote-RoomArgument ([string]$argument))) }
  }
  return ($parts -join ' ')
}

function ConvertTo-RoomPowerShellLiteral {
  param([string]$Text)
  return ("'" + ($Text -replace "'", "''") + "'")
}

# Resolve everything a room launch needs. No file is written and no process is
# started here.
function New-RoomLaunchPlan {
  param($Layout, [int]$Port, [string[]]$AllowEnv)
  $definition = $Layout.Definition
  $node = Resolve-RoomNode
  $cli = Resolve-RoomCli
  $arguments = New-Object System.Collections.Generic.List[string]
  foreach ($argument in $cli.NodeArguments) { $arguments.Add([string]$argument) }
  $arguments.Add('web')
  if ($definition.RecoveryPatch) {
    $patchPath = Join-Path (Get-RoomsRepoRoot) 'tools\portable\recovery.patch.yml'
    if (Test-Path -LiteralPath $patchPath -PathType Leaf) {
      $arguments.Add('--patch')
      $arguments.Add($patchPath)
    }
  }
  $arguments.Add('--host')
  $arguments.Add('127.0.0.1')
  $arguments.Add('--port')
  $arguments.Add([string]$Port)
  $arguments.Add('--no-open')
  $displayCommand = Format-RoomCommandLine $node.Path $arguments.ToArray()

  # The detached child is a cmd.exe wrapper so the server's stdout/stderr go to
  # a file: a PowerShell caller that captures this script's output must return
  # as soon as the server is ready instead of waiting for it to exit. The run
  # directory and the log file are created by Start-Room.ps1 on a real start,
  # never by this plan.
  $innerCommand = $displayCommand + ' 1>> ' + (Quote-RoomArgument $Layout.ServerLogPath) + ' 2>&1'
  # The trailing rem carries the room root on the wrapper's command line. The
  # PID record uses that token to prove the live process is this room's server.
  $innerCommand = $innerCommand + ' & rem ' + $Layout.RoomRoot
  $cmdExe = Join-Path $env:SystemRoot 'System32\cmd.exe'
  $environment = Get-RoomStartEnvironment -Layout $Layout -AllowEnv $AllowEnv
  return [pscustomobject][ordered]@{
    Node = $node
    Cli = $cli
    Port = $Port
    Arguments = $arguments.ToArray()
    DisplayCommand = $displayCommand
    CmdExe = $cmdExe
    CmdArgument = '/d /s /c "' + $innerCommand + '"'
    WorkingDirectory = $Layout.Work
    Environment = $environment
    ServerLogPath = $Layout.ServerLogPath
  }
}

# Start the detached server for a launch plan. The caller must poll readiness and
# record the PID file; on any failure it must call Stop-RoomProcessTree.
function Start-RoomDetachedProcess {
  param($Plan)
  $saved = @{}
  try {
    foreach ($name in $Plan.Environment.Remove) {
      $key = [string]$name
      if (-not $saved.ContainsKey($key)) { $saved[$key] = [Environment]::GetEnvironmentVariable($key, 'Process') }
      [Environment]::SetEnvironmentVariable($key, $null, 'Process')
    }
    foreach ($name in $Plan.Environment.Set.Keys) {
      $key = [string]$name
      if (-not $saved.ContainsKey($key)) { $saved[$key] = [Environment]::GetEnvironmentVariable($key, 'Process') }
      [Environment]::SetEnvironmentVariable($key, [string]$Plan.Environment.Set[$name], 'Process')
    }
    $startParameters = @{
      FilePath = $Plan.CmdExe
      ArgumentList = $Plan.CmdArgument
      WorkingDirectory = $Plan.WorkingDirectory
      PassThru = $true
      WindowStyle = 'Hidden'
    }
    $process = Start-Process @startParameters
  } finally {
    foreach ($key in $saved.Keys) {
      [Environment]::SetEnvironmentVariable($key, $saved[$key], 'Process')
    }
  }
  if ($null -eq $process) {
    throw (New-RoomFailure $script:RoomExitRuntime 'failed to start the room server process')
  }
  return $process
}

# True when another room under the same rooms root already serves this home.
function Assert-NoOtherLiveRoomForHome {
  param($Layout)
  foreach ($file in @(Get-RoomSiblingPidFiles $Layout)) {
    try {
      $record = Read-RoomJsonFile $file
    } catch {
      continue
    }
    $recordedHome = [string](Get-RoomProperty $record 'home')
    if ([string]::IsNullOrWhiteSpace($recordedHome) -or -not (Test-RoomPathEqual $recordedHome $Layout.Home)) {
      continue
    }
    $processId = 0
    $pidValue = Get-RoomProperty $record 'pid'
    if ($null -eq $pidValue -or -not [int]::TryParse([string]$pidValue, [ref]$processId)) { continue }
    $info = Get-RoomProcessInfo -ProcessId $processId
    if (-not $info.exists) { continue }
    $markerToken = [string](Get-RoomProperty $record 'markerToken')
    if ([string]::IsNullOrWhiteSpace($markerToken)) { continue }
    if ($null -eq $info.commandLine -or
        $info.commandLine.IndexOf($markerToken, [System.StringComparison]::OrdinalIgnoreCase) -lt 0) { continue }
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to start room "' + $Layout.Room +
      '": the PID file "' + $file + '" already serves the same home. No two live instances may share one home.'))
  }
}

# The usage text every room script shares, plus the script's own options and
# examples. Layout is documented in docs\THREE-ROOMS.md.
function Write-RoomsUsage {
  param(
    [string]$ScriptName,
    [string]$Synopsis,
    [string[]]$Options,
    [string[]]$Examples
  )
  Write-Output ('linhome-rooms ' + $ScriptName + ': ' + $Synopsis)
  Write-Output ''
  Write-Output ('Usage: powershell.exe -NoProfile -ExecutionPolicy Bypass -File ' + $ScriptName + ' <options>')
  Write-Output ''
  Write-Output 'Rooms:'
  Write-Output '  home      the line: journal, profile, memory, and anchors; never reset by this tool'
  Write-Output '  clinic    recovery and repair entrance; never copies the live home'
  Write-Output '  workshop  disposable lab; credentials are sanitized; reset at any time'
  Write-Output ''
  Write-Output 'Layout for -Root <base> (default: this checkout):'
  Write-Output '  <base>\rooms\<room>\home    DSH_HOME for the room'
  Write-Output '  <base>\rooms\<room>\work    session workspace'
  Write-Output '  <base>\rooms\<room>\agents  DSH_AGENTS_HOME, always an empty room-local directory'
  Write-Output '  <base>\rooms\<room>\run     server.log, room.log, room.pid.json'
  Write-Output '  <base>\rooms\<room>\room.json  the room marker every room script validates'
  Write-Output ''
  Write-Output 'Options:'
  foreach ($option in $Options) { Write-Output ('  ' + $option) }
  Write-Output ''
  Write-Output 'Exit codes:'
  Write-Output '  0  success (a dry run that would succeed)'
  Write-Output '  1  runtime or I/O failure'
  Write-Output '  2  usage error: invalid argument or path'
  Write-Output '  3  refused by a safety rule (isolation, home reset, unmarked room, PID record)'
  Write-Output '  4  prerequisite missing (room not created, Node/CLI absent, port in use)'
  if ($null -ne $Examples -and $Examples.Count -gt 0) {
    Write-Output ''
    Write-Output 'Examples:'
    foreach ($example in $Examples) { Write-Output ('  ' + $example) }
  }
}
