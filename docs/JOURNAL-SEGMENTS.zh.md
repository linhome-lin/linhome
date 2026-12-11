# 日志分段：一个逻辑日志，多个物理卷

[English](JOURNAL-SEGMENTS.md) | 中文

状态：原型提案与离线归档器。运行中的 Harness 仍按每个 Session 一个物理文件进行读写；本文档中的任何内容都尚未接入在线读取器或写入器。

本文档定义如何在不丢失任何一个字节的前提下，把一个 v4 Session 日志拆分为有界的物理卷文件，再加一份 manifest（元数据清单）作为目录；也说明当前仅追加写入器为何让这种拆分是安全的，以及在在线产品能够使用该布局之前，持久化 seam 与读取器必须补齐什么。配套工具是 [segment-journal.ps1](../tools/journal/segment-journal.ps1)（分段、校验、拼接）、它的离线编解码器 [journal-codec.mjs](../tools/journal/journal-codec.mjs)，以及端到端测试套件 [Test-JournalSegments.ps1](../tools/tests/Test-JournalSegments.ps1)。

## 为什么要分段

Session 日志在整个生命周期内仅追加，因此会无界增长：把数年历史放进一个产物，也意味着一次复制一个文件、一次哈希一个文件、修复时必须整体重写那个残缺尾部的文件，并且每次读取都要做一次无查找的扫描。把同一份逻辑日志拆成有界的卷，可以在把复制、备份、哈希与修复的每个单元都限制住的同时，让持久化表示保持简单且可校验。

拆分不得改变逻辑日志：事件顺序、`seq` 编号、header 语义、压缩行，以及现有的单文件读取器都必须保持有效。下面的设计对今天的写入器给出最强保证：按 manifest 顺序拼接各卷，会逐字节复现原始产物。

## 今天的 v4 日志是什么样

当前的写入器与读取器位于 [session-persistence-jsonl](../packages/session/session-persistence-jsonl/src/index.ts)；物理规则由 [zstd.ts](../packages/session/session-persistence-jsonl/src/zstd.ts) 与 [format.ts](../packages/session/session-persistence-jsonl/src/format.ts) 拥有。「v4」的版本权威是 [session-format-status.md](session-format-status.zh.md)。

**位置与名称。** 在线后端把产物组织为 `<root>/<project-key>/<encoded-session-id>/session.v4.jsonl.zstd`，其中 `<root>` 来自 profile 的 `root` 设置；随附的 base bundle 把它设为 `dshHomePath('sessions')`（[base bundle 补丁](../packages/bundle/base/cordis.patch.yml)、[home paths](../packages/util/home-paths/src/index.ts)），默认值为 `~/.dsh/sessions`。代际文件名由 `sessionFormatLogFilename` 构造，压缩后缀由 `logSuffix` 构造（[filename.ts](../packages/session/session-format/src/filename.ts)、format.ts 中的 `generationLogFilename`）；压缩方式 `none` 使用 `session.v4.jsonl`。

**容器。** 使用 `compression: zstd` 时，文件是独立、带校验和的 Zstandard 帧的拼接。每个帧都由 `compressZstdFrame` 使用 `ZSTD_c_checksumFlag`（zstd.ts 中的 `CHECKSUM_OPTIONS`）压缩。物化把 header 行写为自己的第一帧，把第一批事件写为第二帧，然后拼接这两段字节发布（`encodeMaterialization`）；仅含 header 的 Session 只有 header 帧。此后每个持久追加批次恰好成为再一个帧，在一次写入中追加并 fsync（`encodeEventBatch`、`appendLines`）；失败的追加会把文件截断回此前大小（`rollbackAppend`）。在线写入由有界定时器批处理，因此一帧通常携带多个事件。使用 `compression: none` 时，同样的逻辑内容是按相同方式追加的、以换行符结尾的纯 JSONL 行。

**行。** 第一条记录是 header 行：`type: "session"`、`version`、`id`、`createdAt`、`isSeeded`、`delegationDepth`，外加可选的 `cwd`、`parentSession`、`origin`、`agentPreset`（[format.ts](../packages/session/session-persistence-jsonl/src/format.ts) 中的 `HeaderLine`）。此后每一行是一个事件行：`type`、`seq`、`time`，以及不透明的 `data` 载荷（[session-format types.ts](../packages/session/session-format/src/types.ts)）。归档器从不解释 `data`；它只校验信封与序列。

**序列。** 逻辑序列是连续的，并且等于文件顺序：写入器把当前日志长度赋给每个事件（[session.ts](../packages/core/session/src/session.ts) 中的 `seq = log.length`），并拒绝没有接续已存储游标的批次（[storage-contract.ts](../packages/session/session-persistence/src/storage-contract.ts) 中的 `assertContiguous`）。fork 把它的种子复制为从 seq 0 开始的连续行，并追加一个 `session/end-seed` 标记（[validation.ts](../packages/core/session/src/validation.ts)、[fork.ts](../packages/core/session/src/fork.ts)），因此带种子的日志保持同一约定。离线归档器在解码时独立强制连续性。

**残缺尾部。** `appendLines` 期间的崩溃可能留下不完整的最后一帧。读取器会恢复它，随后下一次写入截断这些残缺字节并持久重写恢复出的完整事件（index.ts 中的 `readZstdPrefix`、`truncateTornTail` 与 `storage.ts`），因此 v4 日志只会在残缺尾部处被截断。残缺尾部修复是唯一的重写路径；不存在压缩重写。

**压缩与遮蔽行。** 压缩（compaction）从不重写或截断日志。`compaction/start`、`compaction/summary`、`compaction/prune` 与 `compaction/end` 是仅写入日志的事件，摘要的 surface 替换是随后一条带 `replace` surface 操作的普通 `user/message` 行（[compaction types.ts](../packages/compaction/compaction/src/types.ts)）。被遮蔽的内容保留在更早的行中；`shadowedRange`/`shadowedSeqs` 是反向引用，会对照先前行校验（[relationships.ts](../packages/session/session-format-v3-to-v4/src/relationships.ts)）。因此一个分段边界可能落在未闭合的压缩括号或未闭合的轮次内部：物理日志仍然完整，但那个卷本身并不是有效的 v4 Session 日志。

**当前读取器对一个文件的要求。** header 必须是第一帧，并且必须解码为恰好一行（index.ts 中的 `assertZstdHeaderFrame`）。读取器随后扫描容器，按文件顺序解码每个完整帧，并把所有解码行送入同一个 `SessionLogScanner`；该扫描器拒绝包含残缺记录的完整帧（`readZstdPrefix`；format.ts 中的 `scanLog` 与 `SessionLogScanner`）。读取器只在整条流解码完成后才校验已发布的跨事件关系。它读取一个路径；目前还没有多卷产物的概念。

## 安全的分段边界

写入器的帧化把边界问题简化为每种编码一个是/否判断：

| 编码 | 原子写入单元 | 唯一安全的边界 |
|---|---|---|
| `zstd` | 一个完整、带校验和的 Zstandard 帧 | 完整帧之前或之后；绝不在一帧内部 |
| `none` | 一行以换行符结尾的 JSONL | 完整行之间 |

帧粒度是强制要求，而不只是方便。每个帧独立压缩，因此任何帧都是有效字节范围，读取器本来也逐帧解码；在帧内部拆分需要解压再重新压缩，这无法复现字节（Zstd 输出在不同构建与压缩级别之间并非规范形式），也会让归档器站到读取器仅追加约定的错误一侧。在帧边界拆分同时保留读取器的校验单元与写入器的持久性单元：表格第二列正是 `appendLines` 刷新并 fsync 的内容。

字节顺序由构造方式保证。`appendLines` 以追加模式打开产物，写入完整编码帧后再 fsync；失败时 `rollbackAppend` 恢复此前大小。物化发布一个临时文件，其中包含 header 帧加首批次帧，因此发布后的文件是按发布顺序排列的完整帧拼接。分段是该文件在帧边界处的字节切片，而拼接按 manifest 顺序连接这些切片，这正是同一种连接。拼接过程不参与任何解压或重新压缩。

由此产生的结论塑造了设计余下部分：

- 卷 1 从字节 0 开始并携带 header 帧；后续卷是不带 header 的裸事件帧流，与写入器追加它们的方式完全一致。仅含 header 的日志是一个 header 类型的卷。
- 单个卷是物理卷，不是独立的 Session 产物：它没有 header（卷 1 除外），并且可能在轮次或压缩括号内部结束，因此已发布的关系校验在它上面完全可能合法失败。只有完整拼装才是逻辑日志。
- 归档在创建后不可变，并且对每个完整日志都能做逐字节一致的拼接，因此当前读取器仍可打开拼接文件，而无需了解分段。

## 归档布局与 manifest

```text
<archive>/
  manifest.json            table of contents: source identity, stitch contract, per-segment hashes
  manifest.sha256          sha256 of the exact manifest.json bytes, one hex line
  segments/
    0001-000000-000255.jsonl.zstd   volume 1: header frame + first events
    0002-000256-000511.jsonl.zstd   volume 2: bare event frames
    ...
    0001-000000-0001F3.jsonl       plain (compression none) uses the .jsonl suffix
    0001-header.jsonl.zstd          header-only journal: the one volume is header-kind
```

分段文件名使用四位卷号、零填充的首/末事件 seq，以及源编码的后缀。阈值是目标而非上限：`-SegmentEvents`（默认 512）与 `-SegmentBytes`（默认 4 MiB）在下一个帧边界关闭一个卷；一个卷总是至少包含 header 加上第一个跨过阈值的完整帧，而一个过大的追加帧会成为一个过大的卷，而不是被拆开。

`manifest.json`（格式 `dsh-journal-segments`，版本 1）是单个 JSON 对象：

| 字段 | 含义 |
|---|---|
| `format`、`formatVersion` | 归档 schema 身份；校验会拒绝未知值。 |
| `createdAt`、`tool` | 归档创建时刻与生成工具/版本。 |
| `source.path`、`source.encoding`、`source.bytes`、`source.sha256` | 原始产物身份与精确字节摘要。 |
| `source.completeBytes`、`source.completeSha256` | 实际可拼接的前缀及其摘要；`tornTail` 为 null 时等于整个文件。 |
| `source.headerLineSha256` | 解码后的 header 记录字节摘要（不含末尾换行符）。 |
| `source.session` | header 元数据：id、version、createdAt、isSeeded、delegationDepth、cwd、parentSession、origin、agentPreset。 |
| `source.archivedCopy` | 使用 `-AllowLiveCopy` 时，经校验的在线 home 副本的相对路径；否则为 null。 |
| `source.tornTail` | 归档完整前缀时为 `{ offset, bytes }`，否则为 null。 |
| `stitch.mode` | `byte-identical` 或 `byte-identical-prefix`。 |
| `stitch.bytes`、`stitch.sha256` | 拼接结果的大小与摘要。 |
| `stitch.eventCount`、`stitch.firstSeq`、`stitch.lastSeq` | 逻辑序列范围。 |
| `stitch.eventSequenceSha256` | 按顺序对解码后的事件行取摘要，每行的精确字节后跟一个换行符；这是逻辑序列一致性检查。 |
| `segments[]` | 有序卷：`index`、`file`、`kind`（`header`、`header+events`、`events`）、`sourceOffset`、`bytes`、`sha256`、`eventCount`、`firstSeq`、`lastSeq`、`firstEventTime`、`lastEventTime`，以及 `frameCount`（zstd）或 `lineCount`（none）。 |

两种摘要回答不同的问题。一个分段的 `sha256` 证明物理切片未被修改；`stitch.eventSequenceSha256` 证明解码拼装后的各卷复现了同样的逻辑事件行；即使之后有人重新压缩日志，这一点仍然成立。`manifest.sha256` 让目录本身具备防篡改能力。

## 分段、校验与拼接

```powershell
# Segment a copy of a live journal; the source is never modified.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\journal\segment-journal.ps1 `
  -InputPath 'D:\archive\inbox\session.v4.jsonl.zstd' -OutputDir 'D:\archive\2026\session-abc' `
  -SegmentEvents 512 -SegmentBytes 4194304

# Verify: manifest digest, per-segment length/sha256, header, contiguous seq ranges,
# every segment decodes cleanly, and a fresh stitch matches the recorded digests.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\journal\segment-journal.ps1 `
  -JournalDir 'D:\archive\2026\session-abc'

# Stitch (verify first, then write) the byte-identical single file.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\journal\segment-journal.ps1 `
  -JournalDir 'D:\archive\2026\session-abc' -OutputPath 'D:\archive\stitched\session.v4.jsonl.zstd'
```

任何 `.dsh\sessions` 路径下的 `-InputPath` 都会以退出码 4 被拒绝，除非传入 `-AllowLiveCopy`；该标志先把产物复制到 `<archive>/source/`，对照复制前的源哈希校验副本的 SHA-256，再对副本分段。源文件从不为写入而打开且保持原样；如果 Session 在复制期间追加，哈希比较会中止归档。把归档或拼接目标写到 `.dsh\sessions` 下总是被拒绝。退出码为 0 成功、1 运行时失败、2 无效输入、3 校验/数据失败、4 安全拒绝。

校验有意独立于原始文件：它重读 manifest，重新计算 `manifest.sha256`，重新哈希每个分段，单独解码每个分段（卷 1 带自己的 header，后续卷无 header 并从 manifest 的首个 seq 开始），检查 seq 范围跨卷连续，重新拼接为临时文件，对照 `stitch.sha256` 哈希它，解码它，并把 header 摘要、事件数、seq 范围与 `eventSequenceSha256` 和 manifest 比较。因此即使源日志已删除，完整归档仍可校验与拼接。

两类失败被区分开。物理损坏（翻转的字节、被截断的文件、缺失的卷）未通过哈希/大小检查并指出具体卷。逻辑损坏（被内部编辑并重新记录的 manifest、用另一个有效卷替换某个卷）通过字节检查，但未通过 seq 范围或事件序列摘要检查。残缺尾部的源默认被拒绝并给出精确帧偏移，因为在线应用会在下一次写入时修复它；`-AllowTornTail` 只归档完整前缀并记录 `byte-identical-prefix` 模式。

损坏归档的修复不是重写操作。`manifest.sha256` 与各卷哈希共同定位损坏，任何幸存的卷子集仍可解码与检查。当前原型拒绝校验卷哈希失败的归档，而不是靠猜测；当源产物仍存在时，正确的修复是重新归档它；当它不存在时，未来的 `-Salvage` 模式应当输出最长可验证的连续前缀并附明确的损坏报告，而不是静默重新生成字节。

## SQLite 作为派生索引

各卷与 manifest 是持久产物；SQLite 是可重建的查询索引，绝不是第二个真源。派生存储可以保存 `sessions`（header 元数据与归档身份）、`segments`（归档路径、卷索引、seq 范围、bytes、sha256、事件数、时间戳）、`events`（Session id、seq、time、type，以及解码后的行 JSON）、`compactions`（摘要/剪枝范围与 shadow price），以及针对消息文本的全文或嵌入向量表。重建会读取每个归档的 manifest，用同一编解码器解码每个卷，在一个事务内插入行，最后对照 manifest 比较行数、seq 范围与 `eventSequenceSha256`；任何不匹配都会丢弃索引，而不是信任它。

写入路径可以滞后：追加新卷的提交方式是，先写入并 fsync 该分段，然后写入并 fsync 新的 `manifest.json`/`manifest.sha256` 对，之后才更新派生索引。manifest 是提交点，因此崩溃后要么留下旧 manifest（新增的孤儿卷被忽略或回收），要么留下引用持久卷的新 manifest。索引行以归档身份加 seq 范围作为键，并在 `stitch.eventSequenceSha256` 变化时被丢弃；这正是重新压缩或重排归档后仍可安全建立索引的原因。

这种拆分才让数年历史变得可处理：JSONL 保持规范，因为它仅追加、可逐字节校验、可轻易恢复；SQLite 则回答「按时间/标题/文本/类型查找 Session」的问题，并让压缩范围查询开销低廉，同时不成为重建的必需品。索引可以随时删除并重建；归档不能。

## 短生命周期与摘要层

长历史需要一个允许有损的快速召回层。提议的短生命周期层是派生的、可丢弃的，并以归档身份加分段 seq 范围与 sha256 为键：每个分段的摘要或主题标签、Session 标题、嵌入向量，以及缓存条目，用来回答「哪个卷值得阅读」而无需加载日志。它绝不能成为复现日志的必需品；删除它只付出一次重建成本。

压缩已经在日志内部提供了这一想法：日志保留被遮蔽的行，`compaction/summary` 行存储摘要文本，随后的替换行改变模型可见的 surface，因此持久历史保持完整，而短生命周期视图缩小。分段边界是天然的摘要单元，因为它已经有精确的 seq 范围与内容摘要；摘要行可以对照它描述的分段校验，并在该卷摘要变化时失效，而无需重写日志。

## DSH 读取器以后必须改变什么

不存在帧化阻塞：分段在今天就可证明安全，因为写入器的发布单元是一个完整帧，而文件是帧拼接。工作位于 seam 与读取路径，不在持久格式中。

1. **用日志定位符替代单个路径。** `SessionPersistenceSnapshot.location` 与 JSONL 后端的 `locate` 目前命名一个 `{ kind, path }` 产物（[session-persistence index.ts](../packages/session/session-persistence/src/index.ts)、[errors.ts](../packages/session/session-persistence/src/errors.ts)）。seam 需要一个逻辑日志定位符，携带 manifest 路径与有序卷列表；JSONL 后端的 `stat`/`list` 应从 manifest 读取 Session 元数据，而不是从代际文件名读取。
2. **在 JSONL provider 中进行多卷读取。** `findLog`/`resolveGenerationInDirectory` 按名称选择一个代际文件；`requireStoredLog`/`decodeStoredLog` 读取它；`readZstdPrefix` 要求 header 位于第一帧。读取路径应打开 manifest，校验各卷（低成本时用 stat+大小，严格/归档模式下用 sha256），把卷 1 解码为 header 帧，然后把之后每个卷的解码帧送入同一个持续的 `SessionLogScanner`。`readGenerationHeader` 与 `readFirstZstdLine` 应只读取卷 1。
3. **保留现有的单文件路径。** 旧式 `session.v4.jsonl.zstd` 仍然有效，拼接文件与它逐字节一致；manifest 布局需要一个不同的规范目录/名称，以及只在它存在时才优先选择它的代际选择规则。
4. **带 manifest 提交点的写入器轮转。** 保留 `appendLines` 的每批次一帧追加，但在每次帧追加后决定轮转：创建下一个卷，fsync 它及其目录，通过临时文件加 fsync 写入 `manifest.json` 与 `manifest.sha256`，并把 manifest 视为提交点。残缺尾部修复只适用于最后一个卷。进程内单写入器与跨进程租约规则保持不变。
5. **只在完整解码上校验关系。** `assertReleasedV4Relationships` 在拼接流解码后运行，绝不按卷运行，因为一个卷可能在轮次或压缩括号内部结束。
6. **归档感知的工具。** Session 删除、备份/恢复与迁移必须把日志目录加 manifest 视为一个单元，并且不得在各卷持久化之前发布 manifest。
7. **保留多帧扫描。** 当前读取器已经扫描并解码所有帧（`scanZstdFrames`、`readZstdPrefix`）；复用该逻辑处理卷流，而不是增加第二个 zstd 读取器。离线 [journal-codec.mjs](../tools/journal/journal-codec.mjs) 记录了同一扫描器的字节级约定，一旦存在共享的 TypeScript 布局模块，它就可以被替换。

## 下一步集成

最小的安全集成是**只读且增量式**的：在 `packages/session/session-persistence-jsonl/src` 中抽取一个共享的 TypeScript `journal-layout` 模块，定义 manifest schema、帧扫描器（已作为 `scanZstdFrames` 存在）与返回解码后逻辑日志加卷元数据的 `readJournalVolumes(manifestPath)` 函数；把离线 manifest 测试 fixture 移植到 vitest，并证明拼接字节等于当今写入器的输出；然后增加一个受功能开关控制的读取路径，仅在 manifest 存在时使用 `readJournalVolumes`，同时写入器继续产出单文件产物。只有该读取路径上线后，写入器才应学会轮转。在那之前，[tools/journal](../tools/journal/segment-journal.ps1) 中的离线归档器是分段布局的唯一消费方，且绝不触碰在线日志。

## 原型验证

用以下命令运行端到端测试套件：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-JournalSegments.ps1
```

该套件在临时目录中构建一个合成的 v4 日志：header 加 40 个事件，覆盖用户消息、助手消息、一个压缩括号（`start`、`prune`、`summary`、检查点替换、`end`）与普通轮次，写成一个 header 帧加十四个追加帧（批大小为三），因此一帧包含多个事件。它检查：分段产出帧对齐、连续、摘要与 seq 范围正确的卷；校验通过；删除源后拼接逐字节一致并复现精确的事件序列摘要；翻转的卷字节、损坏的 `manifest.sha256`、哈希一致但逻辑不一致的 manifest、缺失的卷、非日志字节与 v3 header 都以退出码 3 失败；在线路径输入以退出码 4 被拒绝，且 `-AllowLiveCopy` 在不修改源的情况下归档一份经校验的副本；残缺的最后一帧默认被拒绝，而 `-AllowTornTail` 会归档为经校验的完整前缀；纯文本（`compression none`）与仅含 header 的日志逐字节往返一致。它当前的运行通过 200 项检查，退出码为 0。

## 限制

编解码器辅助脚本会把整个日志载入内存；未来版本应流式处理帧并增量哈希，以支持多 GB 产物。归档器是离线且一次性的：它不追加到已有归档、不轮转在线日志、不合并归档、也不抢救损坏归档，并且校验会重新拼接为临时文件（需要与归档大小相同的临时磁盘）。辅助脚本需要带 `node:zlib` Zstandard 支持的 Node（本工作区为 Node 24）；PowerShell 5.1 没有 zstd 解码器，而 Node 的一次性 `zstdDecompressSync` 对拼接流会静默地只解码第一帧，这就是 [journal-codec.mjs](../tools/journal/journal-codec.mjs) 扫描帧并逐帧解码的原因。
