# 恢复对话

[English](RECOVERY-CHAT.md) | 中文

`recovery` Agent 预设是 Linhome 用来自我修复的对话。它和 `standard`、`minimal` 一样是随发行版交付的 Web 预设，在每个 Web profile 中可选，且永远不是默认项。它只挂载宿主服务属于基础 bundle 的行，因此可选插件缺失、被禁用或损坏都不会阻止它启动。它驱动的快照工具参见[恢复与回滚](RECOVERY.zh.md)。

## 它挂载什么

| 行 | 提供 | 为什么保留 |
|---|---|---|
| `persona` | 恢复操作说明：定位安装、改动前创建快照、只在宿主停止后还原 | 对话需要自己的职责说明，而不依赖 skill 或指令文件 |
| Windows 上的 `tool-pwsh`，其他平台的 `tool-bash` | 一个用于脚本、日志与包命令的 shell | 运行 `tools\linhome-backup.ps1` 与 `tools\linhome-restore.ps1` 的唯一途径 |
| `tool-fs` | `read`、`read_image`、`write`、`edit` 与 `apply_patch` | 不必绕经 shell 即可检查和修复 home 与 profile 文件 |
| `tool-jobs` | `job_output`、`job_list` 与 `job_kill` | 备份与长时间列举不能阻塞对话 |

会话的工作目录来自宿主层：基础 bundle 挂载 `@deepseek-ai/dsh-working-directory`，shell 与文件工具通过它解析任务的工作区。预设无法拥有该服务，因此恢复对话没有自己的工作目录行；工作区在创建任务时选择。

该预设刻意不再声明其他内容。压缩、skill、记忆、子代理与 Team 模式、workflow、goal、schedule、todo、web 搜索与抓取、MCP、Office 与文档工具、插件管理、plan 模式以及时间上下文都不在其中。对话中有两个可见后果：它不能委派子代理或读取 skill；由于没有挂载压缩提供方，很长的排查可能触达模型上下文上限，此时应新建一个恢复任务。

## 何时使用

- 正常模式不可用或不安全：`standard`、PTC、Creator 或 Minimal 无法启动，或其组装已损坏。
- home 刚被还原、重置或只写入了一部分，需要有人校验并完成修复。
- 已安装的插件或 profile 补丁在清空、移动或升级后不再可解析。
- 你希望对话的工具集不依赖任何可选插件。

## 启动它

### 正在运行的 Web 安装

1. 打开 Linhome 的 Web UI 并新建一个任务。
2. 打开预设选择器并选择 **Recovery chat**，或在设置的 Agent 预设中把它设为新任务默认项。它出现在名录的自定义组中，因为该预设发布自己的显示文案，而不是客户端的 locale 条目。
3. 描述问题，例如启动器报错、最后一次改动，或应当还原的快照。

选择器在第一条消息之前生效。已经开始的会话保留它创建时使用的预设。

### 无法启动的 profile

如果 Web profile 本身启动失败——profile 的 `cordis.patch.yml` 无法解析、某个插件包已不存在，或某个 bundle 损坏——任何预设都无法在其中运行，因为预设只在宿主层加载之后才组装。此时改为从随发行版交付的 Web 模板启动一份干净副本，再在其中运行恢复对话。

在源码检出目录中：

```sh
pnpm dsh rescue --from-default-profile web
```

在复制出的 kit 中，用 kit 自带的 Node 指向 CLI 入口和它自己的 home：

```powershell
$env:DSH_HOME = '<kit>\home'
& '<kit>\runtime\node.exe' '<kit>\app\apps\cli\lib\bin.js' rescue --from-default-profile web
```

`rescue` profile 是单独的 `$DSH_HOME/profiles/rescue`；重置它不会改动 `web` profile。打开命令打印的 URL，选择 Recovery chat，再从那里修复 home。损坏的 home 级 `$DSH_HOME/cordis.patch.yml` 优先于每个 profile 的 bundle，因此 rescue 启动也会继承它；如果失败的是这一层，请先把该文件移开，或在终端中修复后再启动。

### 单次启动的默认项

[tools/portable/recovery.patch.yml](../tools/portable/recovery.patch.yml) 是一个 `--patch` 叠加层，为接收它的进程把新任务默认项设为 `recovery`。此前在设置中保存的默认项优先于该叠加层，因此叠加层不生效时应修改已保存的默认项。在复制出的 kit 中，同一文件随应用副本位于 `<kit>\app\tools\portable\recovery.patch.yml`。

```sh
pnpm dsh rescue --from-default-profile web --patch tools/portable/recovery.patch.yml
```

## 它能修复什么

- 读取启动器日志、profile 补丁、设置文档与会话文件，找出损坏点。
- 在改动前创建经过校验的快照：`tools\linhome-backup.ps1 -Label <operation>`。
- 列出、校验并还原快照：`tools\linhome-restore.ps1 -List`、`-WhatIf`，然后在宿主停止后执行还原。
- 通过编辑文件、用 `dsh plugin` 命令重装包，或删除不再可解析的行，来修复 profile 补丁或插件清单。
- 校验结果：`--dump-config`、启动器的 `-DryRun`，以及浏览器中的一个新任务。

## 限制与阻塞

- **需要健康的宿主层。** 该预设由 `@deepseek-ai/dsh-web-app` 声明，只能在带预设注册表的运行中 Web 宿主内组装。完全无法组装的 profile、缺失的 bundle 包或无法解析的 YAML 层会在任何预设存在之前就阻断 UI；此时先从随发行版模板重置 profile，或在终端中先修复 YAML。
- **需要模型。** 该对话是 agent 对话：它需要可访问的 provider、有效的 API key 或凭据，以及托管模型的网络访问。缺少这些时只有恢复脚本与 CLI 可用。
- **对话不能重启自己的服务器。** 还原要求宿主进程已停止，因此对话负责准备并校验准确命令，由本人在单独的终端执行还原，然后重新启动 Linhome。
- **脚本是 Windows PowerShell 5.1 工具。** 在其他平台上对话仍可修复文件并运行本地命令，但 `tools\linhome-backup.ps1` 与 `tools\linhome-restore.ps1` 无法运行。
- **没有压缩。** 很长的恢复任务可能触达模型上下文上限；应新建任务，而不是依赖自动历史压缩。
- **快照与凭据都是明文。** 快照复制整个 home，而 home 可能保存 API key；不要把秘密粘贴进对话，并让快照存储远离共享存储。
- **用户覆盖优先。** Web 预设编辑器可能替换随发行版交付的 `preset-recovery` 子插件列表；被覆盖后的恢复预设不再是随发行版交付的兜底，应删除该覆盖，或使用干净的 profile 取回它。
- **不是默认项。** 该预设既不改变标准预设，也不改变部署默认项；选择它是有意为之。

## 校验兜底

bundle 测试固定声明的行集合、平台门控、persona 说明以及「不是默认项」规则。完整 Web 组装测试断言名录包含该预设。

```sh
pnpm exec vitest run packages/bundle/web-app/tests/recovery-preset.spec.ts
pnpm exec vitest run --config vitest.e2e.config.ts apps/cli/tests/web-agent-presets.e2e.ts
```
