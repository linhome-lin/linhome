# Desktop application

English | [中文](DESKTOP.zh.md)

Linhome also runs as an Electron desktop application, not only as the Web UI that the portable launcher serves. The desktop application is a Windows x64 Electron shell around the same `dsh` runtime and the same profiles; it adds a native window, device-level shortcut preferences, and the packaged Computer Use helper. This page covers the local unsigned build: what it needs, the one command that builds and stages it, what it produces, how to start it, and which release guarantees it does not have yet. [Windows packaging](../apps/desktop/packaging/README.md#unsigned-windows-test-installer) owns the packaging stages and release settings; [pack-desktop.ps1](../tools/portable/pack-desktop.ps1) is the fork-owned script this page documents.

## Prerequisites

- **Windows x64.** `package:win:x64:unsigned` rejects other build hosts, and the Electron target is x64 only.
- **A prepared checkout.** `pnpm install --frozen-lockfile` must have run: the build uses the checkout's own pnpm JavaScript entry and its production dependency graph. The script builds the application itself; no earlier `pnpm run build` is required.
- **Node.js inside the repository engine range** `^24.22.3 || >=26.13.1`. A `node` shim that leads to another DSH runtime can be outside the range, so the script validates every candidate and reports the versions it rejected; pass `-NodeExe` to pin one.
- **PowerShell 7 with Authenticode support.** The packaging toolchain probe requires `pwsh`. The default is the portable install at `D:\Tools\pwsh7`; pass `-PwshRoot` for another directory. Windows PowerShell 5.1 runs the script itself and the installer-resource step, not the probe.
- **Visual Studio 2022 C++ Build Tools with the x64 toolset, a Windows SDK, and the .NET SDK 10.** The build compiles the three shared-texture addons and the x64 installer window frame with `cl.exe`, and publishes the Computer Use helper with `dotnet publish`. That helper project sets C# language version 14, so the .NET 9 SDK is not enough; the portable default is `D:\Tools\dotnet10`.
- **`tar.exe` and `robocopy.exe`.** Both ship with Windows; packaging archives the runtime with `tar`, and the script copies the application tree with `robocopy`.
- **Network access on the first build.** The build downloads the Electron 44.11.5 distribution (about 158 MB), the pinned Node.js 24.22.3 archive, the CPython 3.12 standalone distribution and its wheels, the production npm closure of `@deepseek-ai/dsh`, and the Computer Use helper's NuGet packages. Later builds reuse the archives under `apps\desktop\.desktop-build\downloads` and the pnpm store under `apps\desktop\.desktop-build\pnpm-store`.
- **`apps\desktop\.env.windows`.** This Git-ignored file owns the application ID and the mandatory-update policy. When it is missing, the script writes one with `DSH_DESKTOP_APP_ID=com.linhome.app` and the test-policy placeholders; when it exists but has no application ID line, the script appends the line; when it declares a different application ID, the script stops rather than overriding the file. Never commit it.

## Build and stage

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack-desktop.ps1
```

The script resolves the checkout from its own location, validates the tools above, runs the repository's unsigned directory build, verifies that `Linhome.exe` is an x64 PE image, copies the unpacked tree into `<target>\desktop`, verifies the copy's hash against the build output, and writes `<target>\desktop.json`. The default target is `D:\Linhome-kit`, the same kit root that [pack.ps1](../tools/portable/pack.ps1) assembles, so the desktop application can be added to a portable kit without a second directory. Only `<target>\desktop` and `<target>\desktop.json` are replaced; the kit's other files are left alone.

| Option | Meaning |
|---|---|
| `-TargetDir <dir>` | Kit root that receives `desktop\` and `desktop.json`. Default: `D:\Linhome-kit`. |
| `-SourceRepo <checkout>` | Checkout to build. Default: the parent of this script's `tools\portable` folder. |
| `-PwshRoot <dir>` | Directory holding the portable `pwsh.exe` that leads `PATH` for the build. Default: `D:\Tools\pwsh7`; a `pwsh.exe` on `PATH` is the fallback. |
| `-DotnetRoot <dir>` | Directory holding the .NET SDK 10 `dotnet.exe` that leads `PATH` for the build. Default: `D:\Tools\dotnet10`; a .NET 10 SDK on `PATH` is the fallback. |
| `-NodeExe <node.exe>` | Node.js used for the build. Default: the first candidate inside the repository engine range. |
| `-SkipBuild` | Copy the existing unsigned build output instead of rebuilding. Use it to re-stage a tree; staging does not change the artifact. |

Exit codes: `0` built and staged, `1` build or staging failed, `2` invalid command line, `3` missing prerequisite, `4` target conflicts with the checkout, the user home, or the filesystem root.

The build runs this repository command under the hood:

```powershell
node node_modules\pnpm\bin\pnpm.cjs --filter @deepseek-ai/dsh-desktop run package:win:x64:unsigned -- --dir
```

The start entry is deliberately the checkout's pnpm JavaScript file rather than `pnpm` from `PATH`. The packaging script relaunches pnpm as `node <npm_execpath>`, and the standalone `pnpm.exe` distribution exports itself through `npm_execpath`; Node then fails with `ERR_UNKNOWN_FILE_EXTENSION` for the `.exe` path before the first build step. Running the same command through `node node_modules\pnpm\bin\pnpm.cjs` keeps `npm_execpath` a `.cjs` file, so every nested pnpm invocation starts. The script puts the validated Node.js and PowerShell 7 directories first on `PATH` for the same reason.

## Output layout

```text
D:\Linhome-kit\
  desktop\                     unsigned win-unpacked application tree
    Linhome.exe                the Electron application
    resources\
      app.asar                 renderer, main process, and the dsh runtime descriptor
      app.asar.unpacked\       native addons, Computer Use helper, Office engine files
      runtime\                 the primary runtime, Electron's bundled Node, pnpm
  desktop.json                 build and staging record
```

`desktop.json` records the product version, the application ID, the build and staging times, the staged tree's file count and byte size, the `Linhome.exe` size and SHA-256, the checkout commit and branch, the Node.js, PowerShell, and pnpm versions used, the build command, the build log path, and the intermediate artifact directory. The intermediate build output stays under `apps\desktop\.desktop-build\targets\win-x64\unsigned-artifacts\`; the per-run stage evidence is under `apps\desktop\.desktop-build\packaging-runs\<run>\events.jsonl`, and the script's build log is `apps\desktop\.desktop-build\logs\pack-desktop-<timestamp>.log`. Both directories are Git-ignored.

## Start it

```powershell
$env:DSH_HOME = 'D:\Linhome-kit\desktop-home'
& 'D:\Linhome-kit\desktop\Linhome.exe'
```

Point `DSH_HOME` at a directory for this copy: profiles, sessions, credentials, and the desktop plugin profile land there, exactly as the Web UI does. The packaged application manifest names the product `Linhome`, so Electron sets the application name to `Linhome`, derives the default user data directory `%APPDATA%\Linhome`, acquires the single-instance lock there, and shows the window. Device preferences such as shortcut overrides, window state, caches, and logs stay under that directory, independently of `DSH_HOME`. Pass `--user-data-dir=<directory>` when those preferences must live beside the kit instead of in the Windows profile directory.

Without `DSH_HOME` the application uses `%USERPROFILE%\.dsh`, which would mix a test copy with an existing installation. A first start creates the home and the `desktop` profile, shows the window, and may take longer while the operating system and antivirus scan the new files. Close the window to stop the application; no server is left running.

## Unsigned status

The build is deliberately unsigned and local:

- **No Authenticode signature.** Windows shows the application as an unknown publisher, and SmartScreen may need **More info → Run anyway** on first launch. Nothing in this fork has a signing certificate, a timestamp authority, or a signing pipeline yet.
- **No installer.** The output is an unpacked application tree. Copy or move `desktop\` as a whole; `Linhome.exe` needs `resources\` beside it. There is no NSIS installer, no uninstall entry, and no Start-menu integration.
- **No automatic updates.** Unsigned builds carry no update feed, no release record, and only the update channel metadata the shell reads; automatic updates are not configured and are not tested. The `upload` commands cannot publish an unsigned artifact because it has no release completion record.
- **The application ID is not a signature.** `com.linhome.app` identifies the application to Windows for a future installer and separates its data from another vendor's; it says nothing about who built or signed this copy.
- **Not qualified for distribution.** No release signing, no notarization equivalent, no update qualification, and no reproducible-build claim. Use it for local evaluation and smoke testing only.
- **Windows x64 only.** The repository can package macOS and other Windows architectures, but this fork has neither the hosts nor the credentials to qualify them, and `pack-desktop.ps1` builds only `win-x64`.

**Measured on the reference host:** the successful packaging run took 16.3 minutes (976 seconds) and produced a 1,104.4 MB tree in 7,995 files; `Linhome.exe` is 235.1 MB. The run included a 100-second Electron download and the first-run primary-runtime and npm-closure downloads. An earlier failed attempt had already completed the repository build that this run invoked incrementally, and that stage accounts for about five more minutes on a cold checkout. A later warm-cache rebuild of the same tree, with the packaged product identity fixed, took 9.5 minutes (567 seconds) and reproduced the same tree size and file count.

## Troubleshooting

- `ERR_UNKNOWN_FILE_EXTENSION ... pnpm.exe`: the build was started through the standalone `pnpm.exe`; run `pack-desktop.ps1`, or start pnpm through `node node_modules\pnpm\bin\pnpm.cjs`.
- `Node.js satisfying "..." was not found`: the `node` on `PATH` is outside the engine range; pass `-NodeExe` or put a supported Node.js first on `PATH`.
- `PowerShell 7 with Authenticode support was not found`: unpack the official PowerShell 7 Windows x64 zip into `D:\Tools\pwsh7` (or another directory) and pass `-PwshRoot`.
- `... owns the application ID and declares "...", but this build expects "com.linhome.app"`: edit `apps\desktop\.env.windows` instead of overriding it from the shell; the packaging loader deliberately ignores ambient release variables.
- `Win32Exception` while compiling the installer frame: install the Visual Studio C++ Build Tools with the x64 toolset and a Windows SDK.
- `CS1617: Invalid option "14.0" for /langversion`: the active .NET SDK is older than 10; install the .NET 10 SDK and pass `-DotnetRoot`.
- The application exits within a second with exit code 0 and no window: another copy already owns the single-instance lock in `%APPDATA%\Linhome`; close it and retry. If the exit repeats with no other copy running, start once with `--user-data-dir=<scratch directory>` to rule out an unwritable user data directory, and read the Electron crash reports under `%APPDATA%\Linhome\logs`.
- A failed build leaves evidence: read the last lines of `apps\desktop\.desktop-build\logs\pack-desktop-<timestamp>.log` and the failing run's `events.jsonl` before retrying. Long stages such as the host bundle print nothing until they finish, so a quiet log is not a hung build.
- Re-running the full build is usually unnecessary for staging changes; pass `-SkipBuild` to re-stage the existing artifact.
