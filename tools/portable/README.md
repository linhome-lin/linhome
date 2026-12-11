# Portable Linhome

English | [中文](README.zh.md)

The portable launcher is the portable-home layer of Linhome: one directory that can be copied elsewhere, launched without installing Linhome and without writing to `%APPDATA%` or the registry, and that keeps all of its DeepSeek Harness user data in its own `home\`. [pack.ps1](pack.ps1) extends that layer into a self-contained kit that also carries the application checkout and its own Node.js runtime, so a copied kit needs neither `LINHOME_REPO_ROOT` nor a system Node.js. The launcher starts the web UI; the Electron desktop application is a separate optional layer that [pack-desktop.ps1](pack-desktop.ps1) builds into the same kit root, described in [the desktop guide](../../docs/DESKTOP.md).

## Layout

A plain checkout is a portable root. Running the launcher inside this repository makes the checkout the portable root, so `home\`, `notes\`, and `launcher.log` appear beside `tools\`.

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

A self-contained kit assembled by `pack.ps1` adds the application and the runtime:

```text
Linhome-kit\
  app\                      Linhome application checkout; CLI entry app\apps\cli\lib\bin.js
  runtime\node.exe          bundled Node.js runtime
  home\                     DSH_HOME for this copy; profiles and sessions live here
  notes\                    notes and user files for this copy; never written by Linhome
  desktop\                  optional unsigned Electron desktop application
  desktop.json              desktop build and staging record
  launcher.log              transcript of the launcher and the server it starts
  kit.json                  assembly record: source commit, versions, sizes
  README-KIT.txt            start instructions and layout
  tools\portable\           launcher.ps1, launcher.cmd, README.md
```

`home\`, `notes\`, and `launcher.log` are created on the first real launch; they are gitignored and must not be committed. Copy the whole directory to move the installation and its data together.

## Self-contained kit

`pack.ps1` assembles a directory that starts from any location without environment variables and without an installed Node.js:

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack.ps1
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack.ps1 -TargetDir E:\Linhome-kit -IncludeHome
```

The default target is `D:\Linhome-kit`. `-TargetDir` selects another empty directory; a non-empty target needs `-Force`. `-IncludeHome` copies the checkout's `home\` instead of starting with an empty home. `-SourceRepo` packages another checkout, and `-SkipRepoNodeModulesCopy` skips a large temporary copy without changing the assembled kit. `-Help` prints the options and exit codes.

The checkout copy uses `robocopy /E /XJ` and excludes `.git`, `snapshots`, `tools\tests`, `*.log`, and the checkout's own `home\` and `notes\`; build output is included. `/XJ` also drops pnpm's junction links inside `node_modules`, and those links would point at the source checkout after a move. The kit therefore replaces `app\node_modules` with the repository's symlink-free production dependency closure: `pnpm deploy --filter dsh-python-runtime-closure --prod --config.node-linker=hoisted ...`, the same closure the Python runtime wheel packages. The closure contains every runtime package, including the shipped web profile plugins and the Web frontend, as real directories with no reparse points. Assembly needs `pnpm` and either a complete pnpm store or network access; no later step needs the network.

`runtime\node.exe` is copied from the Node.js the repository uses, in discovery order `LINHOME_NODE`, a `node.exe` below `%USERPROFILE%\.dsh\dsh-runtimes\`, then `node.exe` on `PATH`. `pack.ps1` runs the copied binary once, records its version, and copies DLLs from the source directory only when the binary cannot start alone.

`kit.json` records the format version, product version, source repository, commit, branch and dirty flag, bundled Node version and source, dependency-closure source and size, and the assembly time. `README-KIT.txt` carries the start command and layout for a reader who does not open JSON. Assembly of a built checkout produces a kit of roughly 1.2 GB.

## Optional desktop application

`pack-desktop.ps1` builds the unsigned Windows x64 Electron desktop application and stages it into `<target>\desktop` with its record in `<target>\desktop.json`; the kit's `app\`, `runtime\`, `home\`, and launcher stay unchanged. Both scripts default to `D:\Linhome-kit`, so one kit root can carry the web layer and the desktop layer:

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack-desktop.ps1
```

The desktop build has its own toolchain and network prerequisites, needs a checkout rather than an assembled kit, and produces an unsigned local test build without an installer or automatic updates. [The desktop guide](../../docs/DESKTOP.md) owns its prerequisites, options, output layout, and limits.

## Prerequisites

- Windows PowerShell 5.1 or later. The wrappers run the built-in `powershell.exe` with `-NoProfile`.
- A Node.js runtime: a kit carries `runtime\node.exe` and needs no installed Node.js; a plain checkout uses the first candidate that exists: `LINHOME_NODE`, `<portable>\runtime\node.exe`, a `node.exe` below `%USERPROFILE%\.dsh\dsh-runtimes\`, then `node.exe` from `PATH`. The current repository requires Node `^24.22.3 || >=26.13.1`; other versions may boot but are not supported.
- A prepared Linhome checkout: the launcher uses `<portable>\app` when it is a checkout, `LINHOME_REPO_ROOT` when set, the portable root when it is a checkout, then the nearest ancestor of the launcher that is a checkout. A checkout is recognized by a root `package.json` named `@deepseek-ai/dsh-root` and an `apps\cli\package.json` named `@deepseek-ai/dsh`.
- For assembly only: `pnpm` (the package manager declared by `package.json`) and the built CLI entry `apps\cli\lib\bin.js`. Prepare a fresh checkout once with `pnpm install` and `pnpm run build:artifacts`.

## Launching

Run the wrapper from the portable root, or from any directory by path. It does not matter where the current directory is: the launcher resolves every path from its own location. A copied kit is launched the same way.

```bat
tools\portable\launcher.cmd
tools\portable\launcher.cmd -Port 63652 -NoOpen
```

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\launcher.ps1 -DryRun
```

`-Port` pins the loopback port; the default `0` lets the operating system pick a free one. `-NoOpen` suppresses the browser window. The launcher forces `DSH_HOME=<portable>\home` and `DSH_PROFILE_DIR=<portable>\home\profiles\web` for the server, serves on `127.0.0.1` only, and prints the token URL to open. Server output is appended to `launcher.log` together with the launcher's own lines. `-DryRun` prints the resolved plan, validates Node, the CLI entry, and the port, and writes nothing.

Exit codes: `0` clean stop (`-DryRun`: a real run would start), `1` launcher or server failure, `2` invalid command line, `3` requested port is already in use, `4` missing prerequisite such as Node, the application tree, or the CLI entry.

Environment overrides: `LINHOME_PORTABLE_ROOT` relocates the portable root, which is useful when the launcher files are moved without the rest of the kit; `LINHOME_REPO_ROOT` names an application checkout; `LINHOME_NODE` names a `node.exe`. A self-contained kit needs none of them.

## What is not portable yet

- The Electron desktop application is not launched by the portable launcher. `pack-desktop.ps1` builds and stages it into `desktop\`, and starting it is a separate action; only the web UI is launched here.
- The kit is Windows x64 only: the launcher is Windows PowerShell and `runtime\node.exe` is a Windows executable.
- Model access is not portable: `home\.credentials.yaml` or the environment must carry a DeepSeek API key for each copy, and the network is required. Model weights are never part of Linhome.
- Shared agent configuration still resolves outside the kit: user-global instructions and skills under `DSH_AGENTS_HOME` (default `~\.agents`) and the host shell environment. `home\` and `notes\` do not contain them.
- The application dependency closure is assembled with `pnpm deploy` on the packaging machine; rebuilding it requires pnpm and network access or a complete pnpm store.
- System paths remain host dependencies: the OS temp directory is used by the operating system, and the OS profile directory is read while the launcher and pack script discover Node.js.

## Verify and restore drill

1. Copy the portable directory to a new location. Leave its `home\` absent to simulate a fresh copy, or copy `home\` with it to move the data.
2. Run `launcher.cmd -DryRun` and confirm that `DSH_HOME`, `launcher.log`, the CLI entry, and the free port all resolve inside the copied directory.
3. Run `launcher.cmd -NoOpen -Port <free port>`, open the printed token URL, and confirm that the web UI loads and that a new session can be created.
4. Stop the launcher with Ctrl+C, or by closing its window. Confirm the port is closed; no server must remain running.
5. To restore a copy, stop it, replace its `home\` with the previous `home\`, then repeat steps 2 and 3. For verified snapshots of `home\` use [the Linhome recovery tooling](../../docs/RECOVERY.md) (`tools\linhome-backup.ps1` and `tools\linhome-restore.ps1`).
6. Run the automated test from the repository; it assembles a kit, copies it, starts the copy, checks the HTTP fence and token page, compares live-home markers, and cleans up on its own.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-LinhomeKit.ps1
```

The kit test assembles a kit in a temporary directory with `pack.ps1`, verifies the layout and `kit.json`, proves the kit has no reparse points, copies the kit to a second directory, and starts `launcher.cmd` from the copy with a 90 second readiness deadline. It checks that the launcher resolves `app\`, `runtime\node.exe`, and `home\` inside the copy without `LINHOME_REPO_ROOT` or `LINHOME_NODE`; that `GET /` answers with the auth fence and the printed token URL returns the HTML page; that the copy's `home\` receives the web profile; and that the live `%USERPROFILE%\.dsh` markers gain no writes. It allows 90 seconds for startup, reports every check, and stops the whole process tree and removes its temporary tree afterwards.

[Test-LinhomePortable.ps1](../tests/Test-LinhomePortable.ps1) covers the plain-checkout launcher separately. The kit test accepts `-SkipRepoNodeModulesCopy` to shorten the pack step, `-KeepTemps` to inspect the assembled kit, and `-StartupTimeoutSeconds` to change the measured readiness deadline.

## Troubleshooting

- `ERROR: node.exe not found`: install Node, point `LINHOME_NODE` at `node.exe`, or place a runtime at `<portable>\runtime\node.exe`.
- `ERROR: port <n> is already in use`: choose another `-Port`, omit `-Port` to let the OS pick one, or stop the process that owns the port.
- `ERROR: no CLI entry found`: run `pnpm install` and `pnpm run build:artifacts` in the checkout, or set `LINHOME_REPO_ROOT` to a prepared checkout.
- `ERROR: no Linhome application found`: restore `app\` in the kit, run the launcher from a checkout, or set `LINHOME_REPO_ROOT`.
- `pack.ps1` fails at `pnpm deploy`: install the declared pnpm version, make sure the checkout is built (`apps\cli\lib\bin.js` exists), and allow the deploy to reach the pnpm store or the network.
- The first start after copying a kit can take longer than a relaunch while the operating system and antivirus scan the new files; later starts reuse the file cache.
- Server startup failures include the child's output in `launcher.log`; read the tail of that file first.
