# 三个房间

[English](THREE-ROOMS.md) | 中文

三个房间是三个独立的空间、三个独立的入口：**home** 是这条线，**clinic** 是这条线接受修复的地方，**workshop** 是允许试验出错的地方。每个房间拥有独立的 DeepSeek Harness home、profile 目录、agents 根目录、工作区、回环端口和 PID 文件；`tools/rooms/` 下的工具创建和操作这些房间，不修改应用本身。[恢复与回滚](RECOVERY.zh.md) 负责快照格式与恢复校验器；本页负责这些工具运行的空间。脚本为 Windows PowerShell 5.1，只使用内置 cmdlet。

需要三个房间，是因为一个 home 无法同时扮演三个角色：保存 journal 与记忆的地方、修复它的地方、运行未经验证改动的地方。把它们分开意味着：坏掉的试验品被删除而不是被修复；一次修复可以读取一切，但只能通过显式路径写入；这条线的 home 永远不会成为 workshop。

## 布局

房间基座是一个目录；所有房间互为兄弟，位于 `<base>\rooms` 下。默认基座就是本仓库，因此生成内容落在 `tools/` 旁边的 `rooms/` 中，并被 Git 忽略；`-Root` 可选择另一个基座，适用于移动硬盘或专用数据盘。

```text
<base>\
  rooms\
    home\
      home\                 DSH_HOME: sessions, profiles, journal, memory
      anchors\              durable identity and state notes (home room only)
      work\                 session workspace
      agents\               empty DSH_AGENTS_HOME for this room
      run\                  server.log, room.log, room.pid.json, start.lock
      room.json             validated room marker: room, paths, port, policy
    clinic\
      home\                 isolated DSH_HOME; never a copy of the live home
      work\                 repair workspace; holds the snapshot store
      work\snapshots\       explicit-path snapshot store used by Repair-Home.ps1
      agents\  run\  room.json
    workshop\
      home\                 disposable DSH_HOME; no journal, anchors, or credentials
      work\                 lab workspace; put bench homes and results here
      agents\  run\  room.json
```

标记文件是其他每个脚本在触碰房间之前校验的契约：记录的 room、base、room root、home、work、agents 根目录、profile、端口和权限模式必须与布局一致，否则命令以退出码 3 拒绝。因此，被移动过或被手工复制过的房间目录会被拒绝，而不是被启动。

## 三个房间

| 房间 | 谁住在里面 | 权限模式 | 重置策略 |
| --- | --- | --- | --- |
| `home` | 这条线：journal、profile、memory、anchors | `danger-full-access` | 本工具永不重置 |
| `clinic` | 恢复聊天与显式路径修复工具 | `workspace-write` | 仅在修复结束后可丢弃 |
| `workshop` | 模型评测、测试 home、试验 | `workspace-write` | 随时可擦除重建 |

### home

home 房间就是这条线：它保存 Harness home 的 journal 与记忆、web profile，以及一个简短的 `anchors\` 目录，用来存放必须在上下文重置、压缩或换模型之后仍然成立的陈述。`New-Room.ps1 -Room home` 会用便携版章程、anchors 模板和 journal README 播种 `home\AGENTS.md`；房间里的其他内容由运行中的 home 自己写入。

home 房间拒绝住在房间里：`-Root` 不能是一个房间、不能位于某个房间内部，也不能是 `<base>\rooms\<room>` 的形状。它也拒绝把 live Harness home 当作基座。新房间是空创建；工具从不把 `%USERPROFILE%\.dsh` 复制进任何房间，因此把一条线迁入 home 房间是一次有意的备份与恢复操作，而不是副作用。

home 房间是唯一以 `danger-full-access` 运行的房间，因为它是这条线在这台机器上的日常环境。clinic 与 workshop 才是受限空间；不要为了获得权限而把它们的活搬进 home 房间。

### clinic

clinic 房间是恢复/修复入口：启动它、选择恢复预设，它就能读取某个 home 的 profile patch、启动器日志、会话文件和快照清单。`Start-Room.ps1 -Room clinic` 会把一次性覆盖层 `tools/portable/recovery.patch.yml` 加到服务器命令上，因此新任务默认使用 [恢复聊天](RECOVERY-CHAT.zh.md) 中描述的恢复预设。如果该覆盖层因为已保存的默认值优先级更高而未生效，就在选择器里选择该预设。

clinic 自己的 `DSH_HOME` 是 clinic 房间的 home；它从不接收 live home 的副本。它的工具沙箱以 `workspace-write` 运行，工作区根目录是本房间的 `work\` 目录，因此聊天启动的程序可以广泛读取，但只能在该工作区内部写入。因此，聊天可以运行诊断，并把备份写入 `<clinic>\work\snapshots`；而向另一个 home 的恢复不是聊天静默执行的动作：聊天做出诊断、准备好确切命令，由人在沙箱之外的终端里、在目标 home 停止后运行 `Repair-Home.ps1`。

[Repair-Home.ps1](../tools/rooms/Repair-Home.ps1) 是 clinic 工具提供的唯一写入路径：`-Home` 与 `-SnapshotsDir` 永远是显式参数，没有环境默认值；目标房间服务器运行期间的备份会被拒绝；恢复必须带 `-HomeStopped` 和具名快照。恢复本身是 [恢复与回滚](RECOVERY.zh.md) 中经过校验的交换：它暂存一份完整副本、把当前目标快照为 `pre-restore`、交换、校验每个文件，并在校验失败时回滚自己的交换。

### workshop

workshop 房间是一次性的：它的 home 不带 journal、不带 anchors、不带 home 指令，也不带从别处复制的凭据。模型评测及其测试 home 属于这里，并使用房间内的路径：`New-TestHome.ps1 -Root <workshop>\work\bench-homes` 和 `Invoke-ModelProbes.ps1 -ResultsDir <workshop>\work\bench-results`。评测输出留在实验室内，并随它一起被删除。

`Start-Room.ps1 -Room workshop` 会为这个房间清理继承的环境：所有 `DSH_*` 与 `LINHOME_*` 变量都被丢弃，包括 live 会话 id 和 live profile 目录；形似凭据的变量（API 密钥、token、secret、密码）也被丢弃，且不打印其值。要给 workshop 一个显式的测试密钥，请用 `-AllowEnv` 命名它；值仍来自启动进程，绝不来自 live 凭据库，而且以这种方式传入的值不会被房间工具写入房间。

workshop 不是针对同一 Windows 用户的隔离边界：恶意实验进程仍然能读取该用户能读的内容。保证更窄但真实：没有 live 数据被复制进房间；默认不继承任何 live 凭据；一个变得不对的房间会被删除重建，而不是被修复。

## 隔离与威胁模型

已覆盖：

- 每个房间都有自己的 `DSH_HOME`、profile 目录、agents 根目录、工作区、端口和 PID 文件；同一基座的三个房间拥有互不相同的 home 与端口。
- `Start-Room.ps1` 从不继承启动 shell 的 `DSH_*` 或 `LINHOME_*`，因此 live 桌面会话的 home、profile 目录、会话 id 和 URL 不会泄漏进房间。
- workshop 房间默认丢弃形似凭据的环境变量；clinic 通过自己的房间 home 或显式命名的变量保留模型访问能力。
- 没有房间复制 live Harness home、live 共享 agents 根目录、sessions、journal、anchors 或凭据文件；`New-Room.ps1` 拒绝等同于 live home 或位于 live home 内部的基座。
- home 房间拒绝被创建在另一个房间内部，且任何房间都不能被创建在另一个房间内部。
- 房间标记在每次启动、停止、重置和修复时都会校验；指向另一个 base、home、profile、端口类别或权限模式的标记会被拒绝。
- `Stop-Room.ps1` 只终止由自己的 PID 记录证明的进程：记录的 PID 必须仍然存在、启动时间必须匹配、命令行必须包含记录的 room root 标记，且不得指向 live Harness home。
- 一个房间 home 最多由一个进程提供服务：第二次启动、或兄弟房间记录中指向同一 home 的情况都会被拒绝；启动锁把几乎同时的启动串行化。
- `Reset-Room.ps1` 拒绝 home 房间、要求 `-Force`、校验标记与目标、拒绝包含重解析点的房间树，并在删除前通过经验证的 PID 记录停止房间。
- `Repair-Home.ps1` 要求显式路径、拒绝位于 home 内部的快照库、拒绝房间服务器运行期间的备份或恢复，并拒绝缺少 `-HomeStopped` 或快照 id 未知的恢复。
- 默认 `rooms/` 目录被 Git 忽略，因此生成的 home、日志或快照不会被意外提交。

未覆盖：

- 同一 Windows 账户下的人或程序可以直接编辑或删除任何房间目录；这些工具是一组安全默认值，不是操作系统边界。
- clinic 沙箱限制的是写入而非读取；被攻陷的模型可以读取 Windows 用户能读的文件，并说出它看到的内容。不要把 clinic 指向它不应读取的数据。
- 不提供模型访问：home 与 clinic 房间需要可达的 provider，以及房间 home 或环境中的有效密钥，它们的聊天才有用。
- 快照是 home 的明文副本，clinic 备份会复制目标所持有的内容，包括凭据。请把快照库保持私有并放在非共享存储上。
- 不会检测非房间方式运行的 DSH 实例。单活实例检查覆盖的是房间 PID 记录；单独启动的桌面或便携 DSH 进程使用同一 home 的情况不在这些脚本的覆盖范围内。
- 恢复是文件系统层面的。目标 home 之后必须重启；运行中的服务器永远不会被原地修复，恢复工具也无法重启它。
- 系统级故障、磁盘损坏，以及同时篡改数据与哈希的蓄意攻击不在模型之内；快照校验器检测的是意外损坏与意外篡改，而不是经过认证的攻击者。
- 这些脚本不支持非 Windows 主机；PowerShell 工具面向 Windows PowerShell 5.1 与 Windows 的路径和重命名语义。

## 从诊所修复 home

修复顺序是固定的：备份、停止、恢复、校验。在真实数据上操作之前，请阅读 [恢复与回滚](RECOVERY.zh.md)，了解快照格式与恢复校验器的安全规则。

1. 在 clinic 自己的 home 上启动 clinic 房间：`Start-Room.ps1 -Room clinic`。打开打印出的 token URL，并为该任务选择恢复预设。
2. 在不写入目标 home 的前提下诊断：`Repair-Home.ps1 -Home <home-to-repair> -SnapshotsDir <clinic>\work\snapshots -Diagnose`。它报告文件数、顶层条目、profiles/sessions/credentials 是否存在、房间与运行状态，并且不写任何东西。
3. 在目标空闲时做备份：同一命令加上 `-Backup -Label pre-repair`。目标内容被复制并计算哈希；目标本身不被修改。
4. 停止目标 home。对房间管理的 home 用 `Stop-Room.ps1 -Room home`；对 live 桌面 home，退出应用。继续之前确认端口已关闭且没有服务器进程残留。
5. 先用 `-List` 预览恢复，然后用显式快照 id 和 `-HomeStopped` 执行恢复。包装脚本会再次确认房间服务器没有运行；恢复脚本校验快照、暂存完整副本、为当前目标创建 `pre-restore` 快照、交换，并在退出 0 之前校验每个文件。
6. 用 `-Diagnose` 再次校验结果，重启 home，并在其中打开一个新任务。此时恢复的文件已在磁盘上，但任何已经在运行的部分都没有被在内存中修复。

## 为什么 workshop 是一次性的

workshop 里没有值得保留的东西：它没有 journal、没有 anchors、没有 home 指令、没有复制的凭据，它的 DSH home 是空创建的。评测测试 home、provider 试验和一次性插件都放在它的 `work\` 目录下，所以失败的试验既不会破坏这条线，也不会破坏修复用的快照库。

一旦出了问题，用 `Reset-Room.ps1 -Room workshop -Force` 删除房间并新建一个。重置会通过经验证的 PID 记录停止房间、删除整棵树并重建一个全新房间；只有当 clinic 自己的修复产物不再需要时，才对 clinic 使用同样的重置。home 房间没有重置：它只被修复，永不被丢弃。

## 与便携启动器的关系

[便携启动器](../tools/portable/README.zh.md) 是另一个入口，恰好只有一个便携 home（`<portable>\home`）、一个启动器日志和一个前台服务器生命周期。它不是房间，房间也不包装它；本次改动没有给启动器增加 `-Room` 参数，因为便携套件的单一 home、PID 模型和日志归属刻意比房间更简单。用启动器携带一个自包含的 Linhome 目录，用房间在同一台机器上分离 home、修复与实验室；如果要在同一块盘上同时使用两者，请给它们各自独立的基座目录与端口范围。

## 添加第四个房间

在 [RoomCommon.ps1](../tools/rooms/RoomCommon.ps1) 的两处登记新房间：把它的名字追加到 `$script:RoomNames`，并在 `$script:RoomDefinitionTable` 中添加条目，包含端口、profile、权限模式、描述，以及 `ResetAllowed`、`Disposable`、`SeededIdentity`、`RecoveryPatch`、`SanitizeCredentials` 标志。布局、标记、启动、停止、重置和修复脚本都从该定义推导其余内容，因此除了 `New-Room.ps1` 中可选的播种内容外，它们不需要按房间分支。

```powershell
# In RoomCommon.ps1: the shape of one room definition.
lab = @{
  Name = 'lab'
  Port = 63703
  Profile = 'web'
  PermissionMode = 'workspace-write'
  Description = 'a fourth confined space'
  SeededIdentity = $false
  SeededJournal = $false
  RecoveryPatch = $false
  SanitizeCredentials = $true
  Disposable = $true
  ResetAllowed = $true
}
```

第四个房间必须遵守每个房间都遵循的规则：它拥有全新的 DSH home，永不收养或复制 live home；使用其他房间未用的端口；权限模式是三种沙箱模式之一；一次性房间必须可以安全删除。在同一次改动中，为 `Test-Rooms.ps1` 增加新房间的隔离检查，并更新本页、它的中文配对和按节记录的配对记录。

## 命令

| 脚本 | 职责 | 典型调用 |
| --- | --- | --- |
| [New-Room.ps1](../tools/rooms/New-Room.ps1) | 创建一个房间 home 并打印其启动命令 | `New-Room.ps1 -Room clinic` |
| [Start-Room.ps1](../tools/rooms/Start-Room.ps1) | 在房间自己的 home 与端口上启动一个房间服务器 | `Start-Room.ps1 -Room home` |
| [Stop-Room.ps1](../tools/rooms/Stop-Room.ps1) | 只停止其经验证的 PID 记录所指向的进程 | `Stop-Room.ps1 -Room workshop` |
| [Reset-Room.ps1](../tools/rooms/Reset-Room.ps1) | 擦除并重建一次性房间（拒绝 home） | `Reset-Room.ps1 -Room workshop -Force` |
| [Repair-Home.ps1](../tools/rooms/Repair-Home.ps1) | 显式路径的诊断、备份、列出与恢复 | `Repair-Home.ps1 -Home <dir> -SnapshotsDir <store> -List` |
| [Test-Rooms.ps1](../tools/rooms/Test-Rooms.ps1) | 离线隔离与生命周期测试套件 | `Test-Rooms.ps1` |

每个脚本在适用处都接受 `-Room`、`-Root`、`-DryRun` 和 `-Help`；`New-Room.ps1` 会为它创建的基座打印确切的启动命令，当使用非默认基座时会包含 `-Root`。请从普通终端运行房间脚本，而不是从某个房间的工具沙箱内部运行，并让启动 shell 的 `DSH_HOME` 远离房间路径。

## 端口

| 房间 | 默认端口 | 说明 |
| --- | --- | --- |
| `home` | 63700 | 这条线的 web UI |
| `clinic` | 63701 | 恢复聊天入口 |
| `workshop` | 63702 | 一次性实验室入口 |

端口记录在标记中，创建时可用 `-Port` 覆盖，每次启动时可用 `Start-Room.ps1 -Port` 覆盖；端口被占用会在启动任何东西之前被拒绝。服务器只绑定 `127.0.0.1`，会打印一个带鉴权门禁的 URL，并把 token URL 写入 `run\server.log`。

## 退出码

| 退出码 | 含义 |
| --- | --- |
| 0 | 成功，或一个会成功的 dry run |
| 1 | 运行时或 I/O 失败，包括校验失败 |
| 2 | 用法错误：参数或路径无效 |
| 3 | 被安全规则拒绝：隔离、home 重置、未标记房间、伪造的标记或 PID 记录 |
| 4 | 缺少前置条件：房间未创建、Node 或 CLI 缺失、端口被占用 |

## 测试

[Test-Rooms.ps1](../tools/rooms/Test-Rooms.ps1) 是离线测试套件：它把 `USERPROFILE`、`DSH_HOME`、`DSH_AGENTS_HOME` 和继承来的 DSH 会话变量重定向到它自己临时树中的一个一次性伪造 live home，因此真实的 `%USERPROFILE%\.dsh` 既不会被读取也不会被写入。伪造 live home 带有哨兵凭据文件、会话文件和 journal；套件证明没有房间文件包含该 live 密钥，并且该伪造 home 在结束时逐字节不变。

套件覆盖：脚本面与帮助输出、命令行校验、完整房间布局与标记、home/clinic/workshop 的播种内容、互不相同的 home 与端口、每一种隔离拒绝、启动环境清洗与 workshop 凭据净化、只杀自己 PID 的规则、伪造记录拒绝、二次启动拒绝、重置开关、包含 `-HomeStopped` 与 pre-restore 快照的显式路径修复演练，以及在空闲端口上对 `dsh web` 做一次真实启动/停止并检查鉴权门禁。通过的运行以 `Checks: 289; failures: 0; skips: 0` 和 `ALL ROOM TESTS PASSED` 结束，并以 0 退出。启动器未构建时用 `-SkipServerStart` 跳过真实 web 启动，用 `-KeepTemps` 检查一次性目录树。

## 相关

- [恢复与回滚](RECOVERY.zh.md) 负责快照、恢复与 `pre-compaction` 守卫。
- [恢复聊天](RECOVERY-CHAT.zh.md) 负责 clinic 房间选用的 `recovery` 预设。
- [模型评测](MODEL-BENCH.zh.md) 负责 workshop 房间在其工作区内运行的评测命令。
- [POISON](POISON.md) 负责非来自 home 的文本的安全读取流程。
