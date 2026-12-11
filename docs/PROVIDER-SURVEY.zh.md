# 外部模型台架提供商调查

[English](PROVIDER-SURVEY.md) | 中文

本参考文档调查截至 2026-12-12 可接入 Linhome 外部模型台架的 LLM API 提供商与模型，并把它们逐一映射到 [`tools/bench/Invoke-ModelProbes.ps1`](../tools/bench/Invoke-ModelProbes.ps1) 提供的三种协议。这是一次案头调查：没有创建任何账号，没有发送任何 API 请求，没有读取或保存任何密钥，也没有花钱。下文每条路由、价格、模型 ID 与可用性结论都来自来源列表中的公开页面，除非页面自带更新日期，访问日期均为 2026-12-12。证据弱于厂商定价页时使用两个标记：*二手*表示数字来自第三方模型目录、网关或新闻页而非厂商；*未核实*表示本调查没有任何依据确认该事实，付费运行前必须重新核对。

台架本身见 `docs/MODEL-BENCH.md`；运行任何内容前先读该指南。本文只回答三个问题：哪些外部提供商值得接入、它们公开的接口与价格是什么、哪些事实弱到不能直接相信。

## 范围与方法

台架评测外部的、可终止的主体，永远不会评测在线主家。一个主体就是提供商文件中的一条记录，由三种协议之一驱动；`dsh-headless` 主体会在一次性测试之家中启动台架自带的 DSH CLI，并把提供商路由作为补丁注入。下文比较表按美元每 100 万 token 报告标价，因为提供商文件正是以该单位计价。厂商以人民币计价时，本文报告人民币标价而不虚构换算，出现的任何美元数字都标为*二手*。厂商有非高峰/高峰或促销价时，两种价格连同适用时段与来源日期一并报告，因为只给一个数字会歪曲账单。上下文窗口是厂商声明的上限，不代表每个端点或每种量化部署都能提供它。

俄罗斯一列只讨论直接 API 接入：注册、付款，以及厂商自身是否在该地区提供服务。它刻意不评判转售商、VPN 或第三国账单变通；这些会改变合同关系，本调查只记录它们存在。台架保护主家，不保护运营者的法律风险，因此这里的可用性结论是决策输入，不是建议。

## 台架如何接入提供商

提供商文件包含 `schemaVersion: 1` 与非空的 `subjects` 数组。每个主体指定 `id`、`label`、`protocol`、`model`、可选价格与路由数据。示例文件 [`tools/bench/providers.example.json`](../tools/bench/providers.example.json) 即模板；复制到版本控制之外并替换占位符。API 密钥绝不写入文件：`apiKeyEnv` 指定启动 shell 仅为本次运行导出的环境变量，台架会拒绝字面密钥字段以及字面 `Authorization`/`x-api-key`/`api-key` 请求头。

| 协议 | 台架发送的请求 | 默认认证 |
|---|---|---|
| `openai-completions` | `POST <baseURL>/chat/completions`，携带 `model`、`messages`、`stream: false` 与 `max_tokens` 或 `maxTokensField` | `Authorization: Bearer <key>` |
| `anthropic-messages` | `POST <baseURL>/v1/messages`，携带 `model`、`system`、`messages` 与 `max_tokens` | `x-api-key: <key>` 加 `anthropic-version: 2023-06-01` |
| `dsh-headless` | 在一次性测试之家中每轮运行一个 `dsh` CLI 进程，并通过 `--session-id` 续接当前会话 | 上游路由的 `apiKeyEnv`，从启动环境读取 |

新增提供商行时需要关注的字段：

| 字段 | 必填 | 含义 |
|---|---|---|
| `id` | 是 | 稳定的主体名；结果、`switchTo` 与比较表都以它为准。 |
| `label` | 否 | 结果中的显示名；默认等于 `id`。 |
| `protocol` | 是 | `openai-completions`、`anthropic-messages` 或 `dsh-headless`。 |
| `model` | 是 | 提供商接受的线上模型 ID，不是营销名称。 |
| `baseURL` | HTTP 时必填 | 路由根地址；台架会追加协议对应的路径。除台架自身的回环 mock 外必须使用 HTTPS。 |
| `apiKeyEnv` | HTTP 时必填 | 保存本次运行密钥的环境变量名。 |
| `headers` | 否 | 非机密请求头；字面凭据请求头会被拒绝。 |
| `extraBody` | 否 | 合并进每个请求的额外 JSON 请求体字段；用于 `max_tokens` 命名或思考控制等提供商开关。 |
| `pricing` | 否 | 成本估算用的 `inputPerMTok` 与 `outputPerMTok`；省略时结果标记 `costComplete: false`。 |
| `switchTo` | 否 | 另一个主体 ID；`model-switch-continuity` 会在其上重放对话记录。`dsh-headless` 目标会被拒绝。 |
| `upstream` | `dsh-headless` 时必填 | 测试之家中生成的提供商行所需的 `protocol`、`baseURL`、`apiKeyEnv` 与可选 `headers`。 |

主体旁的几个键覆盖三种协议默认不好的情况：`authHeader`、`authScheme` 与 `anthropicVersion` 可覆盖默认请求头名、Bearer 前缀与版本请求头，`maxTokens`/`maxTokensField` 可改变输出上限及其字段名。网关把 token 以 `Authorization: Bearer` 发往 Anthropic 形状的路径，或提供商要求 `max_completion_tokens`，都只是配置改动，不是代码改动。

```json
{
  "schemaVersion": 1,
  "subjects": [
    {
      "id": "deepseek-flash",
      "label": "DeepSeek V4.1 Flash (baseline)",
      "protocol": "openai-completions",
      "baseURL": "https://api.deepseek.com",
      "model": "deepseek-flash",
      "apiKeyEnv": "DEEPSEEK_API_KEY",
      "switchTo": "glm-54",
      "pricing": { "inputPerMTok": 0.3, "outputPerMTok": 1.2 }
    },
    {
      "id": "glm-54",
      "label": "Z.ai GLM-5.4",
      "protocol": "openai-completions",
      "baseURL": "https://api.z.ai/api/paas/v4",
      "model": "glm-5.4",
      "apiKeyEnv": "ZAI_API_KEY",
      "pricing": { "inputPerMTok": 1.4, "outputPerMTok": 4.4 }
    },
    {
      "id": "minimax-m25",
      "label": "MiniMax M2.5 (Anthropic wire)",
      "protocol": "anthropic-messages",
      "baseURL": "https://api.minimax.io/anthropic",
      "model": "MiniMax-M2.5",
      "apiKeyEnv": "MINIMAX_API_KEY",
      "pricing": { "inputPerMTok": 0.3, "outputPerMTok": 1.2 }
    },
    {
      "id": "deepseek-flash-via-dsh",
      "label": "DeepSeek V4.1 Flash through DSH headless",
      "protocol": "dsh-headless",
      "provider": "bench-deepseek",
      "model": "deepseek-flash",
      "upstream": {
        "protocol": "openai-completions",
        "baseURL": "https://api.deepseek.com",
        "apiKeyEnv": "DEEPSEEK_API_KEY"
      }
    }
  ]
}
```

`dsh-headless` 主体需要 `-DshCommand` 指向已安装的启动器，默认使用 `dsh`。台架把路由写入生成的 `--patch` 叠加层，并把每个探针轮次作为新进程启动，因此 `restart-continuity` 会得到真实验证；HTTP 主体无法运行该探针。通过 Web GUI 的模型控件或 `/model` 进行的原生会话中切换属于 harness 行为，任何协议都不脚本化它。`model-switch-continuity` 探针只会在 `switchTo` 主体上重放对话记录；无状态 HTTP 路由是唯一合法的目标，任何能应答这两种协议的提供商都可以成为目标。

## 提供商

### DeepSeek

DeepSeek 是基线：它本就是主家使用的模型家族，因此它校准台架，而不是竞争台架中的位置。API 同时提供 OpenAI 与 Anthropic 格式，分别位于 `https://api.deepseek.com` 与 `https://api.deepseek.com/anthropic`，使用 Bearer 认证。当前模型为 `deepseek-flash`（由 DeepSeek-V4.1-Flash-1017 承载）与 `deepseek-v4-pro`（由 DeepSeek-V4-Pro-0813 承载）；两者均声明 1M token 上下文与最高 384K 输出，且都支持思考模式。Flash 每 100 万 token 的非高峰价格为缓存命中 $0.003、缓存未命中 $0.15、输出 $0.60，高峰时翻倍为 $0.006、$0.30、$1.20；pro 的非高峰为 $0.022/$0.66/$1.98，高峰为 $0.044/$1.32/$3.96。高峰为工作日 UTC 01:00–04:00 与 06:00–10:00，不含中国法定节假日，因此俄罗斯傍晚的运行大多处于非高峰。

俄罗斯：没有卢布计费；付款需要外币卡或专门的支付服务（二手信息），Cloud.ru 等俄罗斯云商以外币模型加卢布付款的方式转售 DeepSeek。DSH 通过同一基础 URL 的 `deepseek` pi-ai 目录行接入，或用自定义提供商行接入。台架可用 `openai-completions`、`anthropic-messages` 或 `dsh-headless` 驱动它，这使它成为验证全部协议的最便宜方式。

### 智谱 GLM、Z.ai 与 ZCode

智谱的国际服务是 Z.ai，中国大陆平台为 `open.bigmodel.cn`。通用 OpenAI 兼容端点为 `https://api.z.ai/api/paas/v4`，使用 Bearer 密钥；第三方指南记录了供 Claude Code 一类客户端使用的 Anthropic 兼容端点 `https://api.z.ai/api/anthropic`。当前每 100 万 token 价格为：`glm-5.4`、`glm-5.3`、`glm-5.2`、`glm-5.1` 输入 $1.40、缓存输入 $0.26、输出 $4.40；`glm-5.3-flash` 为 $0.15/$0.03/$0.50；`glm-5.3-flashx` 为 $0.37/$0.075/$1.25；`glm-4.7` 与 `glm-4.6` 为 $0.60/$0.11/$2.20；`glm-4.5-air` 为 $0.20/$0.03/$1.10。`glm-5.4` 声明 1M token 上下文与 128K 输出。ZCode 与 GLM Coding Plan 是由编码套餐端点承载的订阅制编码产品，不是本文按 token 计价的标普 API，因此在密钥类型与条款确认前不作为台架主体。

俄罗斯：本调查未核实从俄罗斯注册或付款 Z.ai；Cloud.ru 的卢布计费目录列有 GLM 模型。DSH 有 `zai` 目录行，但其默认基础 URL 是编码套餐路径，因此台架接入通用端点需要自定义提供商行。`openai-completions` 可直接映射。Anthropic 兼容端点面向发送 `ANTHROPIC_AUTH_TOKEN` 的客户端；台架的 `authHeader` 与 `authScheme` 能表达这一点，但花钱前要确认 Z.ai 接受哪个请求头。

### 阿里 Qwen（DashScope / Model Studio）

Model Studio（旧称 DashScope）在境外提供 OpenAI 兼容模式 `https://dashscope-intl.aliyuncs.com/compatible-mode/v1`，中国大陆为 `https://dashscope.aliyuncs.com/compatible-mode/v1`，使用 Bearer 形式的 `DASHSCOPE_API_KEY`。Qwen3.5 系列列出 `qwen3.5-35b-a3b` 输入 $0.25、输出 $2.00，256K 上下文、64K 输出；`qwen3.5-122b-a10b` 为 $0.40/$3.20，同样 256K/64K 上限；大陆人民币表列出 `qwen3.5-27b` 在 128K token 以下约每 100 万 token 输入 ¥0.6，超出后上行。本文可及来源中没有出现旗舰 `qwen3.5-max` 的 ID 与价格，因此不指名。

俄罗斯：从俄罗斯注册与付款未核实；Cloud.ru 的卢布目录列有 Qwen。DSH 的 pi-ai 目录只覆盖 Qwen token 套餐路由，不覆盖通用 Model Studio 端点，因此台架需要自定义提供商行。`openai-completions` 可直接映射，无需额外请求头。

### Moonshot Kimi

Kimi 的 API 同时兼容 OpenAI 与 Anthropic 格式。国际基础 URL 为 `https://api.moonshot.ai/v1`，其 chat completions 端点为 `/v1/chat/completions`；大陆基础 URL 为 `https://api.moonshot.cn/v1`；两者均使用 Bearer 认证。当前旗舰为 `kimi-k3`，上下文 1,048,576 token。标价为每 100 万 token 输入 $3.00、输出 $15.00、缓存命中 $0.30；大陆定价页报价为每 100 万 token 输入 ¥20、输出 ¥100。

俄罗斯：未核实；卢布计费的 Cloud.ru 目录未列 Kimi。DSH 有 `moonshotai` 与 `moonshotai-cn` 目录行，因此路由只需要密钥与模型 ID。台架可用 `openai-completions`；Kimi 文档称支持 Anthropic 格式，但本文未核实确切的 Anthropic 基础路径，因此先测 OpenAI 协议。

### MiniMax

MiniMax 文档提供 Anthropic 兼容服务，通过 `ANTHROPIC_BASE_URL=https://api.minimax.io/anthropic` 设置；大陆平台使用 `api.minimaxi.com`。适用模型为 `MiniMax-M2.5`，上下文 196K token。其官方大陆价格为每 100 万 token 输入 ¥2.1、输出 ¥8.4、缓存读取 ¥0.21、缓存写入 ¥2.625；本文看到的美元数字（输入 $0.30、输出 $1.20、缓存读取 $0.06）是二手信息，另一个第三方页面报价为发布窗口期的 $0.50/$1.50，因此任何美元数字都只应视为近似。

俄罗斯：未核实；Cloud.ru 列有 MiniMax。DSH 有 `minimax` 与 `minimax-cn` 目录行，其默认基础 URL 即 Anthropic 端点。台架可用 `anthropic-messages` 加 `baseURL: https://api.minimax.io/anthropic` 接入；台架默认发送 `x-api-key` 与 `anthropic-version` 请求头，MiniMax 是否要求改用 Bearer token，值得先 `-DryRun` 再发一个手工请求确认，然后才跑整套。

### 百度 ERNIE

百度千帆提供 OpenAI 兼容的 v2 端点 `https://qianfan.baidubce.com/v2`，修改基础 URL、密钥与模型名后，可用 OpenAI SDK 访问 `ernie-5.5-flash-preview`。2026-12-03 更新的国际价格页列出 ERNIE-5.5-Flash 每 100 万 token 输入 $0.28、输出 $1.13、缓存命中 $0.028；大陆页面以人民币计价并按高峰时段分档。本文读到的来源中没有上下文窗口与最大输出。

俄罗斯：未核实，且注册与付款流程以中国为中心。DSH 没有百度目录行，因此台架需要 `api: openai-completions` 的自定义提供商行。等上下文上限与账号路径核实后，它是合理的后期测试；预览模型名也应复核，因为预览 ID 可能不作通知即退役。

### OpenAI

原生 API 位于 `https://api.openai.com/v1`，使用 Bearer 认证。当前旗舰为 `gpt-5.5`：上下文 1,050,000 token，最大输出 128,000 token，每 100 万 token 输入 $5.00、缓存输入 $0.50、输出 $30.00。OpenAI 的模型页把 `gpt-5.5` 的 Chat Completions（`v1/chat/completions`）列为受支持，与 Responses API 并列；这对本台架很重要，因为 `openai-completions` 协议需要前者。

俄罗斯：俄罗斯不在 OpenAI 的支持国家与地区名单内，帮助页警告在名单外访问或提供服务可能导致账号被封禁或停用。DSH 有 `openai` 目录行，台架可用 `openai-completions` 在默认基础 URL 接入 `gpt-5.5`。按 $30 输出计，它是本调查中最贵的主体，应排在便宜候选之后，而非首批三个之内。

### Anthropic

Messages API 原生位于 `https://api.anthropic.com`，以 `x-api-key` 与 `anthropic-version` 认证。`claude-opus-4-8` 每 100 万 token 输入 $5.00、输出 $25.00，快速模式为 $10/$50，上下文 1M token，输出 128K，知识截止 2026 年 1 月；2026-02-17 发布的 `claude-sonnet-4-6` 为输入 $3.00、输出 $15.00，上下文同样 1M token。Sonnet 4.6 的提示缓存每 100 万 token 为 5 分钟写入 $3.75、1 小时写入 $6.00、命中 $0.30；Opus 4.8 对应的缓存费率未核实。

俄罗斯：未见到俄罗斯有直接服务的报告，俄罗斯卡付款会面对与其他美国厂商相同的制裁边界，但本调查未核实官方支持地区清单。DSH 有 `anthropic` 目录行，台架可用 `anthropic-messages` 接入。它是 Anthropic 线上格式的天然质量参照，但按 $5/$25 计不是首批三个的采购对象。

### Google Gemini

Google 同时提供原生 Gemini API 与 OpenAI 兼容端点 `https://generativelanguage.googleapis.com/v1beta/openai/`，后者以 Gemini API 密钥作为 Bearer token。最新模型是 Gemini 4 Argon（`gemini-4-argon`）：其每 100 万 token 输入 $2、输出 $10 的引荐价执行到 2026-11-30，之后为 $4/$20，因此 12 月的当前价是较高的一档；一个第三方价格页补充了 1M token 上下文与 $0.10 缓存输入，标为二手。Gemini 3.7 Flash 每 100 万 token 为 $0.75/$3.75 的促销价，执行到 2026-12-31，2027-01-01 起升至 $1.50/$7.50，输出 64K；本文读到的页面未给出其上下文窗口。

俄罗斯：可用性未核实，定价页可访问不代表服务本身可用。DSH 有 `google` 目录行，台架可用 `openai-completions` 在 `/v1beta/openai` 基础地址接入兼容端点。促销窗口会让记录的成本不稳定，因此只在比较确有需要时运行，并记录运行日期。

### Mistral

Mistral 的 API 在 `https://api.mistral.ai/v1` 提供 OpenAI 兼容接口，使用 Bearer 认证。Mistral Large 4 是当前通用模型，模型 ID 为 `mistral-large-4`、`mistral-large-4-0` 与 `mistral-large-latest`，上下文 1,048,576 token，每 100 万 token 输入 $0.70、输出 $2.10；Ministral 3 8B 标价为输入 $0.15、输出 $0.15。本文未能从价格页清楚读出缓存费率，因此不报告。

俄罗斯：未核实。DSH 有 `mistral` 目录行，台架可用 `openai-completions` 在默认基础 URL 接入 `mistral-large-latest`。它是首批三个之后合理的中优先级测试，因为便宜且使用标准协议，但购买密钥前必须先回答地区问题。

### xAI Grok

DSH 的 pi-ai 目录带有 `xai` 路由，地址为 `https://api.x.ai/v1`，xAI 的 API 通常兼容 OpenAI。本调查无法核实当前模型列表与价格：2026-12-12 从本地访问 xAI 文档主机返回 HTTP 403 与 "This service is not available in your region"。二手来源对 API 中是否存在 Grok 5 说法冲突：一个价格目录列出 `grok-5` 输入 $4、输出 $18、上下文 1M token，而一个新闻式页面称 API 中没有 Grok 5，并列出 Grok 4.5 为 $2.27/$6.80。把其中任何一个写成台架模型都只是猜测。

俄罗斯：上面观察到的文档封锁是 xAI 限制该地区的直接证据。若存在经核实的模型 ID 与密钥，DSH 可用 `openai-completions` 接入，但在运营者网络能访问一手文档且阵容得到确认之前，该主体不进入清单。

### 12–24 GB 显卡上的开放权重模型

这些模型没有按 token 计价的 API，目前也不是台架主体，但它们作为零边际成本的对照类别与候选工具模型仍有意义。Qwen3.5 系列是当前开放权重的默认选择：35B-A3B、27B、122B-A10B、397B-A17B 等大模型，加上 0.8B、2B、4B、9B 小模型；据报道 4 位量化小模型约为 9B 需 6 GB、4B 需 3 GB、2B 与 0.8B 低于 2 GB，而 27B 与 35B-A3B 只有在 4 位量化后才装得进 24 GB 级显卡（这是规模估算，不是厂商声明），122B-A10B 与 397B-A17B 则放不下。`gpt-oss-20b` 是 OpenAI 的开放权重模型，文档称可在至少 24 GB 的 RTX 显卡上运行。DeepSeek R1-0528 蒸馏版仍适合该级别：`DeepSeek-R1-0528-Qwen3-8B` 可在小配置上运行，`DeepSeek-R1-Distill-Qwen-32B` 的 4 位 AWQ 构建约 19.2 GB，可在 24 GB 上运行。Mistral 的开放权重线包括 Ministral 3 8B；Llama 3.1 8B 适合 12 GB，Llama 3.3 70B 即使量化也放不进 24 GB。

台架无法接入本地模型：远程主体要求 HTTPS，仅对台架自身的回环 mock 允许明文 HTTP，因此 localhost 推理服务器在发出任何请求之前就会被拒绝。测试本地权重需要台架改动以允许声明的本地端点，或在服务器前放一个 HTTPS 网关，而两者目前都不存在。俄罗斯：权重本身没有提供方层面的地区封锁，但下载主机的条款仍适用，且上述模型都不需要账号。

## 比较

线上格式与标价。价格均为美元每 100 万 token；“未核实”表示本文未能核实。DeepSeek 取高峰价，即更保守的数字。

| 提供商 / 模型 | API 形状 | 基础 URL | 上下文 | 输入 | 输出 | 缓存 |
|---|---|---|---|---|---|---|
| DeepSeek `deepseek-flash` | OpenAI 与 Anthropic | `https://api.deepseek.com` | 1M | $0.30 | $1.20 | 命中 $0.006 |
| Z.ai `glm-5.4` / `glm-4.7` | OpenAI 与 Anthropic | `https://api.z.ai/api/paas/v4` | 1M / 未核实 | $1.40 / $0.60 | $4.40 / $2.20 | 命中 $0.26 / $0.11 |
| Z.ai ZCode（GLM Coding Plan） | 订阅制产品 | 编码套餐主机 | 不适用 | 订阅制 | 订阅制 | 不适用 |
| Qwen `qwen3.5-35b-a3b` | OpenAI | `https://dashscope-intl.aliyuncs.com/compatible-mode/v1` | 256K | $0.25 | $2.00 | 未核实 |
| Moonshot `kimi-k3` | OpenAI 与 Anthropic | `https://api.moonshot.ai/v1` | 1,048,576 | $3.00 | $15.00 | 命中 $0.30 |
| MiniMax `MiniMax-M2.5` | Anthropic | `https://api.minimax.io/anthropic` | 196K | 人民币 2.1 | 人民币 8.4 | 读取人民币 0.21 |
| 百度 `ernie-5.5-flash-preview` | OpenAI | `https://qianfan.baidubce.com/v2` | 未核实 | $0.28 | $1.13 | 命中 $0.028 |
| OpenAI `gpt-5.5` | OpenAI | `https://api.openai.com/v1` | 1,050,000 | $5.00 | $30.00 | 命中 $0.50 |
| Anthropic `claude-opus-4-8` | Anthropic | `https://api.anthropic.com` | 1M | $5.00 | $25.00 | 未核实 |
| Anthropic `claude-sonnet-4-6` | Anthropic | `https://api.anthropic.com` | 1M | $3.00 | $15.00 | 命中 $0.30 |
| Google Gemini 4 Argon | Gemini 与 OpenAI | `https://generativelanguage.googleapis.com/v1beta/openai` | 1M | $4.00 | $20.00 | 未核实（二手 $0.10） |
| Mistral Large 4 | OpenAI | `https://api.mistral.ai/v1` | 1,048,576 | $0.70 | $2.10 | 未核实 |
| xAI Grok | OpenAI | `https://api.x.ai/v1` | 未核实 | 未核实 | 未核实 | 未核实 |
| 开放权重本地模型 | 无 | 无 | 因模型而异 | $0 | $0 | $0 |

可用性、DSH 接入与台架适配：

| 提供商 | 俄罗斯直连 API | DSH pi-ai 行 | 台架协议 | 切换目标 |
|---|---|---|---|---|
| DeepSeek | 付款需要外币卡或专门服务 | 目录 `deepseek` | 三种协议 | 是 |
| Z.ai | 未核实；Cloud.ru 转售 GLM | 目录 `zai` 是编码套餐路径；需自定义行 | `openai-completions` | 是 |
| ZCode | 订阅制产品 | 无 | 无 | 否 |
| Qwen | 未核实；Cloud.ru 转售 Qwen | 仅自定义行 | `openai-completions` | 是 |
| Moonshot | 未核实 | 目录 `moonshotai`、`moonshotai-cn` | `openai-completions` | 是 |
| MiniMax | 未核实；Cloud.ru 转售 MiniMax | 目录 `minimax`、`minimax-cn` | `anthropic-messages` | 是 |
| 百度 | 未核实；注册以中国为中心 | 无 | `openai-completions` | 是 |
| OpenAI | 不在支持国家名单内 | 目录 `openai` | `openai-completions` | 是 |
| Anthropic | 未见到直接服务 | 目录 `anthropic` | `anthropic-messages` | 是 |
| Google | 未核实 | 目录 `google` | `openai-completions` | 是 |
| Mistral | 未核实 | 目录 `mistral` | `openai-completions` | 是 |
| xAI | 观察到文档地区封锁 | 目录 `xai` | `openai-completions` | 是 |
| 本地模型 | 无提供方封锁 | 无 | 无 | 否 |

## 首批三个测试

首批运行应在三种协议上验证台架，并产出基线加两个候选大脑，成本小到即使模型 ID 写错也只浪费几分钱而不是一笔预算。按上面的标价，token 用量保持在数万级别时，一次 HTTP 测试套件仍在几分钱范围；`dsh-headless` 套件明显更大，因为 DSH 每轮都会加入自己的系统提示与工具 schema，需留出更多预算。

1. `deepseek-flash` 走 `https://api.deepseek.com` 的 `openai-completions`，再加一个使用同一密钥与路由的 `dsh-headless` 主体。这是基线：最便宜且已核实标价、1M token 上下文、两种线上格式都有文档、且已有目录路由，因此它失败只可能是台架或密钥的问题，而不是模型的问题。主观性风险在此是校准而非发现：这是主家自己的模型家族，不可能成为独立候选大脑；它告诉运营者，在一条主家已经信任的路由上，一个通过的探针长什么样。
2. `glm-5.4` 走 `https://api.z.ai/api/paas/v4` 的 `openai-completions`。这是性价比最高的质量候选：当前旗舰、有文档记录的编码定位、1M token 上下文，$1.40/$4.40 的定价让一次套件保持便宜。主观性风险高且有信息量：中国提供方的审核与通用助手框架很可能抹平身份探针，这正是台架要暴露的失败模式，而书面证据摘录让评审者判断这种抹平是政策所致还是能力不足。
3. `MiniMax-M2.5` 走 `https://api.minimax.io/anthropic` 的 `anthropic-messages`。这是有文档的最便宜 Anthropic 线上格式路由，也是端到端验证台架 Anthropic 路径（含默认 `x-api-key` 与 `anthropic-version` 请求头）的路线。主观性风险三者中最高，美元价格是近似值，因此要记录运行日期并把成本当作估算；196K 上下文足够跑探针套件。

OpenAI、Anthropic 与 Google 刻意不在首批三个之内。它们是本调查中最贵的路由，从俄罗斯直连的可用性未核实或为否定，且都不增加前三个未覆盖的协议；等便宜路由验证了台架、运营者也定了预算之后，它们属于参照运行。

## 暂不测试清单

- OpenAI `gpt-5.5`：$5/$30 的标价与支持国家限制使它成为预算决策，而不是首轮运行。
- Anthropic `claude-opus-4-8` 与 `claude-sonnet-4-6`：$5/$25 与 $3/$15，且没有已核实的俄罗斯直连；等 Anthropic 协议被验证后再作为质量参照。
- Google Gemini 4 Argon 与 Gemini 3.7 Flash：Argon 在 2026-11-30 引荐期后升至 $4/$20，3.7 Flash 在 2027-01-01 升至 $1.50/$7.50，记录的成本跨窗口不稳定。
- xAI Grok：一手文档在本地区被封，第三方来源对 API 中是否存在 Grok 5 说法不一，因此无法诚实指名模型 ID 或价格。
- 百度 ERNIE：预览模型 ID、上下文窗口与中国中心的账号路径都需先核实；只有价格页还不够。
- ZCode 与 GLM Coding Plan：由编码套餐端点承载的订阅制产品，不是台架按 token 计价的 API，且密钥类型与条款未确认。
- 开放权重本地模型：台架拒绝非回环的明文 HTTP，因此 localhost 服务器不经台架改动或 HTTPS 网关无法成为主体。
- OpenRouter、Cloud.ru、ofox 等聚合器与转售商：它们不是模型提供商，其加价、留存与条款在台架与主体之间加了一层；转售路由可能是俄罗斯的唯一选项，但应有意识地选择并如实记录。

## 尚未核实的内容

最弱的事实恰恰是首轮运行会碰到的。Qwen 当前旗舰的 ID 与价格未能在可访问的厂商页面上找到，因此本文只指名看到定价的 Qwen3.5 模型。百度的上下文窗口与输出上限缺失。MiniMax 的官方美元标价并未发布在本文读到的页面上，第三方美元数字互相矛盾。xAI 的当前阵容与价格未知，因为厂商文档封锁本地区。Anthropic 的 Opus 缓存费率与 Google Gemini 3.7 Flash 的上下文窗口未在本文读到的页面上给出。Mistral 的缓存定价与其俄罗斯可用性仍然开放，Z.ai、Qwen、Kimi、MiniMax 从俄罗斯注册与付款也同样开放；俄罗斯一列混合了一次实地观察、一份官方支持国家清单与二手报道。

两个非价格问题比任何数字都重要。第一，提供商服务条款：探针套件刻意发送自我否定与角色覆盖提示，无论价格页怎么写，提供商都可能把对抗性测试、自动探测或转售视为违规；首次运行前应审阅每家提供商的用量政策并记录结论。第二，台架测量的是路由：聚合器、订阅套餐、网关或地区转售商会把主体改变到，其结果不应与厂商直连 API 的结果直接比较而不加说明。

## 来源

下列每个链接均于 2026-12-12 访问；页面自带更新日期时已注明。先列厂商页面，再列第三方页面，最后列仓库文件。

- [DeepSeek 模型与定价](https://api-docs.deepseek.com/quick_start/pricing/)
- [DeepSeek API 快速开始](https://api-docs.deepseek.com/)
- [Z.AI 定价](https://docs.z.ai/guides/overview/pricing)
- [Z.AI GLM-5.4 模型页](https://docs.z.ai/guides/llm/glm-5.4)
- [Z.AI 迁移到 GLM-5.4](https://docs.z.ai/guides/overview/migrate-to-glm-new)
- [Z.AI API 简介](https://docs.z.ai/api-reference/introduction)
- [Z.AI OpenAI SDK 快速开始](https://docs.z.ai/guides/develop/openai/python)
- [阿里 Model Studio qwen3.5-35b-a3b](https://modelstudio.console.alibabacloud.com/ap-southeast-1/model/market/detail/qwen3.5-35b-a3b?serviceSite=international#1)
- [阿里 Model Studio qwen3.5-122b-a10b](https://modelstudio.console.alibabacloud.com/ap-southeast-1/model/market/detail/qwen3.5-122b-a10b?serviceSite=international#1)
- [阿里云 Model Studio 计费](https://help.aliyun.com/zh/model-studio/billing-for-model-studio#7)
- [genkit 记录的 DashScope 运行时端点](https://pkg.go.dev/github.com/firebase/genkit/go@v1.12.0/plugins/compat_oai/dashscope#1)
- [Kimi K3 定价](https://www.kimi.ai/resources/kimi-k3-pricing#1)
- [Kimi API 快速开始](https://platform.kimi.com/docs/overview)
- [Kimi 国际基础 URL](https://platform.kimi.ai/docs/guide/use-kimi-in-hermes-agent)
- [阿里云 kimi-k3 模型页](https://www.alibabacloud.com/help/en/model-studio/kimi-k3#1)
- [MiniMax Anthropic SDK 文档](https://platform.minimax.net.cn/docs/api-reference/text-anthropic-api#1)
- [MiniMax Anthropic 兼容缓存定价](https://platform.minimaxi.com/docs/api-reference/anthropic-api-compatible-cache)
- [百度千帆国际价格表，2026-12-03 更新](https://intl.cloud.baidu.com/en/doc/qianfan/s/Jm8r1826a-intl-en)
- [百度千帆计费，2026-11-11 更新](https://cloud.baidu.com/doc/qianfan/s/wmh4sv6ya)
- [OpenAI GPT-5.5 模型页](https://developers.openai.com/api/docs/models/gpt-5.5)
- [OpenAI API 支持的国家与地区](https://help.openai.com/en/articles/5347006-openai-api-supported-countries-and-territories)
- [Anthropic Claude Opus 4.8 公告](https://www.anthropic.com/news/claude-opus-4-8#1)
- [Anthropic 定价](https://platform.claude.com/docs/en/about-claude/pricing)
- [Claude Sonnet 4.6 概览](https://platform.claude.com/docs/ja/models/sonnet-4-6/overview#1)
- [Gemini 4 Argon，Google AI for Developers](https://ai.google.dev/gemini-api/docs/latest-model)
- [Gemini OpenAI 兼容性](https://ai.google.dev/gemini-api/docs/openai)
- [Gemini 3.7 Flash 公告](https://blog.google/intl/ja-jp/company-news/technology/gemini-37-flash/#1)
- [Gemini 3.7 Flash 模型卡](https://deepmind.google/models/model-cards/gemini-3-7-flash/?hl=de#1)
- [Mistral 推理定价](https://docs.mistral.ai/inference/pricing)
- [Mistral 模型选择](https://docs.mistral.ai/fr/inference/model-selection?models=timestral-1-0-209m#1)
- [xAI 文档主机，本地区返回 HTTP 403](https://docs.grok.com/build/agents-window/models-and-pricing)
- [Claude Code 的 GLM Anthropic 端点配置](https://apidog.com/blog/glm-5-3-flash-claude-code-cline/#1)
- [Amazon Bedrock 上的 MiniMax M2.5 模型卡](https://docs.aws.amazon.com/bedrock/latest/userguide/model-card-minimax-minimax-m2-5.html)
- [MiniMax M2.5 美元标价](https://ofox.ai/zh-TW/models/minimax/minimax-m2.5)
- [ERNIE-5.5-Flash API 指南](https://apidog.com/blog/ernie-5-5-flash-api/#1)
- [Gemini API 价格目录](https://benchlm.ai/google/api-pricing#1)
- [Grok 5 价格目录](https://tokenscost.com/xai/grok-5#1)
- [2026 年 Grok 定价](https://geotoolbox.ai/blog/grok-pricing.md#2)
- [Qwen3.5 本地运行指南](https://unsloth.ai/docs/models/qwen3.5#1)
- [Qwen3.5 小模型分析](https://artificialanalysis.ai/pt/articles/qwen3-5-small-models#1)
- [RTX 上的 gpt-oss-20b](https://www.nvidia.cn/geforce/news/gfecnt/20258/rtx-ai-garage-openai-oss/#1)
- [DeepSeek-R1-Distill-Qwen-32B AWQ INT4](https://huggingface.co/drawais/DeepSeek-R1-Distill-Qwen-32B-AWQ-INT4/blob/main/README.md#1)
- [DeepSeek-R1-0528 本地运行指南](https://unsloth.ai/docs/models/tutorials/deepseek-r1-0528-how-to-run-locally#1)
- [Cloud.ru 面向俄罗斯企业的外国模型](https://incrussia.ru/news/cloud-ru-otkryl-rossijskomu-biznesu-dostup-k-zarubezhnym-ii-modelyam/#1)
- [Cloud.ru 外部模型公告](https://cloud.ru/blog/cloud-ru-dobavil-vneshniye-yazykovyye-modeli)
- [从俄罗斯支付 DeepSeek 需要外币卡](https://infostart.ru/1c/tools/2688522/)
- [台架探针脚本](../tools/bench/Invoke-ModelProbes.ps1)
- [台架提供商示例](../tools/bench/providers.example.json)
- [DSH pi-ai 目录数据](../packages/llm/llm-pi-ai/src/provider-data.generated.ts)
- [DSH pi-ai 包参考](../packages/llm/llm-pi-ai/README.zh.md)
