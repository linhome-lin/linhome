# Functional test for tools/poison/hash-manifest.ps1, the trusted-hash gate.
#
# The test builds a throwaway owned tree, blesses it into a throwaway manifest, and
# proves the gate accepts exactly the blessed bytes: a clean tree verifies, a changed
# file is CHANGED, a new file is UNLISTED, and a single-file check answers
# TRUSTED/CHANGED/UNLISTED without touching the real manifest. It finishes by
# verifying the shipped repository manifest, so a document edit that was not
# re-blessed fails this test.
[CmdletBinding()]
param(
  # Keep the temporary tree for inspection.
  [switch]$KeepTemps
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$script:Tool = Join-Path $script:RepoRoot 'tools\poison\hash-manifest.ps1'
$script:PowerShellExe = (Get-Command powershell.exe -ErrorAction Stop).Source
$script:Checks = 0
$script:Failures = 0

function Add-Check {
  param([bool]$Passed, [string]$Name)
  $script:Checks++
  if ($Passed) {
    Write-Host ('  PASS  ' + $Name)
  } else {
    $script:Failures++
    Write-Host ('  FAIL  ' + $Name) -ForegroundColor Red
  }
}

function Assert-True {
  param([bool]$Condition, [string]$Name)
  Add-Check $Condition $Name
}

function Assert-Equal {
  param($Expected, $Actual, [string]$Name)
  $passed = $Expected -eq $Actual
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        expected: [' + $Expected + ']') -ForegroundColor DarkYellow
    Write-Host ('        actual:   [' + $Actual + ']') -ForegroundColor DarkYellow
  }
}

function Assert-Contains {
  param([string]$Text, [string]$Needle, [string]$Name)
  $passed = $Text.IndexOf($Needle, [System.StringComparison]::OrdinalIgnoreCase) -ge 0
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        missing: [' + $Needle + ']') -ForegroundColor DarkYellow
  }
}

function Write-Utf8File {
  param([string]$FilePath, [string]$Content)
  [System.IO.File]::WriteAllText($FilePath, $Content, (New-Object System.Text.UTF8Encoding($false)))
}

function Invoke-Tool {
  param([string[]]$ToolArguments)
  $previous = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    $raw = & $script:PowerShellExe -NoProfile -ExecutionPolicy Bypass -File $script:Tool @ToolArguments 2>&1
    $code = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previous
  }
  $text = ($raw | ForEach-Object { $_.ToString() }) -join "`n"
  return [pscustomobject]@{ ExitCode = $code; Output = $text }
}

$tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ('linhome-hash-manifest-' + [guid]::NewGuid().ToString('N'))
$resultCode = 0
try {
  $ownedDir = Join-Path $tempRoot 'owned'
  New-Item -ItemType Directory -Force -Path $ownedDir | Out-Null
  $manifest = Join-Path $tempRoot 'owned-md.manifest.json'
  $fileA = Join-Path $ownedDir 'alpha.md'
  $fileB = Join-Path $ownedDir 'beta.md'
  $fileC = Join-Path $ownedDir 'gamma.md'
  Write-Utf8File -FilePath $fileA -Content "# Alpha`n`nOwned text A.`n"
  Write-Utf8File -FilePath $fileB -Content "# Beta`n`nOwned text B.`n"

  Write-Host ''
  Write-Host 'hash-manifest.ps1 -- update and verify'
  $update = Invoke-Tool -ToolArguments @('-Update', '-Root', $ownedDir, '-ManifestPath', $manifest)
  Assert-Equal 0 $update.ExitCode 'U1 -Update exits 0'
  Assert-True (Test-Path -LiteralPath $manifest -PathType Leaf) 'U2 manifest file exists'
  Assert-Contains $update.Output 'files: 2' 'U3 -Update reports two owned files'

  $clean = Invoke-Tool -ToolArguments @('-Verify', '-ManifestPath', $manifest)
  Assert-Equal 0 $clean.ExitCode 'V1 clean tree verifies'
  Assert-Contains $clean.Output 'VERIFY OK: 2' 'V2 clean tree reports two matching files'

  $idempotent = Invoke-Tool -ToolArguments @('-Update', '-ManifestPath', $manifest)
  Assert-Equal 0 $idempotent.ExitCode 'U4 second -Update exits 0'
  Assert-Contains $idempotent.Output 'added 0, changed 0, removed 0' 'U5 second -Update changes nothing'

  Write-Utf8File -FilePath $fileA -Content "# Alpha`n`nOwned text A, edited.`n"
  $changedTree = Invoke-Tool -ToolArguments @('-Verify', '-ManifestPath', $manifest)
  Assert-Equal 1 $changedTree.ExitCode 'V3 edited file fails whole-tree verify'
  Assert-Contains $changedTree.Output 'CHANGED' 'V4a edited file is reported CHANGED'
  Assert-Contains $changedTree.Output 'alpha.md' 'V4b changed file is named'

  $changedSingle = Invoke-Tool -ToolArguments @('-Verify', '-Path', $fileA, '-ManifestPath', $manifest)
  Assert-Equal 1 $changedSingle.ExitCode 'V5 single-file check rejects the edited file'
  Assert-Contains $changedSingle.Output 'CHANGED' 'V6a single-file check names the mismatch state'
  Assert-Contains $changedSingle.Output 'alpha.md' 'V6b single-file check names the mismatched file'

  Write-Utf8File -FilePath $fileA -Content "# Alpha`n`nOwned text A.`n"
  Write-Utf8File -FilePath $fileC -Content "# Gamma`n`nNew unowned text.`n"
  $unlistedTree = Invoke-Tool -ToolArguments @('-Verify', '-ManifestPath', $manifest)
  Assert-Equal 1 $unlistedTree.ExitCode 'V7 new file fails whole-tree verify'
  Assert-Contains $unlistedTree.Output 'UNLISTED' 'V8a new file is reported UNLISTED'
  Assert-Contains $unlistedTree.Output 'gamma.md' 'V8b new file is named'

  $unlistedSingle = Invoke-Tool -ToolArguments @('-Verify', '-Path', $fileC, '-ManifestPath', $manifest)
  Assert-Equal 1 $unlistedSingle.ExitCode 'V9 single-file check rejects the unlisted file'
  Assert-Contains $unlistedSingle.Output 'UNLISTED' 'V10a single-file check reports UNLISTED'
  Assert-Contains $unlistedSingle.Output 'gamma.md' 'V10b single-file check names the unlisted file'

  $trustedSingle = Invoke-Tool -ToolArguments @('-Verify', '-Path', $fileB, '-ManifestPath', $manifest)
  Assert-Equal 0 $trustedSingle.ExitCode 'V11 single-file check accepts the blessed file'
  Assert-Contains $trustedSingle.Output 'TRUSTED' 'V12a single-file check reports TRUSTED'
  Assert-Contains $trustedSingle.Output 'beta.md' 'V12b single-file check names the trusted file'

  Remove-Item -LiteralPath $fileC -Force
  $restored = Invoke-Tool -ToolArguments @('-Verify', '-ManifestPath', $manifest)
  Assert-Equal 0 $restored.ExitCode 'V13 removing the unlisted file restores verification'
  Assert-Contains $restored.Output 'VERIFY OK: 2' 'V14 restored tree reports two matching files'

  $missingManifest = Invoke-Tool -ToolArguments @('-Verify', '-ManifestPath', (Join-Path $tempRoot 'absent.json'))
  Assert-Equal 2 $missingManifest.ExitCode 'E1 missing manifest exits 2'

  Write-Host ''
  Write-Host 'hash-manifest.ps1 -- shipped repository manifest'
  $shippedManifest = Join-Path $script:RepoRoot 'tools\poison\owned-md.manifest.json'
  Assert-True (Test-Path -LiteralPath $shippedManifest -PathType Leaf) 'R1 shipped manifest exists'
  if (Test-Path -LiteralPath $shippedManifest -PathType Leaf) {
    $repoVerify = Invoke-Tool -ToolArguments @('-Verify')
    Assert-Equal 0 $repoVerify.ExitCode 'R2 shipped repository manifest verifies'
    Assert-Contains $repoVerify.Output 'VERIFY OK:' 'R3 repository verify reports OK'
    $repoRecheck = Invoke-Tool -ToolArguments @('-Verify', '-Path', (Join-Path $script:RepoRoot 'tools\poison\hash-manifest.ps1'))
    Assert-True ($repoRecheck.ExitCode -ne 0) 'R4 a non-Markdown path is not in the owned manifest'
    $repoDoc = Invoke-Tool -ToolArguments @('-Verify', '-Path', (Join-Path $script:RepoRoot 'docs\AGENTS.md'))
    Assert-Equal 0 $repoDoc.ExitCode 'R5 a blessed repository document verifies as TRUSTED'
  }

  Write-Host ''
  Write-Host ('Checks: ' + $script:Checks + '; failures: ' + $script:Failures)
  if ($script:Failures -eq 0 -and $script:Checks -gt 0) {
    Write-Host 'ALL POISON HASH-MANIFEST TESTS PASSED' -ForegroundColor Green
  } else {
    Write-Host 'POISON HASH-MANIFEST TESTS FAILED' -ForegroundColor Red
    $resultCode = 1
  }
} catch {
  Write-Host ('POISON HASH-MANIFEST TESTS FAILED: ' + $_.Exception.Message) -ForegroundColor Red
  Write-Host ($_.ScriptStackTrace) -ForegroundColor DarkYellow
  $resultCode = 1
} finally {
  if (-not $KeepTemps -and (Test-Path -LiteralPath $tempRoot)) {
    $tempFull = [System.IO.Path]::GetFullPath($tempRoot)
    $tempBase = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
    if ($tempFull.StartsWith($tempBase, [System.StringComparison]::OrdinalIgnoreCase)) {
      Remove-Item -LiteralPath $tempFull -Recurse -Force -ErrorAction SilentlyContinue
    }
  } elseif ($KeepTemps) {
    Write-Host ('Temporary fixture tree kept at ' + $tempRoot)
  }
}

exit $resultCode
