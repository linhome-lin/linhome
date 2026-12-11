# 桌面应用

[English](DESKTOP.md) | 中文

Linhome 除了以便携启动器提供的 Web UI 运行，也以 Electron 桌面应用运行。桌面应用是围绕同一份 `dsh` 运行时和同一组 profile 的 Windows x64 Electron 外壳；它增加了原生窗口、设备级快捷键偏好和随包发布的 Computer Use helper。本页介绍本地未签名构建：需要什么、一条命令如何构建并暂存、产物是什么、如何启动，以及它目前还不具备哪些发布保证。[Windows 打包](../apps/desktop/packaging/README.zh.md#unsigned-windows-test-installer)负责打包阶段与发布配置；[pack-desktop.ps1](../tools/portable/pack-desktop.ps1) 是本页记录的 fork 自有脚本。

## 前置条件

- **Windows x64。** `package:win:x64:unsigned` 拒绝其他构建宿主机，Electron 目标也只有 x64。
- **准备好的 checkout。** 必须已运行 `pnpm install --frozen-lockfile`：构建使用 checkout 自带的 pnpm JavaScript 入口及其生产依赖图。脚本会自行构建应用，不需要先运行 `pnpm run build`。
- **位于仓库引擎范围 `^24.22.3 || >=26.13.1` 内的 Node.js。** 指向其他 DSH 运行时的 `node` shim 可能不在该范围内，因此脚本会校验每个候选并报告被拒绝的版本；可用 `-NodeExe` 固定一个。
- **带 Authenticode 支持的 PowerShell 7。** 打包工具链探测要求 `pwsh`。默认是 `D:\Tools\pwsh7` 下的便携安装；其他目录用 `-PwshRoot`。Windows PowerShell 5.1 运行脚本本身和安装器资源步骤，不运行该探测。
- **带 x64 工具集的 Visual Studio 2022 C++ Build Tools、Windows SDK 和 .NET SDK 10。** 构建用 `cl.exe` 编译三个 shared-texture 附加组件和 x64 安装器窗口框架，并用 `dotnet publish` 发布 Computer Use helper。该 helper 工程把 C# 语言版本设为 14，因此 .NET 9 SDK 不够；默认便携安装位于 `D:\Tools\dotnet10`。
- **`tar.exe` 与 `robocopy.exe`。** 两者随 Windows 提供；打包用 `tar` 归档运行时，脚本用 `robocopy` 复制应用目录树。
- **首次构建需要网络访问。** 构建会下载 Electron 44.11.5 分发包（约 158 MB）、固定版本的 Node.js 24.22.3 归档、CPython 3.12 独立分发及其 wheel、`@deepseek-ai/dsh` 的生产 npm 依赖闭包，以及 Computer Use helper 的 NuGet 包。后续构建复用 `apps\desktop\.desktop-build\downloads` 下的归档和 `apps\desktop\.desktop-build\pnpm-store` 下的 pnpm store。
- **`apps\desktop\.env.windows`。** 这个被 Git 忽略的文件拥有应用 ID 和强制更新策略。文件缺失时，脚本会写入包含 `DSH_DESKTOP_APP_ID=com.linhome.app` 和测试策略占位值的文件；文件存在但没有应用 ID 行时，脚本追加该行；文件声明了不同应用 ID 时，脚本停止而不是覆盖该文件。不要提交该文件。

## 构建与暂存

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack-desktop.ps1
```

脚本从自身位置解析 checkout，校验上述工具，运行仓库的未签名目录构建，验证 `Linhome.exe` 是 x64 PE 映像，把解包目录树复制到 `<target>\desktop`，用构建输出校验副本哈希，并写入 `<target>\desktop.json`。默认目标是 `D:\Linhome-kit`，即 [pack.ps1](../tools/portable/pack.ps1) 组装出的同一工具包根目录，因此可以把桌面应用加入便携工具包而无需第二个目录。只替换 `<target>\desktop` 和 `<target>\desktop.json`；工具包的其他文件保持不变。

| 选项 | 含义 |
|---|---|
| `-TargetDir <dir>` | 接收 `desktop\` 和 `desktop.json` 的工具包根目录。默认：`D:\Linhome-kit`。 |
| `-SourceRepo <checkout>` | 要构建的 checkout。默认：本脚本 `tools\portable` 目录的父目录。 |
| `-PwshRoot <dir>` | 存放构建时位于 `PATH` 最前面的便携 `pwsh.exe` 的目录。默认：`D:\Tools\pwsh7`；回退到 `PATH` 中的 `pwsh.exe`。 |
| `-DotnetRoot <dir>` | 存放构建时位于 `PATH` 最前面的 .NET SDK 10 `dotnet.exe` 的目录。默认：`D:\Tools\dotnet10`；回退到 `PATH` 中的 .NET 10 SDK。 |
| `-NodeExe <node.exe>` | 用于构建的 Node.js。默认：仓库引擎范围内第一个可用候选。 |
| `-SkipBuild` | 复制现有的未签名构建输出而不重新构建。用于重新暂存目录树；暂存不改变产物。 |

退出码：`0` 已构建并暂存，`1` 构建或暂存失败，`2` 命令行无效，`3` 缺少前置条件，`4` 目标与 checkout、用户目录或文件系统根冲突。

构建实际执行以下仓库命令：

```powershell
node node_modules\pnpm\bin\pnpm.cjs --filter @deepseek-ai/dsh-desktop run package:win:x64:unsigned -- --dir
```

启动入口刻意使用 checkout 的 pnpm JavaScript 文件，而不是 `PATH` 中的 `pnpm`。打包脚本以 `node <npm_execpath>` 重新启动 pnpm，而独立的 `pnpm.exe` 分发通过 `npm_execpath` 暴露自身；Node 会在第一个构建步骤之前以 `ERR_UNKNOWN_FILE_EXTENSION` 拒绝该 `.exe` 路径。通过 `node node_modules\pnpm\bin\pnpm.cjs` 运行同一命令可让 `npm_execpath` 保持为 `.cjs` 文件，因此每个嵌套 pnpm 调用都能启动。出于同样原因，脚本把已校验的 Node.js 和 PowerShell 7 目录放在 `PATH` 最前面。

## 输出布局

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

`desktop.json` 记录产品版本、应用 ID、构建与暂存时间、暂存目录树的文件数与字节大小、`Linhome.exe` 的大小与 SHA-256、checkout 的提交与分支、使用的 Node.js、PowerShell 和 pnpm 版本、构建命令、构建日志路径，以及中间产物目录。中间构建输出保留在 `apps\desktop\.desktop-build\targets\win-x64\unsigned-artifacts\` 下；每次运行的阶段证据在 `apps\desktop\.desktop-build\packaging-runs\<run>\events.jsonl` 下，脚本的构建日志为 `apps\desktop\.desktop-build\logs\pack-desktop-<timestamp>.log`。这两个目录都被 Git 忽略。

## 启动

```powershell
$env:DSH_HOME = 'D:\Linhome-kit\desktop-home'
& 'D:\Linhome-kit\desktop\Linhome.exe'
```

把 `DSH_HOME` 指向这一份副本的目录：profile、会话、凭据和桌面插件 profile 都落在那里，与 Web UI 完全一致。打包后的应用清单把产品名声明为 `Linhome`，因此 Electron 把应用名设为 `Linhome`，把默认用户数据目录推导为 `%APPDATA%\Linhome`，在该目录获取单实例锁并显示窗口。快捷键覆盖、窗口状态、缓存和日志等设备偏好保存在该目录下，与 `DSH_HOME` 相互独立。需要把设备偏好放在工具包旁边而不是 Windows 用户配置目录时，传入 `--user-data-dir=<目录>`。

未设置 `DSH_HOME` 时，应用使用 `%USERPROFILE%\.dsh`，这会把测试副本与已安装实例混在一起。首次启动会创建 home 和 `desktop` profile、显示窗口，并可能因为操作系统和杀毒软件扫描新文件而较慢。关闭窗口即停止应用；不会留下运行中的服务器。

## 未签名状态

构建刻意保持未签名且仅限本地：

- **没有 Authenticode 签名。** Windows 会把应用显示为未知发布者，首次启动时 SmartScreen 可能需要 **更多信息 → 仍要运行**。本 fork 尚未配置签名证书、时间戳服务或签名流水线。
- **没有安装器。** 产物是解包应用目录树。整体复制或移动 `desktop\`；`Linhome.exe` 需要旁边的 `resources\`。没有 NSIS 安装器、卸载项或开始菜单集成。
- **没有自动更新。** 未签名构建不带更新源和发布完成记录，只携带 shell 读取的更新渠道元数据；自动更新未配置也未测试。`upload` 命令无法发布未签名产物，因为它没有发布完成记录。
- **应用 ID 不是签名。** `com.linhome.app` 用于未来安装器向 Windows 标识该应用，并把它与另一厂商的数据区分开；它不能说明这份副本由谁构建或签名。
- **未获得分发资格。** 没有发布签名、没有等效的公证、没有更新验证，也没有可复现构建声明。仅用于本地评估和 smoke 测试。
- **仅限 Windows x64。** 仓库可以打包 macOS 和其他 Windows 架构，但本 fork 既没有相应宿主机也没有凭据来验证它们，而且 `pack-desktop.ps1` 只构建 `win-x64`。

**参考宿主机实测：** 这次成功的打包运行耗时 16.3 分钟（976 秒），产出 1,104.4 MB、7,995 个文件的目录树；`Linhome.exe` 为 235.1 MB。该次运行包含 100 秒的 Electron 下载以及首次的 primary-runtime 与 npm 依赖闭包下载。此前一次失败尝试已经完成了本次增量调用的仓库构建，在冷 checkout 上该阶段还要多花约五分钟。之后在打包产品身份修复后进行的暖缓存重建耗时 9.5 分钟（567 秒），产出的目录树大小与文件数不变。

## 故障排查

- `ERR_UNKNOWN_FILE_EXTENSION ... pnpm.exe`：构建通过独立的 `pnpm.exe` 启动；请运行 `pack-desktop.ps1`，或经 `node node_modules\pnpm\bin\pnpm.cjs` 启动 pnpm。
- `Node.js satisfying "..." was not found`：`PATH` 中的 `node` 不在引擎范围内；传入 `-NodeExe`，或把受支持的 Node.js 放到 `PATH` 最前面。
- `PowerShell 7 with Authenticode support was not found`：把官方 PowerShell 7 Windows x64 zip 解压到 `D:\Tools\pwsh7`（或其他目录）并传入 `-PwshRoot`。
- `... owns the application ID and declares "...", but this build expects "com.linhome.app"`：编辑 `apps\desktop\.env.windows`，不要从 shell 覆盖；打包加载器刻意忽略环境中的发布变量。
- 编译安装器框架时出现 `Win32Exception`：安装带 x64 工具集的 Visual Studio C++ Build Tools 和 Windows SDK。
- `CS1617: Invalid option "14.0" for /langversion`：当前 .NET SDK 低于 10；安装 .NET 10 SDK 并传入 `-DotnetRoot`。
- 应用在一秒内以退出码 0 退出且没有窗口：另一个副本已经持有 `%APPDATA%\Linhome` 下的单实例锁，关闭它后重试。若确认没有其他副本仍反复退出，用 `--user-data-dir=<临时目录>` 启动一次以排除用户数据目录不可写，并查看 `%APPDATA%\Linhome\logs` 下的 Electron 崩溃报告。
- 构建失败会留下证据：重试前先读 `apps\desktop\.desktop-build\logs\pack-desktop-<timestamp>.log` 末尾和失败运行的 `events.jsonl`。host bundle 等长阶段在完成前不打印任何内容，因此日志安静并不代表构建挂起。
- 仅为调整暂存通常不需要重跑完整构建；传 `-SkipBuild` 以重新暂存现有产物。
