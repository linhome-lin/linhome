# Portable Linhome

English | [中文](README.zh.md)

The portable launcher is the first portable-home layer of Linhome: one directory that can be copied elsewhere, launched without installing Linhome and without writing to `%APPDATA%` or the registry, and that keeps all of its DeepSeek Harness user data in its own `home\`. It starts the Linhome web UI from an existing checkout; it does not package the Electron desktop application yet.

## Layout

A portable root is any directory with this layout. Running the launcher inside this repository makes the checkout the portable root, so `home\`, `notes\`, and `launcher.log` appear beside `tools\`.

```text
Linhome\
  home\                     DSH_HOME for this copy; profiles and sessions live here
  notes\                    notes and user files for this copy; never written by Linhome
  launcher.log              transcript of the launcher and the server it starts
  tools\
    portable\
      launcher.ps1          the launcher
      launcher.cmd          Windows command wrapper for launcher.ps1
```

`home\`, `notes\`, and `launcher.log` are created on the first real launch; they are gitignored and must not be committed. Copy the whole directory to move the installation and its data together.

## Prerequisites

- Windows PowerShell 5.1 or later. The wrapper runs the built-in `powershell.exe` with `-NoProfile`.
- Node.js. The launcher uses the first candidate that exists: `LINHOME_NODE`, `<portable>\runtime\node.exe`, a `node.exe` below `%USERPROFILE%\.dsh\dsh-runtimes\`, then `node.exe` from `PATH`. The current repository requires Node `^24.22.3 || >=26.13.1`; other versions may boot but are not supported.
- A Linhome checkout to launch. The launcher uses `LINHOME_REPO_ROOT` when set; otherwise the portable root when it is a checkout; otherwise the nearest ancestor of the launcher that is a checkout. A checkout is recognized by a root `package.json` named `@deepseek-ai/dsh-root` and an `apps\cli\package.json` named `@deepseek-ai/dsh`.

The application code is not bundled yet. A prepared checkout needs either the built CLI entry `apps\cli\lib\bin.js` or the source entry `apps\cli\src\bin.ts` plus `node_modules\tsx`. Prepare a fresh checkout once with `pnpm install` and `pnpm run build:artifacts`; the launcher prefers the built entry and falls back to the source entry through tsx.

## Launching

Run the wrapper from the portable root, or from any directory that contains the written command. It does not matter where the current directory is: the launcher resolves every path from its own location.

```bat
tools\portable\launcher.cmd
tools\portable\launcher.cmd -Port 63652 -NoOpen
```

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\launcher.ps1 -DryRun
```

`-Port` pins the loopback port; the default `0` lets the operating system pick a free one. `-NoOpen` suppresses the browser window. The launcher forces `DSH_HOME=<portable>\home` and `DSH_PROFILE_DIR=<portable>\home\profiles\web` for the server, serves on `127.0.0.1` only, and prints the token URL to open. Server output is appended to `launcher.log` together with the launcher's own lines. `-DryRun` prints the resolved plan, validates Node, the CLI entry, and the port, and writes nothing.

Exit codes: `0` clean stop (`-DryRun`: a real run would start), `1` launcher or server failure, `2` invalid command line, `3` requested port is already in use, `4` missing prerequisite such as Node or the checkout.

Environment overrides: `LINHOME_PORTABLE_ROOT` relocates the portable root, which is useful when the launcher files are moved without the rest of the kit; `LINHOME_REPO_ROOT` names the checkout; `LINHOME_NODE` names a `node.exe`. None of them is required for the documented layout.

## What is not portable yet

- The Electron desktop application is still installed and packaged separately. Only the web UI is launched here.
- Node is discovered, not bundled. `runtime\node.exe` is supported but nothing ships it yet.
- The application code remains an existing checkout with `node_modules\` and/or build output. A standalone application bundle with the runtime is the next portability step.
- Model access is not portable: `home\.credentials.yaml` or the environment must carry a DeepSeek API key for each copy, and the network is required. Model weights are never part of Linhome.
- Shared agent configuration still resolves outside the kit: user-global instructions and skills under `DSH_AGENTS_HOME` (default `~\.agents`) and the host shell environment. `home\` and `notes\` do not contain them.
- System paths remain host dependencies: the OS profile directory is read for Node discovery and the host temp directory is used by the operating system.

## Verify and restore drill

1. Copy the portable directory to a new location. Leave its `home\` absent to simulate a fresh copy, or copy `home\` with it to move the data.
2. Run `launcher.cmd -DryRun` and confirm that `DSH_HOME`, `launcher.log`, the CLI entry, and the free port all resolve inside the copied directory.
3. Run `launcher.cmd -NoOpen -Port <free port>`, open the printed token URL, and confirm that the web UI loads and that a new session can be created.
4. Stop the launcher with Ctrl+C, or by closing its window. Confirm the port is closed; no server must remain running.
5. To restore a copy, stop it, replace its `home\` with the previous `home\`, then repeat steps 2 and 3. For verified snapshots of `home\` use [the Linhome recovery tooling](../../docs/RECOVERY.md) (`tools\linhome-backup.ps1` and `tools\linhome-restore.ps1`).
6. Run the automated test from the repository; it performs the copy, dry run, real start, HTTP check, live-home check, and cleanup on its own.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-LinhomePortable.ps1
```

The test copies `launcher.ps1` and `launcher.cmd` into a temporary `Linhome\tools\portable` kit, points `LINHOME_REPO_ROOT` at this checkout, and verifies that the alternate `home\` receives the web profile, that `http://127.0.0.1:<port>/` answers with the auth fence and the token URL returns the page, and that the live `%USERPROFILE%\.dsh` home gains no profile file or marker. It allows 60 seconds for startup, reports every check, and stops the whole process tree and removes its temporary tree afterwards.

## Troubleshooting

- `ERROR: node.exe not found`: install Node, point `LINHOME_NODE` at `node.exe`, or place a runtime at `<portable>\runtime\node.exe`.
- `ERROR: port <n> is already in use`: choose another `-Port`, omit `-Port` to let the OS pick one, or stop the process that owns the port.
- `ERROR: no CLI entry found`: run `pnpm install` and `pnpm run build:artifacts` in the checkout, or set `LINHOME_REPO_ROOT` to a prepared checkout.
- Server startup failures include the child's output in `launcher.log`; read the tail of that file first.
