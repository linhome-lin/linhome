# Download and verify one GGUF model into the local-runtime cache.
#
# The default preset is the 0.5B CPU smoke model. A normal run resolves the file
# on HuggingFace (size, LFS SHA-256, repo commit), prints them, downloads with
# resume, and verifies the SHA-256. -Offline skips the resolver and trusts only
# the pinned size/SHA-256; if the file is absent it prints the exact curl
# command and exits 0 with RESULT=OFFLINE-SKIPPED.
#
# Exit codes: 0 ok or skipped, 1 runtime failure, 2 usage, 3 verification
# failure, 4 safety refusal.

[CmdletBinding()]
param(
    [string]$Name = 'smoke',
    [string]$Repo = '',
    [string]$File = '',
    [string]$Revision = 'main',
    [string]$Destination = '',
    [string]$ExpectedSha256 = '',
    [long]$ExpectedSize = 0,
    [string]$CacheRoot = '',
    [switch]$Force,
    [switch]$Offline,
    [switch]$DryRun,
    [switch]$Json
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'LocalRuntimeCommon.ps1')

try {
  $cache = Get-LocalRuntimeCacheRoot -Override $CacheRoot
  $cache = Assert-LocalRuntimeSafePath -Path $cache -What 'cache root'
  $cache = Initialize-LocalRuntimeDirectories -CacheRoot $cache

  $result = Resolve-LocalRuntimeModel -Name $Name -Repo $Repo -File $File -Revision $Revision `
    -Destination $Destination -ExpectedSha256 $ExpectedSha256 -ExpectedSize $ExpectedSize `
    -CacheRoot $cache -Force:$Force -Offline:$Offline -DryRun:$DryRun

  if ($Json) {
    Write-LocalRuntimeJson -Object $result
  } else {
    Write-Host ''
    Write-Host ('model      : {0}' -f $result.Path)
    Write-Host ('repo       : {0} @ {1}' -f $result.Repo, $result.Revision)
    if ($null -ne $result.Commit) { Write-Host ('commit     : {0}' -f $result.Commit) }
    Write-Host ('bytes      : {0} ({1})' -f $result.Size, (Format-LocalRuntimeBytes -Bytes $result.Size))
    Write-Host ('sha256     : {0}' -f $result.Sha256)
    Write-Host ('cache      : {0} total' -f (Format-LocalRuntimeBytes -Bytes (Get-LocalRuntimeCacheUsage -CacheRoot $cache)))
    if ($DryRun) {
      Write-Host 'RESULT     : DRY-RUN (nothing downloaded)'
    } else {
      Write-Host ('RESULT     : {0}' -f $result.Status)
    }
  }
  exit 0
} catch {
  $message = $_.Exception.Message
  if ($Offline -and $message -match 'cannot find|does not exist|not found|No such file|not in the cache') {
    Write-Host ''
    Write-Host ('RESULT     : OFFLINE-SKIPPED ({0})' -f $message)
    exit 0
  }
  Write-Error ('local-runtime model: {0}' -f $message) -ErrorAction Continue
  switch -Regex ($message) {
    'sha256|SHA-256|expected' { exit 3 }
    'refusing|live home' { exit 4 }
    'unknown model preset|invalid|blank|must not' { exit 2 }
    default { exit 1 }
  }
}
