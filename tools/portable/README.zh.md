# 便携版 Linhome

[English](README.md) | 中文

便携启动器是 Linhome 的便携 home 层：一个可以整体复制到别处运行的目录，无需安装 Linhome，不写入 `%APPDATA%` 或注册表，并把全部 DeepSeek Harness 用户数据放在自己的 `home\` 中。[pack.ps1](pack.ps1) 把这一层扩展为自包含工具包：它同时携带应用 checkout 和自己的 Node.js 运行时，因此复制后的工具包既不需要 `LINHOME_REPO_ROOT`，也不需要系统 Node.js。启动器只启动 Web UI；Electron 桌面应用是另一层可选项，由 [pack-desktop.ps1](pack-desktop.ps1) 构建到同一工具包根目录，详见[桌面应用指南](../../docs/DESKTOP.zh.md)。

## 目录布局

普通 checkout 本身就是便携根目录。在仓库内运行启动器时，checkout 就是便携根目录，因此 `home\`、`notes\` 和 `launcher.log` 出现在 `tools\` 旁边。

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

由 `pack.ps1` 组装的自包含工具包另外包含应用与运行时：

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

`home\`、`notes\` 和 `launcher.log` 在首次实际启动时创建；它们已被 git 忽略，不能提交。复制整个目录即可把安装及其数据一起迁移。

## 自包含工具包

`pack.ps1` 组装一个可从任意位置启动、无需环境变量、也无需安装 Node.js 的目录：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack.ps1
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack.ps1 -TargetDir E:\Linhome-kit -IncludeHome
```

默认目标是 `D:\Linhome-kit`。`-TargetDir` 选择另一个空目录；目标非空时需要 `-Force`。`-IncludeHome` 复制 checkout 的 `home\`，而不是从空 home 开始。`-SourceRepo` 打包另一个 checkout，`-SkipRepoNodeModulesCopy` 跳过一次性的大拷贝且不改变组装结果。`-Help` 打印选项和退出码。

checkout 副本使用 `robocopy /E /XJ`，排除 `.git`、`snapshots`、`tools\tests`、`*.log`，以及 checkout 自己的 `home\` 和 `notes\`；构建产物会被包含。`/XJ` 还会丢弃 `node_modules` 内 pnpm 的 junction 链接，这些链接在目录移动后会指向源 checkout。因此工具包会把 `app\node_modules` 替换为仓库无软链接的生产依赖闭包：`pnpm deploy --filter dsh-python-runtime-closure --prod --config.node-linker=hoisted ...`，即 Python 运行时 wheel 打包的同一份闭包。闭包把全部运行时包（包括随附的 Web profile 插件与 Web 前端）作为真实目录保存，不含任何重解析点。组装需要 `pnpm`，以及完整的 pnpm store 或网络访问；之后任何步骤都不再需要网络。

`runtime\node.exe` 从仓库使用的 Node.js 复制，发现顺序为 `LINHOME_NODE`、`%USERPROFILE%\.dsh\dsh-runtimes\` 下的 `node.exe`，然后是 `PATH` 中的 `node.exe`。`pack.ps1` 会运行一次复制后的二进制、记录其版本，并且仅当二进制无法单独启动时才复制源目录中的 DLL。

`kit.json` 记录格式版本、产品版本、源仓库、提交、分支与脏标记、捆绑的 Node 版本与来源、依赖闭包的来源与大小，以及组装时间。`README-KIT.txt` 为不打开 JSON 的读者列出启动命令与布局。组装一个已构建的 checkout 会得到约 1.2 GB 的工具包。

## 可选的桌面应用

`pack-desktop.ps1` 构建未签名的 Windows x64 Electron 桌面应用，并把它暂存到 `<target>\desktop`、把记录写入 `<target>\desktop.json`；工具包的 `app\`、`runtime\`、`home\` 和启动器保持不变。两个脚本默认都使用 `D:\Linhome-kit`，因此同一个工具包根目录可以同时承载 web 层和桌面层：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack-desktop.ps1
```

桌面构建有自己的工具链和网络前置条件，需要 checkout 而不是已组装的工具包，并生成未签名的本地测试构建，不含安装器或自动更新。[桌面应用指南](../../docs/DESKTOP.zh.md)负责其前置条件、选项、输出布局与限制。

## 前置条件

- Windows PowerShell 5.1 或更高版本。包装脚本以 `-NoProfile` 运行系统自带的 `powershell.exe`。
- Node.js 运行时：工具包自带 `runtime\node.exe`，无需安装 Node.js；普通 checkout 使用第一个存在的候选：`LINHOME_NODE`、`<portable>\runtime\node.exe`、`%USERPROFILE%\.dsh\dsh-runtimes\` 下的 `node.exe`，然后是 `PATH` 中的 `node.exe`。当前仓库要求 Node `^24.22.3 || >=26.13.1`；其他版本也许可以启动，但不受支持。
- 准备好的 Linhome checkout：当 `<portable>\app` 是 checkout 时启动器使用它；否则依次使用 `LINHOME_REPO_ROOT`、便携根目录（当其本身是 checkout 时）、启动器最近的祖先 checkout。checkout 通过根 `package.json` 的 `@deepseek-ai/dsh-root` 名称和 `apps\cli\package.json` 的 `@deepseek-ai/dsh` 名称识别。
- 仅组装时需要：`pnpm`（`package.json` 声明的包管理器）以及已构建的 CLI 入口 `apps\cli\lib\bin.js`。新 checkout 先执行一次 `pnpm install` 和 `pnpm run build:artifacts`。

## 启动

从便携根目录运行包装脚本，或在任意目录中按路径调用。当前目录不影响路径解析：启动器从自身位置解析所有路径。复制后的工具包以同样的方式启动。

```bat
tools\portable\launcher.cmd
tools\portable\launcher.cmd -Port 63652 -NoOpen
```

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\launcher.ps1 -DryRun
```

`-Port` 固定回环端口；默认的 `0` 让操作系统选择空闲端口。`-NoOpen` 阻止打开浏览器窗口。启动器为服务器强制设置 `DSH_HOME=<portable>\home` 和 `DSH_PROFILE_DIR=<portable>\home\profiles\web`，只监听 `127.0.0.1`，并打印要打开的 token URL。服务器输出与启动器自身日志一起追加到 `launcher.log`。`-DryRun` 打印解析后的计划，校验 Node、CLI 入口和端口，不写任何文件。

退出码：`0` 正常停止（`-DryRun`：实际运行会启动），`1` 启动器或服务器失败，`2` 命令行无效，`3` 请求的端口已被占用，`4` 缺少前置条件（如 Node、应用目录或 CLI 入口）。

环境变量覆盖：`LINHOME_PORTABLE_ROOT` 可移动便携根目录，适用于只移动启动器文件的情况；`LINHOME_REPO_ROOT` 指定应用 checkout；`LINHOME_NODE` 指定 `node.exe`。自包含工具包不需要其中任何一个。

## 尚未便携的部分

- Electron 桌面应用不由便携启动器启动。`pack-desktop.ps1` 把它构建并暂存到 `desktop\`，启动它是单独的操作；这里只启动 Web UI。
- 工具包仅限 Windows x64：启动器是 Windows PowerShell，`runtime\node.exe` 是 Windows 可执行文件。
- 模型访问不可便携：每个副本都需要在 `home\.credentials.yaml` 或环境中配置 DeepSeek API key，并且需要网络。模型权重从不属于 Linhome。
- 共享 agent 配置仍在工具目录之外解析：`DSH_AGENTS_HOME`（默认 `~\.agents`）下的用户级指令与技能，以及宿主机 shell 环境。`home\` 和 `notes\` 不包含它们。
- 应用依赖闭包在打包机器上用 `pnpm deploy` 组装；重建它需要 pnpm，以及网络访问或完整的 pnpm store。
- 系统路径仍是宿主机依赖：临时目录由操作系统使用，启动器和打包脚本在探测 Node.js 时会读取操作系统用户目录。

## 校验与恢复演练

1. 把便携目录复制到新位置。保留 `home\` 缺失以模拟全新副本，或连同 `home\` 一起复制以迁移数据。
2. 运行 `launcher.cmd -DryRun`，确认 `DSH_HOME`、`launcher.log`、CLI 入口和空闲端口都解析到复制后的目录内。
3. 运行 `launcher.cmd -NoOpen -Port <空闲端口>`，打开打印的 token URL，确认 Web UI 加载并可创建新会话。
4. 用 Ctrl+C 或关闭窗口停止启动器。确认端口已关闭；不得留下运行中的服务器。
5. 恢复副本时，先停止它，用之前的 `home\` 替换其 `home\`，然后重做第 2、3 步。要获取 `home\` 的校验快照，使用 [Linhome 恢复工具](../../docs/RECOVERY.zh.md)（`tools\linhome-backup.ps1` 和 `tools\linhome-restore.ps1`）。
6. 从仓库运行自动化测试；它会自行组装工具包、复制工具包、从副本启动、检查 HTTP 拦截与 token 页面、比较活动 home 标记，并完成清理。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-LinhomeKit.ps1
```

工具包测试用 `pack.ps1` 在临时目录组装工具包，校验布局和 `kit.json`，证明工具包不含重解析点，把工具包复制到第二个目录，并从副本运行 `launcher.cmd`，启动期限为 90 秒。它验证：启动器在副本内解析 `app\`、`runtime\node.exe` 和 `home\`，且不需要 `LINHOME_REPO_ROOT` 或 `LINHOME_NODE`；`GET /` 以鉴权拦截响应，打印的 token URL 返回 HTML 页面；副本的 `home\` 收到 web profile；活动的 `%USERPROFILE%\.dsh` 标记没有新增写入。测试最多等待启动 90 秒，报告每一项检查，并在结束后停止整个进程树、删除临时目录树。

[Test-LinhomePortable.ps1](../tests/Test-LinhomePortable.ps1) 单独覆盖普通 checkout 的启动器。工具包测试接受 `-SkipRepoNodeModulesCopy` 以缩短打包步骤、`-KeepTemps` 以保留组装好的工具包、`-StartupTimeoutSeconds` 以调整测量用的就绪期限。

## 故障排查

- `ERROR: node.exe not found`：安装 Node，用 `LINHOME_NODE` 指向 `node.exe`，或把运行时放到 `<portable>\runtime\node.exe`。
- `ERROR: port <n> is already in use`：改用其他 `-Port`、省略 `-Port` 让操作系统选择，或停止占用端口的进程。
- `ERROR: no CLI entry found`：在 checkout 中执行 `pnpm install` 和 `pnpm run build:artifacts`，或把 `LINHOME_REPO_ROOT` 指向准备好的 checkout。
- `ERROR: no Linhome application found`：恢复工具包中的 `app\`，从 checkout 运行启动器，或设置 `LINHOME_REPO_ROOT`。
- `pack.ps1` 在 `pnpm deploy` 处失败：安装声明的 pnpm 版本，确认 checkout 已构建（`apps\cli\lib\bin.js` 存在），并允许 deploy 访问 pnpm store 或网络。
- 复制工具包后的第一次启动可能比再次启动慢，因为操作系统和杀毒软件要扫描新文件；之后的启动会复用文件缓存。
- 服务器启动失败时，`launcher.log` 包含子进程输出；先看该文件末尾。
