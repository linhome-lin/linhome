# M3 UI-resume acceptance: `lin` session <-> shipped DSH web session-controller seam
#
# Thin wrapper over the extended M2 harness. It runs, in one offline pass:
#
#   ui       a fresh `lin chat` session (mock Messages endpoint) is opened through
#            the shipped DSH read path the web session-controller sits on:
#            persistence list(), the session-data cold open
#            (checkSessionLog + validateSessionLog), the projection registry with
#            the shipped agentPreset/modelSelection/title definitions,
#            foldSessionTitle, session-query readColdSessionLog, and the
#            dsh-llm assistant-stream expander. No web server, no profile, no
#            model call.
#   reverse  a real DSH journal is copied, `lin` verifies and resumes it (mock
#            turn), and the shipped DSH reader accepts the mixed journal — the
#            M2 direction, kept as the M3 regression.
#   gate     gofmt / go vet / go test -short in tools/lin.
#
# Safety: the live home is only READ to pick a journal to copy; every write
# happens under a temp work root; the shipped modules are imported read-only by
# absolute path; the dummy DEEPSEEK_API_KEY only reaches a loopback mock.
#
# Usage:
#   powershell -File tools/m3/run-m3-acceptance.ps1
#   powershell -File tools/m3/run-m3-acceptance.ps1 -KeepArtifacts -WorkRoot D:\m3-run
#   powershell -File tools/m3/run-m3-acceptance.ps1 -Only ui
#
# Exit 0 only when every requested check passed.

[CmdletBinding()]
param(
    [string]$WorkRoot = (Join-Path $env:TEMP ("linhome-m3-" + (Get-Date -Format 'yyyyMMdd-HHmmss'))),
    [string]$DshApp = $(if ($env:DSH_APP) { $env:DSH_APP } else { 'C:\Linhome\app' }),
    [string]$NodePath = $env:LINHOME_NODE,
    [string]$LiveSessions = 'C:\Linhome\home\sessions',
    [string]$ReverseJournal = '',
    [ValidateSet('m3', 'ui', 'reverse')]
    [string]$Only = 'm3',
    [switch]$KeepArtifacts
)

$ErrorActionPreference = 'Stop'

$harness = Join-Path (Split-Path $PSScriptRoot -Parent) 'm2\run-m2-acceptance.ps1'
$forward = @{
    WorkRoot       = $WorkRoot
    DshApp         = $DshApp
    LiveSessions   = $LiveSessions
    Only           = $Only
    KeepArtifacts  = $KeepArtifacts
}
if ($NodePath) { $forward['NodePath'] = $NodePath }
if ($ReverseJournal) { $forward['ReverseJournal'] = $ReverseJournal }

& $harness @forward
exit $LASTEXITCODE
