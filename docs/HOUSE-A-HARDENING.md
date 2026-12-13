# House A hardening — audit and safe defaults

Status: audit complete, no live change applied.
Scope: the live portable kit at `C:\Linhome` (`DSH_HOME=C:\Linhome\home`,
`DSH_PROFILE=web`, source checkout `C:\Linhome\app` at `1fba83e1`).
Method: read-only inspection of the kit, profile, process table, listen table,
ACLs, shortcuts and scheduled tasks, plus the matching source on
`lin/house-a-hardening`. No token, key, password or camera secret is copied into
this document; only file paths, line numbers and shapes are quoted.

Goal, from Dima: **never go where poison can be picked up; the home must be small
and defensible.** The line is not asking for a fortress on a hostile network. It
is asking that a single hostile file/instruction/web page cannot become
persistence or credential theft, and that the home can be enumerated, backed up
and restored by one person.

Threat model: the house runs agents that read untrusted material (mail, web
pages, other people's files). The realistic attacker paths are:

1. **Poison → instruction**: a hostile document/page is read by an agent.
2. **Poison → persistence**: that turn edits the home, the profile composition, a
   startup entry, a scheduled task, or a plugin, so the behavior survives a
   restart.
3. **Poison → credential theft**: that turn reads tokens/keys/passwords and sends
   them out (or leaves them in a place another local account or backup can read).
4. **Network → agent**: something on the LAN reaches a local service (the camera
   bridge is the obvious one) and walks into the same command surface.

The current home fails (1) and (2) badly, and leaks (3) at rest. (4) is real via
go2rtc. Details and evidence below.

---

## Top risks (ranked)

| # | Risk | Why it matters | Severity |
|---|------|----------------|----------|
| R1 | **Every session runs `danger-full-access` with approvals `never`** — no DSH file sandbox, every approval auto-rejected | A hostile file read by any agent can write anywhere (`C:\`, `D:\`, startup folder, scheduled task XML, the home's own profile composition) and run any command. Poison becomes persistence in one turn. This is the "poison pickup" hazard itself. | Critical |
| R2 | **Secrets are readable by any local account** — `.credentials.yaml` holds the DeepSeek API key in plaintext and the 30-day browser-cookie signing secret; `launcher.log` holds the live web token; `start.txt` holds an older token; `D:\Snapshots\BACKUP-PASSWORD-NEW2.txt` is a plaintext password; daily backups copy all of it to `F:` | Inherited ACLs give `BUILTIN\Users` read and `NT AUTHORITY\Authenticated Users` modify on the home, logs and backup targets. Several local accounts are enabled (`Guest`, `remoteSH`, `CodexSandboxOffline/Online`). Read of `.credentials.yaml` = forge an owner cookie for the local API = full agent command surface. | Critical |
| R3 | **go2rtc camera bridge is network-exposed** — listens on `::` (all interfaces) for 8554/8555/1984, firewall rules allow inbound on Private **and Public**; `go2rtc.yaml` contains a Xiaomi cloud token and a plaintext source credential | go2rtc's API/RTSP have no meaningful auth by default. Anyone on the LAN (or on a public network the box joins) can watch/control the camera. This is the only intentionally network-facing service in the house. | High |

Secondary but real: the web token is written to a log by design (design weakness,
see §1); the profile composition is agent-writable under R1; plugins and the
compaction restore point execute host processes outside any DSH sandbox (§4).

---

## 1. Web exposure

### Verified good

- **Loopback bind only.** Live listener: `127.0.0.1:5363` (node pid 21468,
  `Get-NetTCPConnection`). Server command line is
  `C:\Linhome\runtime\node.exe C:\Linhome\app\apps\cli\lib\bin.js web --host 127.0.0.1 --port 5363`.
- The launcher hardcodes the loopback bind:
  `tools/portable/launcher.ps1:392` builds `@('web','--host','127.0.0.1','--port', ...)`.
  There is no launcher flag that can widen it.
- Wildcard binds are rejected twice, loudly: `packages/bundle/web-app/src/startup.ts:64`
  (flag text: "wildcard addresses are rejected"), `:95-96` (error says binding every
  interface would expose remote code execution), and again in the server schema
  `packages/host/webserver/src/index.ts:433-441`.
- **Host/Origin fence is present** for API routes: `packages/client/connection/src/api-request-trust.ts:121-151`
  requires a loopback/bind/`trustedHosts` Host, refuses `Sec-Fetch-Site: cross-site`,
  and refuses a non-same-authority Origin. `trustedHosts` defaults to empty
  (`packages/client/connection/src/index.ts:97`); the live profile sets none, so no
  remote authority is admitted.
- The API WebSocket mux (`/api/remote.mux`) is not anonymous: it is admitted only
  for a live API peer minted at `/connect`
  (`packages/host/authentication-token/src/index.ts:79-93`,
  `packages/api/gateway/src/stream-protocol.ts:8`). There is no second listener and
  no other node-exposed port.
- No CORS relaxation exists in the server: the only admission path is the fence
  above plus route auth policy (`anonymous` / `required` / `deny`,
  `packages/host/webserver/src/index.ts:94-95`), and `/connect` still requires the
  launch token.

### Verified weaknesses

- **Token at rest in a world-readable log.** The launcher captures the server's
  stdout and appends it to `C:\Linhome\launcher.log`
  (`tools/portable/launcher.ps1:441-450`; the same design is advertised in
  `C:\Linhome\README-KIT.txt:13`). Every launch therefore leaves its
  `http://127.0.0.1:<port>/?token=…` line in that file. Observed token lines:
  `launcher.log:10,22,34,83,101,119,157`; the **live** token is line 157 (launch
  `2026-12-12T16:28:49Z`, the process currently serving 5363). `C:\Linhome\start.txt`
  is a raw stdout redirect and holds another token at `start.txt:10` (port 9910
  run, now stale). File ACLs: inherited `BUILTIN\Users` read and
  `NT AUTHORITY\Authenticated Users` modify (`Get-Acl`).
- **The token is a full owner credential for 30 days' worth of cookie.** A valid
  `?token=` on `GET /` mints a signed cookie and redirects
  (`packages/host/authentication-token/src/browser-auth.ts:321-349`); `/connect`
  performs the same exchange for the API mux (`:375-409`). The cookie is HMAC-signed
  with a 32-byte secret persisted in `.credentials.yaml` and is valid for
  `cookieMaxAgeDays` = 30 by default
  (`packages/host/authentication-token/src/index.ts:22-24`,
  `browser-auth.ts:261-303, 432-444`).
- **Browser auto-open is the default.** `dsh web` hands the token URL to the
  default browser unless `--no-open` is passed
  (`packages/bundle/web-app/src/index.ts:228-251`; `README-KIT.txt:13-14`). The
  current live process was started **without** `--no-open` (command line above),
  so it did auto-open; `start.txt:11` records
  "opening the default browser; pass --no-open to disable". The autostart shortcut
  is the safer one (passes `-NoOpen`, see §4), so this only bites manual launches.
- The token URL also lands in browser history/session restore on this machine. That
  is accepted by upstream design, but it means "token in a log" is not the only
  copy.
- Old tokens in `launcher.log` are dead (tokens rotate per process), but the live
  one is not — see R2. Severity is "one local read away", not "the internet can
  see it".

---

## 2. Permissions

### Shipped defaults are sane; the live sessions override them

- Shipped composition defaults: sandbox mode
  `process.env.DSH_PERMISSION_MODE ?? 'workspace-write'`
  (`packages/bundle/base/cordis.patch.yml:259-263`), approval `ask` unless the mode
  is danger-full-access (`:275-278`), and the preset table
  `read-only`, `workspace-write` (approval `ask`), `danger-full-access`
  (approval `never`) at `:280-292`. A fresh session without env or UI override is
  therefore `workspace-write + ask`.
- I read the **live server's environment block** (read-only; PEBB of node pid
  21468). There is **no `DSH_PERMISSION_MODE`** in it; the only relevant entries are
  `DSH_HOME=C:\Linhome\home`, `DSH_PROFILE_DIR=C:\Linhome\home\profiles\web`,
  `DSH_USER_AGENT_SUFFIX=dsh-profile/web` and `LINHOME_LAUNCHER_PS1=…`. The launch
  environment is not what sets full access.
- The **sessions themselves** do. Live projection cache
  `C:\Linhome\home\storages\session_projcache\sessions\39e68bde-c9ea-4323-a4d2-84e84df3b2c7.json`
  records `"sandboxMode": … "danger-full-access"` at `:25-29`,
  `"approvalState": { "policy": "never", … }` at `:30-34`, and
  `"preset": "danger-full-access"`, `"sandbox": "danger-full-access"` at `:386-387`.
  The same pattern appears in **every** session projection file in that directory.
  So the full-access preset is being selected per session by the Web UI / inherited
  by subagents, not by the launcher config.
- Consequence on this home: the DSH file sandbox is a no-op, and "approval" cannot
  save anyone because `danger-full-access` bundles `approval: never` — the session
  notes literally say "Approval prompts are disabled in this session: actions that
  require approval are rejected automatically". A tool call can write outside the
  workspace without any prompt; the model-side path is only the agent's own
  judgment.
- The home/profile composition is inside the writable surface
  (`C:\Linhome\home\profiles\web\cordis.patch.yml`). Under R1 an agent can edit the
  profile composition — i.e. persist code that loads on next `dsh web`. **That is
  the single most dangerous fence to leave open: workspace `D:\…` writes were
  expected; home-config writes are persistence.**

### Plugins are host code; there is no per-plugin permission fence

- The loader composes npm packages into the host process. A DSH plugin has the same
  Node privileges as the server: `child_process`, full filesystem, network. There is
  no per-plugin `commands`/`writePaths`/allowlist fence in this version; the
  `writePaths` hits in this checkout are install-spec helpers in
  `packages/boot/plugin-manager/tests/operations.spec.ts`, not a runtime sandbox.
- The shipped `plugin_manager` tool itself is a privileged action: it requires
  `danger-full-access` or approval for every call and can run allowed package build
  scripts during installation
  (`packages/boot/plugin-manager/src/tools.ts:89,108`). Under R1 that tool is
  available to the model.
- Installed surface is small (good): profile `package.json` has base + web-app
  bundles plus three `file:` plugins —
  `@local/dsh-compaction-control` 1.3.0, `@local/dsh-vs` 0.10.0,
  `dsh-living-memory` 0.3.1 — resolved from `D:/Lin_projects/_plugins/*` (outside
  the kit). Profile `node_modules` is 15.7 MB; there are no MCP servers configured.
- Two of those three can spawn host processes or write outside the home; see §4.
  Any future "try this plugin" is equivalent to running an untrusted executable.

### Operating-system permissions are the only real fence today, and they are loose

- `C:\Linhome`, `C:\Linhome\home`, `C:\Linhome\home\.credentials.yaml`,
  `launcher.log`, `start.txt`, `profiles/`, `notes/` all inherit the same ACL
  (owner `DESKTOP\DmSh`, all ACEs inherited):
  `BUILTIN\Administrators` FullControl, `NT AUTHORITY\SYSTEM` FullControl,
  `BUILTIN\Users` ReadAndExecute, `NT AUTHORITY\Authenticated Users` Modify.
  No explicit deny/owner-only ACE is set on the home.
- Enabled local accounts at audit time: `DmSh`, `Guest`, `remoteSH`,
  `CodexSandboxOffline`, `CodexSandboxOnline` (`Get-LocalUser`). So "only DmSh can
  read it" is not true; anything running as those accounts, or any future local
  account, can read secrets and modify the home.
- Accept: this is the normal Windows `C:\` inheritance, not a misconfiguration of
  DSH. It is still the wrong default for a directory that now holds API keys and
  the owner API signing secret.

---

## 3. Secrets

### `.credentials.yaml` (688 bytes, 24 lines)

Keys and shapes only (values not copied):

| line | entry | shape |
|------|-------|-------|
| 3-7 | `records.client-remote-connection/browser-session` → `payload.secret` | base64url, 32-byte HMAC key |
| 8-12 | `records.client-connection/browser-session` → `payload.secret` | base64url, 32-byte HMAC key |
| 13-16 | `records.deepseek-account-platform/device` → `payload.id` | 36-char id |
| 17-22 | `records.deepseek-account-platform/default` → `payload.token` | 64-char opaque token |
| 23-24 | `refs.DEEPSEEK_API_KEY` | **plaintext provider key (35 chars, `sk-` shape)** |

Evidence for the storage semantics:
`packages/credentials/credentials-local/src/index.ts:1-10` (file precedence and
"provider-managed writable source"), `:61` (`CREDENTIALS_FILENAME`), `:28-34`
(strict refs→string mapping, i.e. plain values), and `:114-146`: the provider
enforces owner-only mode on POSIX but **explicitly skips the check on Windows**
("its ACLs are not expressible here"), at `:136-137`. The browser-session secret is
the HMAC key that signs the 30-day cookie (`browser-auth.ts:102-120, 286-292`).

So on this Windows host the only thing between another local account and a
forgeable owner cookie / the DeepSeek key is the inherited ACL of §2 — which does
not protect it. **This is R2.**

### Token artifacts at rest

- `C:\Linhome\launcher.log` — 397 lines, 58,627 bytes; token lines listed in §1,
  live token at line 157. Inherited ACL: Users read, Authenticated Users modify.
- `C:\Linhome\start.txt` — 856-byte stdout capture from an earlier launch; token at
  line 10; also says the browser was auto-opened (line 11).
- Browser history / cookie store on the host (outside this audit's reach) — the
  30-day cookie means clearing the log does not invalidate the browser session.

### DPAPI (positive finding, with a caveat)

- The user-managed DPAPI blobs were moved out of the old `.dsh` directory to
  `D:\LinhomeSecrets\dpapi` (19 `*.dpapi` files, 526–1134 bytes each, created
  2026-12-12). ACL is right: owner `BUILTIN\Administrators`, one explicit ACE
  `DESKTOP\DmSh` FullControl, inheritance disabled. BitLocker is On for C:, D:, E:,
  F:, G: (`Get-BitLockerVolume`), so at-rest theft of the disk is mitigated.
- Caveat: DPAPI is user-account-bound. Prior transcripts in this home reference
  `C:\Users\shepe\...` while the running account is `DmSh`; if the blobs came
  across accounts they are undecryptable. Verify one non-critical blob under DmSh
  before relying on DPAPI for a new secret.
- `C:\Users\DmSh\.dsh` contains no DPAPI files; it only holds AGENTS.md and the
  living-memory SQLite store (§4).

### Camera / go2rtc (R3)

- `C:\Tools\go2rtc\go2rtc_windows_amd64.exe` (pid 18780, started 2026-12-12
  15:48) listens on `::` for 8554 (RTSP), 8555 (RTSP/WebRTC) and 1984 (API).
- Windows Firewall has two **enabled inbound Allow** rules for
  `go2rtc_windows_amd64` on `Private, Public` profiles. Default inbound action is
  `NotConfigured` (i.e. block unless a rule allows), so those rules are what expose
  it. No autostart entry for go2rtc was found (not in Startup, Run keys, or
  scheduled tasks) — it is started manually, but the firewall rules persist.
- `C:\Tools\go2rtc\go2rtc.yaml` (6 lines) contains a Xiaomi cloud token blob
  (`V1:…`, long base64) and a `xiaomi://<account>:<credential>@192.168.1.92?…`
  source line carrying a plaintext source credential. File ACL is the same loose
  inherited one (`Users` read, `Authenticated Users` modify). Values not copied here.
- go2rtc's API is unauthenticated by default; RTSP may be reachable too. This is
  camera availability + privacy exposure to the LAN, and a foothold into the box.

### Backups multiply the secret surface

- `D:\Snapshots\BACKUP-PASSWORD-NEW2.txt` (241 bytes, 5 lines) is a **plaintext
  backup password**. It sits on `D:\Snapshots`, readable, with instructions to copy
  it to the manager/kit.
- `D:\Snapshots\daily-desktop.ps1` (registered as the `Linhome Desktop Daily
  Snapshot` task, daily 04:00, action `D:\Snapshots\daily-desktop.bat`) copies
  `C:\Linhome\home` (minus cache), `D:\LinhomeSecrets`, and a notes tree to
  `F:\LinhomeBackup`. So a copy of `.credentials.yaml` (plaintext DeepSeek key +
  cookie signing key) and all DPAPI blobs lands on F:.
- `F:\LinhomeBackup` ACL is inherited-loose: `Users` read, `Authenticated Users`
  modify. F: is BitLocker-encrypted, which mitigates disk theft but not local
  account reads. Artifacts exist: `daily-desktop-20261213-043012`,
  `cold-desktop-20261212-192839.rar` (49 MB), plus a `laptop-Snapshots` tree.
- `D:\Snapshots` also holds `cold-desktop-20261212-192839.rar` and the backup
  scripts; `D:\Snapshots\linhome-recovery` (the compaction restore-point target)
  did not exist at audit time.
- The compaction restore point (§5) is a third copy: it snapshots the home,
  including `.credentials.yaml`, to `D:/Snapshots/linhome-recovery` and keeps 5.

---

## 4. Plugins, tools and autostart

### Installed vs needed

- Bundles: `@deepseek-ai/dsh-base`, `@deepseek-ai/dsh-web-app`.
- Plugins: `@local/dsh-compaction-control` (third-party, GitHub ElioFanyu, 1.3.0),
  `@local/dsh-vs` (private local build, 0.10.0), `dsh-living-memory` (third-party,
  repo dearbld, 0.3.1). All are `file:` links to `D:/Lin_projects/_plugins/*`.
- This is already a small home (three plugins). The question is not pruning for
  size; it is that two of them hold host-process power and the third stores state
  outside the home.

### Which plugins can run arbitrary commands / write outside the home

- **`@local/dsh-vs`** — by purpose it spawns processes: Python engine
  (`lib/engine.js:5,20`), MSBuild (vswhere/`execFileSync` and `spawn`,
  `lib/msbuild.js:7,40,146`), and exposes `vs_info`, `vs_build`, `vs_errors`,
  `vs_run`, `vs_projects`, `vs_nav`, `vs_debug`, `vs_doctor` (`index.js:145-425`).
  `vs_run` launches a built executable; `vs_debug` starts an arbitrary executable
  under cdb. These are direct `child_process` calls from the host process — they do
  **not** pass through the DSH sandbox/approval layer. Under `workspace-write` they
  would still be a sandbox bypass; under `danger-full-access` they are just the most
  convenient RCE verb.
- **`dsh-living-memory`** — writes its SQLite store outside the home at
  `%USERPROFILE%\.dsh\dsh-living-memory\` (`core.cjs:25,46,52,198,365,572,3408`;
  observed `memory.sqlite3` 1.3 MB, `-wal` 4.5 MB, `snapshots/`). Consequence: the
  line's memory is *not* in the kit's home and is not in the home backup; restoring
  the home elsewhere silently loses memory. No child processes were found in its
  shipped `.cjs` files (scheduler runs in-process).
- **`@local/dsh-compaction-control`** — no child processes of its own, but its
  manual compaction drives `compaction-basic`'s restore point, which **spawns**
  `C:/Linhome/app/tools/linhome-backup.ps1`
  (`packages/compaction/compaction-basic/src/restore-point.ts:19,199-241`). That
  script copies the whole home, including credentials, to
  `D:/Snapshots/linhome-recovery`.
- No plugin declares a DSH permission fence, because there is none in this version.
  Anything installed later is equally powerful. Treat `plugin_manager` install as
  "run this code as the owner".

### Startup / autostart surface

- **Startup folder shortcut**:
  `C:\Users\DmSh\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup\Linhome DSH.lnk`
  → `C:\Linhome\tools\portable\launcher.cmd`, args `-Port 5363 -NoOpen`, working
  directory `C:\Linhome` (written 2026-12-12 16:23). This is the correct shape:
  loopback-only, pinned port, no browser handoff. Manual launches (the current live
  one) do not get `-NoOpen`.
- **Scheduled task** `Linhome Desktop Daily Snapshot` at 04:00 daily, action
  `D:\Snapshots\daily-desktop.bat`. Task query reported last-run result `267011`
  (`0x41303`, "task has not run") at the moment of audit, yet
  `F:\LinhomeBackup\daily-desktop-20261213-043012` exists — verify the task really
  fires and whether the directory came from a manual run. Either way the script's
  effect is the secret copy described in §3.
- go2rtc has **no** autostart entry in Startup/Run/tasks; it is started manually
  (process start time > boot). Its firewall rules are the durable part.
- No other Linhome/DSH-related tasks or Run values were found.

---

## 5. Context, compaction, continuity

### Current policy (as configured, and as observed)

Live profile patch `C:\Linhome\home\profiles\web\cordis.patch.yml`:

- `compaction-control` (lines 10-20): `thresholdPercent: 72`, `retainPercent: 50`,
  `warnPercent: 60`, `guardPercent: 72`, **`autoCompact: false`**,
  `guardEnabled: true`, `modelTool: true`, `idleOnly: true`,
  `deterministicSummary: false`.
- `compaction-basic` restore point (lines 23-34): `auto: false`,
  `thresholdRatio: 0.72`, `retainRatio: 0.5`, `restorePoint.enabled: true`,
  `keep: 5`, `backupScript: 'C:/Linhome/app/tools/linhome-backup.ps1'`,
  `snapshotsDir: 'D:/Snapshots/linhome-recovery'`,
  `sourceHome: 'C:/Linhome/home'`.

That matches the running session's own prompt (manual-only compaction, 60% warning,
72% hard guard). The policy is coherent: auto-compaction off, no surprise
summarization; at 72% the next request stops with `COMPACTION_REQUIRED` until the
owner compacts manually (or the model calls `compact_now`). Operational cost: a long
turn can hit the guard mid-work; the recovery is a manual compaction with a restore
point first.

### Is restore-point tooling coherent?

Yes in shape, with three gaps:

- `compaction-basic` accepts the keys used (`thresholdRatio`, `retainRatio`, `auto`,
  `restorePoint` — `packages/compaction/compaction-basic/src/config.ts:39-70`,
  `:104-135`); the "stale config" rejection in its tests concerns unknown keys such
  as `models`, not these.
- `C:/Linhome/app/tools/linhome-backup.ps1` exists (18,171 bytes) and is a plain
  directory snapshot with a SHA-256 manifest and `-DryRun`; no DPAPI, no external
  tools (`linhome-backup.ps1:1-54`). The runner passes
  `-Source`, `-SnapshotsDir`, `-Label`, `-Keep` (`restore-point.ts:224-241`).
- Gap A: `D:/Snapshots/linhome-recovery` did not exist at audit time. The script
  creates it on first use; exercise `-DryRun` once before the first real compaction
  so the first restore point is not the first run of the script.
- Gap B: the restore point copies the home **including `.credentials.yaml`**, a
  third secret copy (see §3). D: is BitLocker-encrypted, but the directory ACL
  should be owner-only like `D:\LinhomeSecrets`.
- Gap C: hot copy semantics. The daily script notes it copies while DSH runs and
  recommends a cold snapshot for consistency; the same caveat applies to a restore
  point taken while tools are writing sessions. Acceptable for a best-effort
  restore, not a transactional one.

### Continuity limitation (accepted)

- Web UI sessions are owned by the Web Session controller
  (`docs/subsystems/schedule.md:319,324` speak of restoring through the embedding's
  owning controller, "the Web Session controller"). A headless one-shot profile is a
  different deployment and does not serve that controller/UI, so it cannot be the
  continuity path for the browser conversation.
- Headless also **disables the credential store, authorization and DeepSeek account
  provider** on purpose (`docs/upgrade-guide/v0.2.1-alpha.2/stored-credentials-precedence/guide.md:16`),
  so a one-shot cannot even use the saved API key/login by default.
- Therefore continuity = keep `dsh web` healthy against the same `DSH_HOME`, and
  restart it there. Sessions do persist: `home/sessions/**/session.v4.jsonl.zstd`
  (8 session files, 30.9 MB at audit). A web-UI session cannot be opened from a
  headless invocation; do not promise that it can.
- Everything important to continuity is inside `C:\Linhome\home` **except** the
  living-memory SQLite DB (`%USERPROFILE%\.dsh\dsh-living-memory`) and the secrets
  (`.credentials.yaml` in the home; DPAPI in `D:\LinhomeSecrets`). A restore that
  only copies the home loses memory-DB history unless that directory is included too.
- Home size is defensible: 309 files, ~60 MB total (sessions 30.9, profile
  `node_modules` 15.7, attachments 8.2, cache 2.8, rest small). It fits a manual
  audit and a daily backup; the sessions are the only growth item.

---

## Fix plan

Classification: **(a)** config change that can be made now without Dima/UAC
(some need a DSH restart to take effect, which is a live-window act), **(b)**
code/tool change in this repo (deploy later), **(c)** needs Dima / UAC / a live
window decision.

### (a) Config changes to make now

1. **Remove token artifacts at rest (no restart, no UAC).**
   Delete `C:\Linhome\start.txt`; truncate/replace `C:\Linhome\launcher.log` after
   saving its findings. The live token comes back on the next launch (that is why
   (b) below is the durable fix), but there is no reason to keep the current one on
   disk. This is the recommended **first fix**.
2. **Tighten the home/log ACL (no UAC; owner is DmSh).**
   Save the current SDDL first (`icacls C:\Linhome /save`), then remove inheritance
   on `C:\Linhome` and grant only `DmSh`, `SYSTEM`, `Administrators`. Re-check that
   `dsh web` (same account) and the scheduled backup still work. This makes R2 much
   smaller even before secrets are moved/rotated.
3. **Default new sessions to `workspace-write` + `ask`.**
   In `home/profiles/web/cordis.patch.yml` add id-targeted rows for `sandbox-policy`
   (`mode: workspace-write`), `approval` (`policy: ask`) and the `permission` row
   (`defaultPreset: workspace-write`), then restart `dsh web` in a chosen window.
   Existing sessions keep their recorded preset; this changes new ones. Also change
   the Web UI's permission-picker setting away from `danger-full-access` so new
   sessions do not re-select it. Keep `danger-full-access` as an explicit opt-in for
   a single session when a task truly needs it.
4. **Stop exposing go2rtc to the LAN (no UAC; config + restart of go2rtc only).**
   In `C:\Tools\go2rtc\go2rtc.yaml` bind `api`/`rtsp` to `127.0.0.1` (or keep the
   camera source local-only) and remove the plaintext source credential after
   moving it into go2rtc's own secret mechanism; restart go2rtc. Then remove the two
   inbound firewall allow rules (this part needs UAC → see (c)). If the camera must
   stay reachable from a phone, put it behind the trusted LAN/VPN rather than a
   Public-profile allow rule.
5. **Remove the plaintext backup password** `D:\Snapshots\BACKUP-PASSWORD-NEW2.txt`
   and move that secret into DPAPI (`D:\LinhomeSecrets\dpapi`, ACL already tight).
   Update the copy/manager procedure referenced inside the file. Keep F: BitLocker.
6. **Verify the restore point before relying on it:** run
   `powershell -NoProfile -File C:\Linhome\app\tools\linhome-backup.ps1 -DryRun -Source C:\Linhome\home -SnapshotsDir D:\Snapshots\linhome-recovery -Label dry-run`
   (writes nothing) and confirm the target path/ACL; prefer a dedicated
   owner-only ACL on `D:\Snapshots\linhome-recovery`.
7. **Verify DPAPI blobs decrypt under the current account** (`DmSh`) on one
   non-critical blob; if they were created under `shepe`, re-export/re-import before
   trusting them.

### (b) Code/tool changes in this repo (deploy with Dima)

1. **Launcher must not persist tokens.** In `tools/portable/launcher.ps1`, redact
   `token=` (and URL query strings) from server lines before appending to
   `launcher.log`; cap/rotate the log; prefer writing it with owner-only ACL. Also
   consider defaulting `--no-open` and requiring an explicit opt-in for the browser
   handoff, since the token URL is the handoff credential.
2. **Add the read-only auditor** `tools/tests/Test-HouseAHardening.ps1` (this
   branch). It checks the launcher bind, token-in-log, home/credential ACLs, session
   permission presets, compaction policy, autostart shortcut, listeners and plugin
   sources — no writes, no secret output, `-SelfTest` for an offline fixture.
3. **Gate `dsh-vs` process verbs.** `vs_run`/`vs_debug` execute arbitrary
   executables from the host process. Under `workspace-write` this is a sandbox
   bypass; either route them through a DSH pre-execute guard/approval hook, or remove
   `vs_debug` from the default tool set until it is needed.
4. **Make living-memory portable.** Either point its store inside `DSH_HOME` (if the
   plugin config allows) or include `%USERPROFILE%\.dsh\dsh-living-memory` in the
   backup/restore procedure and document it in the kit README.
5. **Restore-point ACL/secret handling.** Add an option (or a documented step) to
   place `D:/Snapshots/linhome-recovery` under owner-only ACL and/or exclude
   `.credentials.yaml` when the goal is a code/state restore rather than a full
   secret restore.
6. **Document the token-as-credential model** in the kit README: anyone who reads
   the URL owns the session; `--no-open` should be the documented default for
   autostart.
7. Optionally add an ACL-hardening script (`tools/portable/Set-LinhomeHomeAcl.ps1`)
   mirroring (a)(2), with `-DryRun` and SDDL rollback instructions, so the fix is
   repeatable on a fresh kit.

### (c) Needs Dima / UAC / a live window

1. **Firewall**: delete the two inbound `go2rtc_windows_amd64` allow rules
   (Private+Public). Admin/UAC; Dima must confirm the camera access model first.
2. **Live ACL + credential-store move**: if the credential store should live outside
   the home, set `credentials-local.path` to a directory like
   `D:\LinhomeSecrets\credentials.yaml` (owner-only ACL) and restart; needs Dima's
   decision about portability/backups and a restart window.
3. **Rotate secrets after cleanup**: DeepSeek API key (stored plaintext today),
   the two browser-session HMAC secrets (forces re-login; coordinate the browser),
   and the Xiaomi/go2rtc credential. Rotation is Dima's call at the providers.
4. **Startup/task decisions**: whether the daily 04:00 hot backup should keep
   copying secrets, and whether the 7-day rotation window is enough. Also verify the
   task actually runs (last-result was "has not run" while an artifact existed).
5. **Optional OS-level cleanup**: `Guest` and `remoteSH` enabled accounts are
   outside DSH but enlarge the "authenticated user" set for the inherited ACLs.
   Disabling them needs admin and Dima's decision.
6. **Restart window** for (a)(3) and any launcher change from (b): DSH must not be
   restarted mid-session; pick a quiet moment and keep the restore point.

---

## Do not do (hard rules for this home)

1. **Do not launch `dsh web` with `--host` other than `127.0.0.1`, and do not add
   `--trusted-host`/a reverse proxy** to "make it reachable from the phone". The
   server's own error text says binding every interface exposes remote code
   execution; keep it loopback and use a VPN or an authenticated tunnel if remote
   access is ever required.
2. **Do not paste the token URL into chat, notes, commits, or tickets.** It is an
   owner credential. Do not commit `launcher.log`, `start.txt`,
   `.credentials.yaml`, `D:\LinhomeSecrets`, `go2rtc.yaml`, or any backup archive.
3. **Do not delete or rotate `.credentials.yaml` casually.** It holds the signing
   secret for live browser cookies; deleting it invalidates sessions and needs a
   restart + re-login. Rotate deliberately, with Dima, and delete the old cookie
   afterwards.
4. **Do not install a plugin you have not read.** A DSH plugin is host code with the
   owner's full filesystem/network/process rights; `plugin_manager` install can run
   build scripts. No "quick plugin" from a random repo, no `git clone` of unknown
   repos into the kit or profile.
5. **Do not let an agent edit `home/profiles/web/cordis.patch.yml` or any
   autostart/scheduled-task entry while in `danger-full-access`.** Review the diff of
   the home config in every hardening/repair session; composition edits are
   persistence.
6. **Do not treat `start.txt`/`launcher.log`/backups as safe to read out loud** or
   copy between machines; they intentionally contain (or contained) credentials.
7. **Do not read untrusted files with the normal reader when outside the home.**
   The kit's own rule applies: use `tools/poison/read-safe.ps1` for outside files;
   remember `docs/POISON.md` and the home contact sheet (`home/AGENTS.md:36-38`
   itself says the constitution is not a security boundary).
8. **Do not hot-copy the home and call it a consistent snapshot.** The daily script
   warns about this; a restore point is best-effort while DSH writes sessions. Use a
   cold snapshot when the goal is a byte-accurate restore.
9. **Do not run the camera bridge on `0.0.0.0`/`::` with a Public-profile firewall
   allow rule**, and do not put RTSP/API credentials in a world-readable config.
10. **Do not switch branches in the shared `D:\Lin_projects\Linhome` clone while
    another agent is working there** (this audit saw a checkout race); use a git
    worktree, then merge.

---

## Verification runbook

Read-only first:

```powershell
# 1. listeners and process identity
Get-NetTCPConnection -State Listen | Where-Object LocalPort -in 8554,8555,1984,5363 |
  Select-Object LocalAddress,LocalPort,OwningProcess

# 2. web token lines (masked)
Select-String -Path C:\Linhome\launcher.log,C:\Linhome\start.txt -Pattern 'token=' | ForEach-Object {
  $_.Line -replace '(token=)\S+','$1<REDACTED>'
}

# 3. ACLs (no content read)
Get-Acl C:\Linhome\home | Format-List Owner,AccessToString
Get-Acl C:\Linhome\home\.credentials.yaml | Format-List Owner,AccessToString

# 4. session permission presets
Select-String -Path C:\Linhome\home\storages\session_projcache\sessions\*.json `
  -Pattern '"sandboxMode"|"policy": "never"' | Group-Object Path | Select-Object Count,Name

# 5. policy file
Get-Content C:\Linhome\home\profiles\web\cordis.patch.yml

# 6. new auditor (this branch)
powershell -NoProfile -File tools\tests\Test-HouseAHardening.ps1 -KitRoot C:\Linhome
powershell -NoProfile -File tools\tests\Test-HouseAHardening.ps1 -SelfTest
```

After (a)(1) and (a)(2), re-run the auditor and `dsh web` once; confirm the home
still boots, the startup shortcut still opens the UI from loopback, the scheduler
backup still copies (to its tightened destination), and a fresh session reports
`workspace-write` when a new chat is started.

Rollback: keep the `icacls /save` output and the SDDL printed by
`tools/tests/Test-HouseAHardening.ps1`; restore with `icacls C:\Linhome /restore`.
For the permission patch, revert the three added rows in
`cordis.patch.yml` and restart. For go2rtc, restore the old listener lines and
firewall rules (export them first with `Export-NetFirewallRule`).

---

## Evidence index (source citations)

Kit observed state:

- `C:\Linhome\kit.json` — source commit `1fba83e1`, assembled 2026-12-12.
- `C:\Linhome\README-KIT.txt:11-14` — launcher usage, token logged, auto-open default.
- `C:\Linhome\tools\portable\launcher.ps1:36,392-393,441-450` — loopback bind,
  `--no-open` only when asked, server stdout logged.
- `C:\Linhome\home\profiles\web\cordis.patch.yml` — compaction policy lines 10-20,
  restore point lines 23-34.
- `C:\Linhome\home\profiles\web\package.json` — installed bundles/plugins.
- `C:\Linhome\home\storages\session_projcache\sessions\*.json` —
  `sandboxMode`/`approvalState`/`preset` records.
- `C:\Linhome\home\.credentials.yaml` — 24 lines; shapes only, values not copied.
- `C:\Linhome\home\AGENTS.md:36-38` — the home constitution explicitly says it is
  not a security boundary.
- Live processes/listeners/ACLs/shortcut/task: `Get-CimInstance Win32_Process`,
  `Get-NetTCPConnection`, `Get-Acl`, `Get-LocalUser`, `Get-BitLockerVolume`,
  `Get-ScheduledTask`, `Get-ScheduledTaskInfo`, read-only PEB environment read of
  node pid 21468 (used only to prove no `DSH_PERMISSION_MODE`).

Source citations (`lin/house-a-hardening`, base `1fba83e1`):

- `packages/bundle/base/cordis.patch.yml:259-292` — sandbox/approval/preset defaults.
- `packages/bundle/web-app/src/startup.ts:64,95-96` — wildcard-host rejection.
- `packages/host/webserver/src/index.ts:94-95,433-441` — auth policy + bind schema.
- `packages/client/connection/src/api-request-trust.ts:121-151` — Host/Origin fence.
- `packages/client/connection/src/index.ts:97` — empty `trustedHosts` default.
- `packages/host/authentication-token/src/index.ts:22-24,152-154` — cookie lifetime,
  entry URL contribution.
- `packages/host/authentication-token/src/browser-auth.ts:73-79,91-100,102-120,261-303,321-349,375-409,432-444`
  — launch token, authority binding, signed cookie, `/connect` exchange.
- `packages/api/gateway/src/stream-protocol.ts:8` — `/api/remote.mux`.
- `packages/credentials/credentials-local/src/index.ts:1-10,61,114-146` — plaintext
  YAML, POSIX-only 0600 check.
- `packages/boot/plugin-manager/src/tools.ts:89,108` — plugin install privileges.
- `packages/compaction/compaction-basic/src/config.ts:39-70,104-135` — accepted keys.
- `packages/compaction/compaction-basic/src/restore-point.ts:19,199-241` — backup
  script spawn and args.
- `docs/subsystems/schedule.md:319,324` — Web Session controller wording.
- `docs/upgrade-guide/v0.2.1-alpha.2/stored-credentials-precedence/guide.md:16` —
  headless disables the credential store.

Plugin sources (linked from the live profile, not in this repo):

- `D:/Lin_projects/_plugins/dsh-vs/lib/engine.js:5,20`;
  `.../lib/msbuild.js:7,40,146`; `.../index.js:145-425` — process spawning + tool list.
- `D:/Lin_projects/_plugins/dsh-living-memory/core.cjs:25,46,52,198,365,572,3408` —
  store under `%USERPROFILE%\.dsh\dsh-living-memory`.
- `D:/Lin_projects/_plugins/dsh-compaction-control/cordis.patch.yml` — its own
  defaults (autoCompact true) overridden by the live patch.
