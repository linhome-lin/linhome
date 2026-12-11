# Recovery chat

English | [中文](RECOVERY-CHAT.zh.md)

The `recovery` agent preset is the chat Linhome uses to repair itself. It is a shipped Web preset like `standard` and `minimal`, selectable in every Web profile, and never the default. It mounts only rows whose host services belong to the base bundle, so a missing, disabled, or broken optional plugin cannot keep it from starting. The snapshot tooling it drives is described in [Recovery and rollback](RECOVERY.md).

## What it mounts

| Row | Provides | Why it stays |
|---|---|---|
| `persona` | The recovery instructions: locate the installation, snapshot before changes, restore only with the server stopped | The chat needs its job description without a skill or an instruction file |
| `tool-pwsh` on Windows, `tool-bash` elsewhere | One shell for scripts, logs, and package commands | The only way to run `tools\linhome-backup.ps1` and `tools\linhome-restore.ps1` |
| `tool-fs` | `read`, `read_image`, `write`, `edit`, and `apply_patch` | Inspect and repair home and profile files without a shell round trip |
| `tool-jobs` | `job_output`, `job_list`, and `job_kill` | Backups and long listings must not block the conversation |

The session working directory comes from the host plane: the base bundle mounts `@deepseek-ai/dsh-working-directory`, and the shell and file tools resolve the task's workspace through it. A preset cannot own that service, so the recovery chat has no working-directory row of its own; the workspace is chosen when the task is created.

The preset deliberately declares nothing else. Compaction, skills, memory, subagents and Team mode, workflow, goal, schedule, todo, web search and fetch, MCP, Office and document tools, plugin management, plan mode, and the time context are absent. Two consequences are visible in the chat: it cannot delegate or read skills, and a very long investigation can reach the model's context limit because no compaction provider is mounted; start a new recovery task at that point.

## When to use it

- The normal modes are unavailable or unsafe: `standard`, PTC, Creator, or Minimal fails to start, or its composition is broken.
- The home was just restored, reset, or partially written, and someone must verify it and finish the repair.
- An installed plugin or a profile patch no longer resolves after a wipe, a move, or an upgrade.
- You want a chat whose tool set does not depend on optional plugins.

## Start it

### A running Web install

1. Open Linhome's Web UI and start a new task.
2. Open the preset picker and choose **Recovery chat**, or make it the new-task default in Settings under Agent presets. It appears in the roster's custom group because the preset publishes its own display copy rather than a client locale entry.
3. Send the problem, for example the launcher error, the last change, or the snapshot that should be restored.

The picker acts before the first message. A task that has already started keeps the preset it was created with.

### A profile that will not boot

If the Web profile itself fails to boot — an unparsable profile `cordis.patch.yml`, a plugin package that is gone, or a broken bundle — no preset can run inside it, because presets compose only after the host plane loads. Boot a clean copy from the shipped Web template instead and run the recovery chat there.

From a source checkout:

```sh
pnpm dsh rescue --from-default-profile web
```

From a copied kit, point the kit's own Node at the CLI entry and its home:

```powershell
$env:DSH_HOME = '<kit>\home'
& '<kit>\runtime\node.exe' '<kit>\app\apps\cli\lib\bin.js' rescue --from-default-profile web
```

The `rescue` profile is a separate `$DSH_HOME/profiles/rescue`; resetting it changes nothing in the `web` profile. Open the URL the command prints, choose Recovery chat, and repair the home from there. A broken home-level `$DSH_HOME/cordis.patch.yml` outranks every profile bundle, so a rescue boot inherits it too; move that file aside or repair it from a terminal before booting if it is the layer that fails.

### One-boot default

[tools/portable/recovery.patch.yml](../tools/portable/recovery.patch.yml) is a `--patch` overlay that sets the new-task default to `recovery` for the process that receives it. A default saved earlier in Settings outranks the overlay, so change the saved default when the overlay does not take effect. In a copied kit the same file ships inside the application copy at `<kit>\app\tools\portable\recovery.patch.yml`.

```sh
pnpm dsh rescue --from-default-profile web --patch tools/portable/recovery.patch.yml
```

## What it can repair

- Read the launcher log, the profile patch, the settings documents, and the session files to find what broke.
- Take a verified snapshot before a change: `tools\linhome-backup.ps1 -Label <operation>`.
- List, verify, and restore snapshots: `tools\linhome-restore.ps1 -List`, `-WhatIf`, then the restore with the server stopped.
- Repair a profile patch or a plugin manifest by editing files, reinstalling a package with the `dsh plugin` command, or removing the row that no longer resolves.
- Verify the result: `--dump-config`, the launcher's `-DryRun`, and a fresh task in the browser.

## Limits and blockers

- **A healthy host plane is required.** The preset is declared by `@deepseek-ai/dsh-web-app` and composes only inside a running Web host with the preset registry. A profile that cannot compose at all, a missing bundle package, or an unparsable YAML layer stops the UI before any preset exists; reset the profile from the shipped template or repair the YAML from a terminal first.
- **A model is required.** The chat is an agent conversation: it needs a reachable provider, a valid API key or credential, and network access for a hosted model. Without them only the recovery scripts and the CLI work.
- **The chat cannot restart its own server.** A restore requires the host process to be stopped, so the chat prepares and verifies the exact commands, the person runs the restore from a separate terminal, and then relaunches Linhome.
- **The scripts are Windows PowerShell 5.1 tooling.** On other platforms the chat can still repair files and run local commands, but `tools\linhome-backup.ps1` and `tools\linhome-restore.ps1` do not run there.
- **No compaction.** A long recovery task can reach the model's context limit; start a new task rather than relying on automatic history compaction.
- **Snapshots and credentials are plaintext.** A snapshot copies the home, and the home may hold API keys; never paste secrets into the chat, and keep the snapshot store off shared storage.
- **A user override wins.** The Web preset editor may replace the shipped `preset-recovery` child list; an overridden recovery preset is no longer the shipped fallback, so remove the override or use a clean profile to get it back.
- **Not the default.** The preset changes neither the standard preset nor the deployment default; choosing it is deliberate.

## Verify the fallback

The bundle test pins the declared row set, the platform gating, the persona instructions, and the not-default rule. The full Web composition test asserts the roster contains the preset.

```sh
pnpm exec vitest run packages/bundle/web-app/tests/recovery-preset.spec.ts
pnpm exec vitest run --config vitest.e2e.config.ts apps/cli/tests/web-agent-presets.e2e.ts
```
