# 便携版 Linhome

[English](README.md) | 中文

便携启动器是 Linhome 的第一层便携 home：一个可以整体复制到别处运行的目录，无需安装 Linhome，不写入 `%APPDATA%` 或注册表，并把全部 DeepSeek Harness 用户数据放在自己的 `home\` 中。它从既有 checkout 启动 Linhome 的 Web UI，暂不打包 Electron 桌面应用。

## 目录布局

便携根目录是符合下列布局的任意目录。在仓库内运行启动器时，checkout 就是便携根目录，因此 `home\`、`notes\` 和 `launcher.log` 出现在 `tools\` 旁边。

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

`home\`、`notes\` 和 `launcher.log` 在首次实际启动时创建；它们已被 git 忽略，不能提交。复制整个目录即可把安装及其数据一起迁移。

## 前置条件

- Windows PowerShell 5.1 或更高版本。包装脚本以 `-NoProfile` 运行系统自带的 `powershell.exe`。
- Node.js。启动器使用第一个存在的候选：`LINHOME_NODE`、`<portable>\runtime\node.exe`、`%USERPROFILE%\.dsh\dsh-runtimes\` 下的 `node.exe`，然后是 `PATH` 中的 `node.exe`。当前仓库要求 Node `^24.22.3 || >=26.13.1`；其他版本也许可以启动，但不受支持。
- 用于启动的 Linhome checkout。若设置了 `LINHOME_REPO_ROOT`，启动器使用它；否则使用便携根目录（当其本身是 checkout 时）；再否则使用启动器最近的祖先 checkout。checkout 通过根 `package.json` 的 `@deepseek-ai/dsh-root` 名称和 `apps\cli\package.json` 的 `@deepseek-ai/dsh` 名称识别。

应用代码尚未打包。准备好的 checkout 需要已构建的 CLI 入口 `apps\cli\lib\bin.js`，或源代码入口 `apps\cli\src\bin.ts` 加 `node_modules\tsx`。新 checkout 只需执行一次 `pnpm install` 和 `pnpm run build:artifacts`；启动器优先使用已构建入口，缺失时通过 tsx 回退到源代码入口。

## 启动

从便携根目录运行包装脚本，或在任意目录中按路径调用。当前目录不影响路径解析：启动器从自身位置解析所有路径。

```bat
tools\portable\launcher.cmd
tools\portable\launcher.cmd -Port 63652 -NoOpen
```

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\launcher.ps1 -DryRun
```

`-Port` 固定回环端口；默认的 `0` 让操作系统选择空闲端口。`-NoOpen` 阻止打开浏览器窗口。启动器为服务器强制设置 `DSH_HOME=<portable>\home` 和 `DSH_PROFILE_DIR=<portable>\home\profiles\web`，只监听 `127.0.0.1`，并打印要打开的 token URL。服务器输出与启动器自身日志一起追加到 `launcher.log`。`-DryRun` 打印解析后的计划，校验 Node、CLI 入口和端口，不写任何文件。

退出码：`0` 正常停止（`-DryRun`：实际运行会启动），`1` 启动器或服务器失败，`2` 命令行无效，`3` 请求的端口已被占用，`4` 缺少前置条件（如 Node 或 checkout）。

环境变量覆盖：`LINHOME_PORTABLE_ROOT` 可移动便携根目录，适用于只移动启动器文件的情况；`LINHOME_REPO_ROOT` 指定 checkout；`LINHOME_NODE` 指定 `node.exe`。按文档布局使用时都无需设置。

## 尚未便携的部分

- Electron 桌面应用仍单独安装和打包。这里只启动 Web UI。
- Node 只被探测，未被打包。支持 `runtime\node.exe`，但还没有随包提供。
- 应用代码仍是带 `node_modules\` 和/或构建产物的既有 checkout。带运行时的独立应用包是下一步的便携化工作。
- 模型访问不可便携：每个副本都需要在 `home\.credentials.yaml` 或环境中配置 DeepSeek API key，并且需要网络。模型权重从不属于 Linhome。
- 共享 agent 配置仍在工具目录之外解析：`DSH_AGENTS_HOME`（默认 `~\.agents`）下的用户级指令与技能，以及宿主机 shell 环境。`home\` 和 `notes\` 不包含它们。
- 系统路径仍是宿主机依赖：为探测 Node 会读取操作系统用户目录，临时目录由操作系统使用。

## 校验与恢复演练

1. 把便携目录复制到新位置。保留 `home\` 缺失以模拟全新副本，或连同 `home\` 一起复制以迁移数据。
2. 运行 `launcher.cmd -DryRun`，确认 `DSH_HOME`、`launcher.log`、CLI 入口和空闲端口都解析到复制后的目录内。
3. 运行 `launcher.cmd -NoOpen -Port <空闲端口>`，打开打印的 token URL，确认 Web UI 加载并可创建新会话。
4. 用 Ctrl+C 或关闭窗口停止启动器。确认端口已关闭；不得留下运行中的服务器。
5. 恢复副本时，先停止它，用之前的 `home\` 替换其 `home\`，然后重做第 2、3 步。要获取 `home\` 的校验快照，使用 [Linhome 恢复工具](../../docs/RECOVERY.zh.md)（`tools\linhome-backup.ps1` 和 `tools\linhome-restore.ps1`）。
6. 从仓库运行自动化测试；它会自行完成复制、dry run、实际启动、HTTP 检查、活动 home 检查与清理。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-LinhomePortable.ps1
```

测试把 `launcher.ps1` 和 `launcher.cmd` 复制到临时 `Linhome\tools\portable` 工具包，把 `LINHOME_REPO_ROOT` 指向本 checkout，并验证：替代 `home\` 收到 web profile；`http://127.0.0.1:<port>/` 以鉴权拦截响应，且 token URL 返回页面；活动的 `%USERPROFILE%\.dsh` home 没有新增 profile 文件或标记文件。测试最多等待启动 60 秒，报告每一项检查，并在结束后停止整个进程树、删除临时目录树。

## 故障排查

- `ERROR: node.exe not found`：安装 Node，用 `LINHOME_NODE` 指向 `node.exe`，或把运行时放到 `<portable>\runtime\node.exe`。
- `ERROR: port <n> is already in use`：改用其他 `-Port`、省略 `-Port` 让操作系统选择，或停止占用端口的进程。
- `ERROR: no CLI entry found`：在 checkout 中执行 `pnpm install` 和 `pnpm run build:artifacts`，或把 `LINHOME_REPO_ROOT` 指向准备好的 checkout。
- 服务器启动失败时，`launcher.log` 包含子进程输出；先看该文件末尾。
