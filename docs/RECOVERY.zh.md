# 恢复与回滚

[English](RECOVERY.md) | 中文

Linhome 的恢复工具会在风险操作前创建一个经过校验的还原点，并在失败后把它恢复回来。[tools/linhome-backup.ps1](../tools/linhome-backup.ps1) 与 [tools/linhome-restore.ps1](../tools/linhome-restore.ps1) 是 Windows PowerShell 5.1 脚本，只使用内置 cmdlet；[tools/tests/Test-LinhomeRecovery.ps1](../tools/tests/Test-LinhomeRecovery.ps1) 对它们做端到端测试。在运行中的安装内部驱动这套工具的对话是[恢复对话](RECOVERY-CHAT.zh.md)。

源 home 默认是设置后的 `$env:DSH_HOME`，否则是 `<repository>\home`。快照存储默认是 `<repository>\snapshots\linhome-recovery`；它是被 git 忽略的子目录，因为仓库自带的 `snapshots\` 树本身存放受版本控制的回放 fixtures。

## 快照布局

```
<SnapshotsDir>/
  serie.json               last-known-good marker and snapshot chain
  <snapshotId>/
    manifest.json          source path, counts, per-file SHA256 and metadata
    manifest.sha256        SHA256 of the manifest bytes
    home/                  plain copy of the source tree
```

快照是普通目录而不是归档：无需额外工具即可检查或重新计算任意文件。备份会为每个文件记录一个 SHA256，并为整个清单记录一个 SHA256；恢复在触碰目标之前，会拒绝缺失文件、意外多出的文件、大小变化或哈希变化。

`serie.json` 记录有序的快照链与 `lastKnownGood`。备份成功会把 `lastKnownGood` 指向新快照；恢复成功会把它指回被恢复的快照。恢复还会为交换前的目标状态自动创建 `pre-restore` 快照。

## 创建还原点

在上下文压缩、会话或配置迁移、配置或设置编辑，以及其他失败后需要把 home 目录放回去的操作之前，先创建快照。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-backup.ps1 `
  -Label pre-compaction
```

标签要写明操作，例如 `pre-compaction`、`pre-migration` 或 `pre-profile-edit`。当调用方需要确定的 id 时传入 `-SnapshotId`；否则 id 为 `<UTC timestamp>-<label slug>`。传入 `-DryRun` 可以只打印计划中的快照路径、文件数、字节数和轮转结果，不写任何内容。

请在 DSH 空闲时运行备份。脚本一边遍历一边复制并重新计算哈希，因此它不会对运行中的进程做数据库一致快照；并发写入的文件可能让备份失败，或捕获到撕裂状态。

备份拒绝覆盖已存在的快照 id。它会校验每个复制出的文件，原子地写入清单，然后才更新 `serie.json`；复制失败时会删除自己未完成的快照目录。

## 恢复

先停止 DSH，然后列出可用快照。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-restore.ps1 -List
```

不传 `-SnapshotId` 时，恢复使用 `serie.json` 的 `lastKnownGood`。破坏性恢复前先预览计划。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-restore.ps1 `
  -SnapshotId pre-compaction-20261210-091500-000 `
  -Target D:\Projects\Linhome\home -WhatIf
```

无人值守时用 `-Force` 执行恢复；省略 `-Force` 则交互确认。`-Target` 默认取清单记录的 `sourcePath`；演练或恢复到其他目录时显式传入。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-restore.ps1 `
  -SnapshotId pre-compaction-20261210-091500-000 `
  -Target D:\Projects\Linhome\home -Force
```

恢复按以下顺序进行：校验清单哈希与快照中的每个文件，把快照展开到目标所在卷上的暂存目录，重新计算暂存副本的哈希，为当前目标创建 `pre-restore` 快照，把当前目标改名移到一旁，把暂存副本移到目标位置，校验目标处的每个文件，最后才删除旧副本。交换前任何校验失败，目标都保持不变；交换后的校验失败，则恢复旧目标。只有恢复后的目标通过完整校验，命令才以 0 退出。

退出码对自动化稳定：`0` 成功，`1` 运行时或存储失败，`2` 输入无效或路径不安全，`3` 校验失败，`4` 被安全规则拒绝，例如快照 id 已存在或快照未知。

以下安全规则会拒绝恢复：目标是卷根目录、位于快照存储内部、包含快照存储、是重解析点，或暂存目录已存在、位于目标内部、位于其他卷。

## 轮转

`-Keep N` 最多保留 `N` 个快照：正在创建的快照始终保留，每个 `pre-restore` 快照始终保留，`lastKnownGood` 永不删除。轮转只删除快照存储下 id 合法且校验通过的快照目录。默认值 `0` 表示保留全部快照。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-backup.ps1 `
  -Label pre-compaction -Keep 10
```

`pre-restore` 快照故意不计入轮转数量，会一直累积，直到手工删除。确认 `-List` 中的 id 后，删除指定快照目录即可回收空间；不要删除 `serie.json` 或 `lastKnownGood`。

## 压缩前保护

Linhome 在每次**手动**上下文压缩之前都会创建一个经过校验的还原点。`compaction-basic` 提供方在压缩事务写入第一个事件之前运行备份脚本，因此备份失败会中止这次尝试：不会追加任何 `compaction/*` 事件，会话历史保持不变，发起请求的命令、工具或面板会收到失败结果。

保护覆盖所有手动入口：`/compact`、`compact_now` 与 `compact_checkpoint` 工具，以及 Compaction 面板的压缩与检查点操作。自动压力压缩与上下文溢出压缩是安全网而不是手动请求，因此不创建快照。请保持自动压缩关闭（随附预设就是这样），并把手动检查点作为质量路径。

保护配置在 agent 预设里的 `compaction-basic` 行上：

```yaml
- id: compaction-basic
  name: '@deepseek-ai/dsh-compaction-basic'
  config:
    restorePoint:
      enabled: true
      keep: 5
```

挂载 `compaction-basic` 的随附预设只在 Windows 上启用它（`enabled: !!js process.platform === 'win32'`），并保留五份快照。省略的字段默认是 `label: pre-compaction`、`keep: 0`（保留每一份快照）、`timeoutMs: 300000` 与 `powershell.exe`。脚本按安装目录旁的 `tools\linhome-backup.ps1` 查找；`snapshotsDir` 默认是 `<installation>\snapshots\linhome-recovery`，`sourceHome` 默认是运行中的 Harness home（先 `$DSH_HOME`，再 `~/.dsh`）。安装布局不同时（例如打包后的桌面构建），请显式设置 `backupScript`、`snapshotsDir` 或 `sourceHome`。打包构建必须把 `tools\linhome-backup.ps1` 放进安装目录，并把 `snapshotsDir` 指向可写目录；脚本缺失或存储不可写时，手动压缩会按设计被中止。

`/compact` 在 agent 空闲时运行，而工具与面板在活动回合内调用；保护仍然在事务之前运行脚本，脚本自身的一致性限制同样适用（见[威胁模型](#threat-model)）。一个保护进程只串行化自己的备份，它不是跨进程锁。

紧急停用时，在 DSH 宿主进程的环境中设置 `LINHOME_DISABLE_RESTORE_POINT=1` 并重启它。保护会记录自己已被停用，手动压缩随即在没有快照的情况下继续。永久停用则在活动预设（随附预设或 profile 中固定的副本）的 `compaction-basic` 行上设置 `restorePoint.enabled: false`；在没有 `powershell.exe` 的平台上，保持关闭或把 `powershell` 指向兼容的可执行程序。停用保护不会停用压缩本身。

验证保护：触发一次手动压缩，然后列出快照存储，确认出现带预期源路径的 `pre-compaction` 快照：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-restore.ps1 -List
```

`packages/compaction/compaction-basic/tests/restore-point.spec.ts` 覆盖该保护：备份失败会中止 `/compact` 与直接的 `compactRegion` 请求，且不追加压缩事件；自动策略不受该保护影响。

<a id="threat-model"></a>

## 威胁模型

已覆盖的失败：

- 源 home 下文件的意外删除、覆盖或截断，包括会话文件、设置与配置。
- 迁移或配置编辑事后被发现是错误的。
- 上下文压缩或其他工具造成的、限于 home 内文件的副作用。
- 快照创建后其文件或清单损坏：清单哈希与逐文件哈希会在暂存前发现变化。
- 恢复到一半失败：目标要么保持不变，要么自动回滚到之前的副本。
- 备份失败：未完成的快照被删除，`serie.json` 不会前进，因此 `lastKnownGood` 绝不会指向不完整的副本。

未覆盖：

- 磁盘或卷故障、文件系统损坏，以及能写快照存储的恶意软件或勒索软件。默认情况下快照与源在同一个卷且为明文，因此不可替代的数据应另存离线或异卷副本。
- 运行中 DSH 进程的写入一致性视图。SQLite WAL 状态、进行中的会话写入与内存状态不在文件系统快照范围内；风险操作或恢复前请停止 DSH。
- DPAPI 与凭据可移植性。脚本从不调用 DPAPI，按字节原样复制；配置文件中加密的凭据只对同一 Windows 用户与同一台机器有意义，换账号或换主机恢复后可能无法读取。
- 源 home 之外的文件，包括模型权重、依赖缓存，以及 `node_modules` 或源路径不包含的其他目录。
- 重解析点、junction 与符号链接。它们会被跳过并记录在清单中；恢复不会重建它们。
- NTFS 访问控制列表、备用数据流、创建时间、硬链接，以及稀疏或压缩属性。只捕获并校验文件内容与最后写入时间。
- 被占用的文件。无法读取的文件会让备份中止，而不是生成部分快照；请关闭持有句柄的应用。
- 磁盘空间耗尽。恢复除目标外还需要暂存副本与 `pre-restore` 快照的空间；备份需要容纳 home 的完整第二份副本。
- 机密保护。快照是会话历史、附件以及 home 中任何凭据的明文副本。请限制快照目录的 ACL，避免放在共享存储上，并依赖默认的 gitignore 而不是提交它。
- 能同时改写快照数据、清单与哈希文件的攻击者。哈希能发现意外损坏与意外篡改，它们不是签名，不能认证快照来源。
- 运行中应用的自动恢复。工具位于文件系统层；恢复后必须重启 DSH。
- 针对同一存储的并发备份与恢复。没有跨进程锁，请一次只运行一个。
- 非 Windows 主机。脚本面向 Windows PowerShell 5.1 以及 Windows 的路径与重命名语义。

## 测试恢复

在仓库根目录运行自包含的测试套件。它在操作系统临时目录下创建一次性 home，从不读写 `%USERPROFILE%\.dsh`，并在退出时删除自己的目录树。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-LinhomeRecovery.ps1
```

套件覆盖：包含嵌套目录、伪造会话文件、隐藏文件、Unicode 路径、空目录与零字节文件的 home；备份清单与哈希完整性；拒绝覆盖；`-DryRun`；生成 id 与 `$env:DSH_HOME`；破坏与删除后的恢复；自动 `pre-restore` 快照；被篡改文件与清单的拒绝；`-WhatIf`；`-List`；未知快照拒绝；`-Keep` 轮转；源缺失；以及不安全目标。通过的运行以 `Checks: 88; failures: 0` 和 `ALL RECOVERY TESTS PASSED` 结束，并退出 0。

手工演练请使用 home 的一次性副本而不是线上目录：创建一个含若干嵌套文件的目录，用测试标签和快照 id 备份，修改并删除文件，先用 `-WhatIf` 再用 `-Force` 恢复，并用 `Get-FileHash` 比对哈希。删除临时目录树之前，确认 `-List` 中出现 `pre-restore` 快照。
