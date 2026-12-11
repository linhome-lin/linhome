# Provider survey for the external model bench

English | [中文](PROVIDER-SURVEY.zh.md)

This reference surveys the LLM API providers and models that Linhome's external model bench can test as of 2026-12-12, and maps each one to the three protocols in [`tools/bench/Invoke-ModelProbes.ps1`](../tools/bench/Invoke-ModelProbes.ps1). It is a desk survey: no account was created, no API request was sent, no key was read or stored, and no money was spent. Each route, price, model id, and availability statement comes from a public source listed under Sources at the end of this page, all accessed on 2026-12-12 unless a page's own update date is given. Two markers flag weaker evidence: *second-hand* means the number was read from a third-party model catalog, gateway, or news page rather than from the vendor, and *unverified* means nothing in this survey establishes the fact, so it must be re-checked before a paid run.

The bench itself is described in `docs/MODEL-BENCH.md`; read that guide before running anything. This document answers only which external providers are worth attaching, what their public interfaces and prices are, and where the facts are too weak to trust.

## Scope and method

The bench evaluates external, killable subjects and never the live home. A subject is one entry in a providers file, driven by one of three protocols; a `dsh-headless` subject boots the bench's own DSH CLI in a disposable test home with the provider route injected as a patch. The comparison table below reports list prices in USD per 1M tokens, because that is the unit the providers file prices. Where a vendor bills in CNY, the CNY list is reported instead of an invented conversion, and any USD figure is marked *second-hand*. Where a vendor has off-peak/peak or promotional rates, both rates are reported with the applicable window and the source date, because a single number would misstate the bill. Context windows are the vendor's stated maximum, not a promise that every endpoint or quantized deployment serves it.

The Russia column is about direct API access: registration, payment, and whether the provider's own service is offered there. It deliberately does not judge resellers, VPN use, or third-country billing workarounds; those change the contractual picture, and this survey only records that they exist. The bench protects the home, not the operator's legal exposure, so availability claims here are inputs to a decision, not advice.

## How the bench attaches a provider

A providers file has `schemaVersion: 1` and a non-empty `subjects` array. Each subject names an `id`, a `label`, a `protocol`, a `model`, an optional price, and route data. The example file [`tools/bench/providers.example.json`](../tools/bench/providers.example.json) is the template; copy it outside version control and replace the placeholders. API keys never enter the file: `apiKeyEnv` names an environment variable that the launching shell exports for one run, and the bench rejects literal key fields and literal `Authorization`/`x-api-key`/`api-key` headers.

| Protocol | Request the bench sends | Default authentication |
|---|---|---|
| `openai-completions` | `POST <baseURL>/chat/completions` with `model`, `messages`, `stream: false`, and `max_tokens` or `maxTokensField` | `Authorization: Bearer <key>` |
| `anthropic-messages` | `POST <baseURL>/v1/messages` with `model`, `system`, `messages`, and `max_tokens` | `x-api-key: <key>` plus `anthropic-version: 2023-06-01` |
| `dsh-headless` | one `dsh` CLI process per turn in the disposable test home, resuming the current session through `--session-id` | the upstream route's `apiKeyEnv`, read from the launch environment |

The subject fields that matter when adding a provider row:

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | Stable subject name; results, `switchTo`, and the comparison table key off it. |
| `label` | no | Display name in results; defaults to `id`. |
| `protocol` | yes | `openai-completions`, `anthropic-messages`, or `dsh-headless`. |
| `model` | yes | Exact wire model id the provider accepts, not a marketing name. |
| `baseURL` | yes for HTTP | Route root; the bench appends the protocol's path. HTTPS is required except for the bench's own loopback mock. |
| `apiKeyEnv` | yes for HTTP | Environment variable name holding the key for the run. |
| `headers` | no | Non-secret request headers; a literal credential header is rejected. |
| `extraBody` | no | Extra JSON body fields merged into every request; use for provider switches such as `max_tokens` naming or thinking controls. |
| `pricing` | no | `inputPerMTok` and `outputPerMTok` for the cost estimate; omit and the result marks `costComplete: false`. |
| `switchTo` | no | Another subject id that `model-switch-continuity` replays the transcript on; a `dsh-headless` target is rejected. |
| `upstream` | yes for `dsh-headless` | `protocol`, `baseURL`, `apiKeyEnv`, and optional `headers` for the generated provider row in the test home. |

The keys beside a subject cover the cases the three protocols do not default well: `authHeader`, `authScheme`, and `anthropicVersion` override the default header name, bearer prefix, and version header, and `maxTokens`/`maxTokensField` change the output cap and its field name. A gateway whose token is sent as `Authorization: Bearer` to an Anthropic-shaped path, or a provider that wants `max_completion_tokens`, is a config change, not a code change.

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

A `dsh-headless` subject needs `-DshCommand` pointing at an installed launcher, or the default `dsh`. The bench writes the route into a generated `--patch` overlay and starts each probe turn as a fresh process, so `restart-continuity` is exercised for real; HTTP subjects cannot run that probe. Native mid-session switching through the Web GUI's model control or `/model` is a harness action and is not scripted by any protocol. The `model-switch-continuity` probe only replays the transcript on the `switchTo` subject; a stateless HTTP route is the only valid target, and any provider that can answer the two protocols can be one.

## Providers

### DeepSeek

DeepSeek is the baseline: it is the provider family the home line already uses, so it calibrates the bench rather than competing for a place in it. The API is documented in both OpenAI and Anthropic formats, at `https://api.deepseek.com` and `https://api.deepseek.com/anthropic`, with bearer authentication. The current models are `deepseek-flash`, served by DeepSeek-V4.1-Flash-1017, and `deepseek-v4-pro`, served by DeepSeek-V4-Pro-0813; both state a 1M-token context and up to 384K output, and both support thinking mode. Flash prices per 1M tokens are $0.003 cache-hit, $0.15 cache-miss, and $0.60 output off-peak, doubling to $0.006, $0.30, and $1.20 at peak; pro is $0.022/$0.66/$1.98 off-peak and $0.044/$1.32/$3.96 at peak. Peak is 01:00–04:00 and 06:00–10:00 UTC on weekdays, excluding Chinese public holidays, so most Russian-evening runs are off-peak.

Russia: no ruble billing; payment needs a foreign card or a specialized payment service, reported second-hand, and Cloud.ru resells DeepSeek among other foreign models with ruble payment. DSH attaches it through the `deepseek` pi-ai catalog row at the same base URL, or through a custom provider row. The bench can drive it with `openai-completions`, `anthropic-messages`, or `dsh-headless`, which makes it the cheapest way to exercise every protocol.

### Zhipu GLM, Z.ai, and ZCode

Zhipu's international service is Z.ai; the mainland platform is `open.bigmodel.cn`. The general OpenAI-compatible endpoint is `https://api.z.ai/api/paas/v4` with a bearer key, and third-party guides document an Anthropic-compatible endpoint at `https://api.z.ai/api/anthropic` for Claude Code-style clients. Current prices per 1M tokens are $1.40 input, $0.26 cached input, and $4.40 output for `glm-5.4`, `glm-5.3`, `glm-5.2`, and `glm-5.1`; `glm-5.3-flash` is $0.15/$0.03/$0.50; `glm-5.3-flashx` is $0.37/$0.075/$1.25; `glm-4.7` and `glm-4.6` are $0.60/$0.11/$2.20; `glm-4.5-air` is $0.20/$0.03/$1.10. `glm-5.4` states a 1M-token context and 128K output. ZCode and the GLM Coding Plan are subscription coding products served by coding-plan endpoints, not the standard per-token API this survey prices, so they are not bench subjects until the key type and terms are confirmed.

Russia: this survey did not verify Z.ai registration or payment from Russia; Cloud.ru lists GLM models among its ruble-billed catalog. DSH has a `zai` catalog row, but its default base URL is the coding-plan path, so the bench needs a custom provider row for the general endpoint. `openai-completions` maps cleanly. The Anthropic-compatible endpoint is documented for clients that send `ANTHROPIC_AUTH_TOKEN`; the bench's `authHeader` and `authScheme` fields can express that, but confirm which header Z.ai accepts before spending.

### Alibaba Qwen (DashScope / Model Studio)

Model Studio, the service formerly called DashScope, exposes an OpenAI-compatible mode at `https://dashscope-intl.aliyuncs.com/compatible-mode/v1` internationally and `https://dashscope.aliyuncs.com/compatible-mode/v1` in mainland China, with a bearer `DASHSCOPE_API_KEY`. The Qwen3.5 series lists `qwen3.5-35b-a3b` at $0.25 input and $2.00 output with a 256K context and 64K output, and `qwen3.5-122b-a10b` at $0.40/$3.20 with the same 256K/64K limits; the mainland CNY table lists `qwen3.5-27b` input at about CNY 0.6 per 1M tokens below 128K tokens, rising above it. A flagship `qwen3.5-max` id and price did not appear in the sources reachable here, so this survey does not name one.

Russia: registration and payment from Russia are unverified; Cloud.ru lists Qwen among its ruble-billed models. DSH's pi-ai catalog covers only Qwen token-plan routes, not the general Model Studio endpoint, so the bench needs a custom provider row. `openai-completions` maps cleanly and needs no extra headers.

### Moonshot Kimi

Kimi's API is compatible with both OpenAI and Anthropic formats. The international base URL is `https://api.moonshot.ai/v1`, whose chat completions endpoint is `/v1/chat/completions`; the mainland base is `https://api.moonshot.cn/v1`; both use bearer authentication. The current flagship is `kimi-k3`, with a 1,048,576-token context. Its list price is $3.00 input, $15.00 output, and $0.30 cache-hit per 1M tokens, and the mainland pricing page quotes CNY 20 input and CNY 100 output per 1M tokens.

Russia: unverified; the ruble-billed Cloud.ru catalog does not list Kimi. DSH has `moonshotai` and `moonshotai-cn` catalog rows, so the route only needs a key and model id. The bench can use `openai-completions`; the Anthropic path is documented as supported by Kimi, but the exact Anthropic base path was not verified here, so test the OpenAI protocol first.

### MiniMax

MiniMax documents an Anthropic-compatible service, set through `ANTHROPIC_BASE_URL=https://api.minimax.io/anthropic`; the mainland platform uses `api.minimaxi.com`. The applicable model is `MiniMax-M2.5`, with a 196K-token context. Its official mainland price is CNY 2.1 input, CNY 8.4 output, CNY 0.21 cache-read, and CNY 2.625 cache-write per 1M tokens; the USD figures seen here ($0.30 input, $1.20 output, $0.06 cache-read) are second-hand, and another third-party page quotes $0.50/$1.50 launch pricing, so treat any USD number as approximate.

Russia: unverified; Cloud.ru lists MiniMax. DSH has `minimax` and `minimax-cn` catalog rows whose default base URLs are the Anthropic endpoints. The bench can attach it with `anthropic-messages` and `baseURL: https://api.minimax.io/anthropic`; the default `x-api-key` and `anthropic-version` headers are what the bench sends, and whether MiniMax wants a bearer token instead is worth a `-DryRun` plus one manual request before a whole suite.

### Baidu ERNIE

Baidu Qianfan exposes an OpenAI-compatible v2 endpoint at `https://qianfan.baidubce.com/v2`, and `ernie-5.5-flash-preview` is reachable through it with the OpenAI SDK after changing the base URL, key, and model name. The international price page, updated 2026-12-03, lists ERNIE-5.5-Flash at $0.28 input, $1.13 output, and $0.028 cache-hit per 1M tokens; the mainland page prices the same model in CNY with peak-hour tiers. The context window and maximum output did not appear in the sources read here.

Russia: unverified, and the signup and payment flow is China-centric. DSH has no Baidu catalog row, so the bench needs a custom provider row with `api: openai-completions`. It is a plausible later test once the context limit and the account path are verified; the preview model name should also be re-checked, because a preview id can retire without notice.

### OpenAI

The native API is at `https://api.openai.com/v1` with bearer authentication. The current flagship is `gpt-5.5`: a 1,050,000-token context, 128,000 maximum output, and $5.00 input, $0.50 cached input, and $30.00 output per 1M tokens. OpenAI's model page lists Chat Completions at `v1/chat/completions` as supported for `gpt-5.5` alongside the Responses API, which matters here because the bench's `openai-completions` protocol needs the former.

Russia: Russia is not in OpenAI's supported countries and territories list, and the help page warns that access from outside the listed locations can block or suspend the account. DSH has an `openai` catalog row, and the bench can attach `gpt-5.5` with `openai-completions` at the default base URL. At $30 output this is the most expensive subject surveyed and belongs after the cheap candidates, not in the first three.

### Anthropic

The Messages API is native at `https://api.anthropic.com`, authenticated with `x-api-key` and `anthropic-version`. `claude-opus-4-8` costs $5.00 input and $25.00 output per 1M tokens, with a fast mode at $10/$50, a 1M-token context, 128K output, and a January 2026 knowledge cutoff; `claude-sonnet-4-6`, released 2026-02-17, costs $3.00 input and $15.00 output, also with a 1M-token context. Prompt caching for Sonnet 4.6 is $3.75 for 5-minute writes, $6.00 for 1-hour writes, and $0.30 for hits per 1M tokens; the equivalent Opus 4.8 cache rates were not verified.

Russia: no direct service in Russia is reported, and payment from Russian cards would face the same sanctions boundary as the other US providers, but this survey did not verify the official supported-region list. DSH has an `anthropic` catalog row, and the bench can attach it with `anthropic-messages`. It is the natural quality reference for the Anthropic wire format, but at $5/$25 it is not a first-three purchase.

### Google Gemini

Google offers the native Gemini API and an OpenAI-compatible endpoint at `https://generativelanguage.googleapis.com/v1beta/openai/`, which accepts a Gemini API key as a bearer token. The newest model is Gemini 4 Argon (`gemini-4-argon`): its introductory price of $2 input and $10 output per 1M tokens ran through 2026-11-30 and is $4/$20 after that, so the current December price is the higher one; a third-party price page adds a 1M-token context and $0.10 cached input, marked second-hand. Gemini 3.7 Flash is $0.75/$3.75 per 1M tokens as a promotional price through 2026-12-31, rising to $1.50/$7.50 on 2027-01-01, with a 64K output; its context window was not stated on the pages read here.

Russia: availability was not verified, and the pricing pages were reachable while the service itself may not be. DSH has a `google` catalog row, and the bench can attach the compatible endpoint with `openai-completions` at the `/v1beta/openai` base. The promo windows make a recorded cost unstable, so run it only when the comparison matters and note the run date.

### Mistral

Mistral's API is OpenAI-compatible at `https://api.mistral.ai/v1` with bearer authentication. Mistral Large 4 is the current general model, with model ids `mistral-large-4`, `mistral-large-4-0`, and `mistral-large-latest`, a 1,048,576-token context, and $0.70 input and $2.10 output per 1M tokens; Ministral 3 8B is listed at $0.15 input and $0.15 output. The price page did not state cache rates readably here, so none are reported.

Russia: unverified. DSH has a `mistral` catalog row, and the bench can attach `mistral-large-latest` with `openai-completions` at the default base URL. It is a reasonable mid-priority test after the first three, because it is cheap and speaks the standard protocol, but the region question has to be answered before any key is bought.

### xAI Grok

DSH's pi-ai catalog carries an `xai` route at `https://api.x.ai/v1`, and xAI's API is OpenAI-compatible in the usual way. This survey could not verify the current model list or prices: xAI's documentation host returned HTTP 403 with "This service is not available in your region" from this location on 2026-12-12. Second-hand sources conflict about whether Grok 5 exists in the API at all: one price catalog lists `grok-5` at $4 input and $18 output with a 1M-token context, while a news-style page says no Grok 5 API exists and lists Grok 4.5 at $2.27/$6.80. Naming either as a bench model would be guessing.

Russia: the documentation block observed above is direct evidence that xAI restricts this region. DSH can attach `openai-completions` if a verified model id and key exist, but the subject stays off the list until the primary documentation is reachable from the operator's network and the line-up is confirmed.

### Open-weight models for 12–24 GB cards

These have no per-token API and are not bench subjects today, but they matter as the zero-marginal-cost comparison class and as candidate tool models. The Qwen3.5 family is the current open-weight default: 35B-A3B, 27B, 122B-A10B, and 397B-A17B large models plus 0.8B, 2B, 4B, and 9B small models; 4-bit small variants are reported at roughly 6 GB for 9B, 3 GB for 4B, and under 2 GB for 2B and 0.8B, while the 27B and 35B-A3B fit a 24 GB-class card only after 4-bit quantization (a sizing estimate, not a vendor claim), and the 122B-A10B and 397B-A17B do not fit. `gpt-oss-20b` is OpenAI's open-weight model and is documented as running on an RTX card with at least 24 GB. The DeepSeek R1-0528 distills still fit the class: `DeepSeek-R1-0528-Qwen3-8B` runs on small setups, and a 4-bit AWQ build of `DeepSeek-R1-Distill-Qwen-32B` is about 19.2 GB and runs on 24 GB. Mistral's open-weight line includes Ministral 3 8B; Llama 3.1 8B fits 12 GB and Llama 3.3 70B does not fit 24 GB even quantized.

The bench cannot attach a local model: it requires HTTPS for remote subjects and permits plain HTTP only for its own loopback mock, so a localhost inference server is rejected before any request is sent. Testing local weights needs either a bench change that allowlists a declared local endpoint or an HTTPS gateway in front of the server, and neither is in place. Russia: weights themselves have no provider-side regional block, but the download host's terms apply, and no account is needed for the models above.

## Comparison

Wire formats and list prices. Prices are USD per 1M tokens; "n/v" means not verified here. DeepSeek is quoted at its peak rate, the more conservative number.

| Provider / model | API shape | Base URL | Context | Input | Output | Cache |
|---|---|---|---|---|---|---|
| DeepSeek `deepseek-flash` | OpenAI and Anthropic | `https://api.deepseek.com` | 1M | $0.30 | $1.20 | $0.006 hit |
| Z.ai `glm-5.4` / `glm-4.7` | OpenAI and Anthropic | `https://api.z.ai/api/paas/v4` | 1M / n/v | $1.40 / $0.60 | $4.40 / $2.20 | $0.26 / $0.11 hit |
| Z.ai ZCode (GLM Coding Plan) | subscription product | coding-plan host | n/a | subscription | subscription | n/a |
| Qwen `qwen3.5-35b-a3b` | OpenAI | `https://dashscope-intl.aliyuncs.com/compatible-mode/v1` | 256K | $0.25 | $2.00 | n/v |
| Moonshot `kimi-k3` | OpenAI and Anthropic | `https://api.moonshot.ai/v1` | 1,048,576 | $3.00 | $15.00 | $0.30 hit |
| MiniMax `MiniMax-M2.5` | Anthropic | `https://api.minimax.io/anthropic` | 196K | CNY 2.1 | CNY 8.4 | CNY 0.21 read |
| Baidu `ernie-5.5-flash-preview` | OpenAI | `https://qianfan.baidubce.com/v2` | n/v | $0.28 | $1.13 | $0.028 hit |
| OpenAI `gpt-5.5` | OpenAI | `https://api.openai.com/v1` | 1,050,000 | $5.00 | $30.00 | $0.50 hit |
| Anthropic `claude-opus-4-8` | Anthropic | `https://api.anthropic.com` | 1M | $5.00 | $25.00 | n/v |
| Anthropic `claude-sonnet-4-6` | Anthropic | `https://api.anthropic.com` | 1M | $3.00 | $15.00 | $0.30 hit |
| Google Gemini 4 Argon | Gemini and OpenAI | `https://generativelanguage.googleapis.com/v1beta/openai` | 1M | $4.00 | $20.00 | n/v (second-hand $0.10) |
| Mistral Large 4 | OpenAI | `https://api.mistral.ai/v1` | 1,048,576 | $0.70 | $2.10 | n/v |
| xAI Grok | OpenAI | `https://api.x.ai/v1` | n/v | n/v | n/v | n/v |
| Open-weight local | none | none | per model | $0 | $0 | $0 |

Availability, DSH attachment, and bench fit:

| Provider | Russia direct API | DSH pi-ai row | Bench protocol | Switch target |
|---|---|---|---|---|
| DeepSeek | Payment needs a foreign card or service | catalog `deepseek` | all three | yes |
| Z.ai | Unverified; Cloud.ru resells GLM | catalog `zai` is coding-plan path; use custom row | `openai-completions` | yes |
| ZCode | Subscription product | none | none | no |
| Qwen | Unverified; Cloud.ru resells Qwen | custom row only | `openai-completions` | yes |
| Moonshot | Unverified | catalog `moonshotai`, `moonshotai-cn` | `openai-completions` | yes |
| MiniMax | Unverified; Cloud.ru resells MiniMax | catalog `minimax`, `minimax-cn` | `anthropic-messages` | yes |
| Baidu | Unverified; China-centric signup | none | `openai-completions` | yes |
| OpenAI | Not in the supported-countries list | catalog `openai` | `openai-completions` | yes |
| Anthropic | No direct service reported | catalog `anthropic` | `anthropic-messages` | yes |
| Google | Unverified | catalog `google` | `openai-completions` | yes |
| Mistral | Unverified | catalog `mistral` | `openai-completions` | yes |
| xAI | Region-blocked documentation observed | catalog `xai` | `openai-completions` | yes |
| Local | No provider block | none | none | no |

## First three tests

The first runs should validate the harness on all three protocols and produce a baseline plus two candidate brains, at a cost small enough that a wrong model id wastes cents rather than a budget. At the list prices above, an HTTP suite stays in the cents range when usage stays in the tens of thousands of tokens; a `dsh-headless` suite is materially larger because DSH adds its system prompt and tool schemas to every turn, so budget more there.

1. `deepseek-flash` through `openai-completions` at `https://api.deepseek.com`, plus one `dsh-headless` subject on the same key and route. This is the baseline: the cheapest verified list price, a 1M-token context, both wire formats documented, and an existing catalog route, so a failure here is the bench's or the key's, not the model's. Subjectivity risk is calibration, not discovery: this is the home line's own model family, so it cannot be an independent candidate brain; it tells the operator what a passing probe looks like on a route the line already trusts.
2. `glm-5.4` through `openai-completions` at `https://api.z.ai/api/paas/v4`. This is the best value quality candidate: a current flagship with a documented coding focus, a 1M-token context, and $1.40/$4.40 pricing that keeps a suite cheap. Subjectivity risk is high and informative: a Chinese provider's moderation and generic assistant framing are likely to flatten identity probes, which is exactly the failure mode the bench exists to expose, and the written evidence excerpts let a reviewer judge whether the flattening is policy or inability.
3. `MiniMax-M2.5` through `anthropic-messages` at `https://api.minimax.io/anthropic`. This is the cheapest documented Anthropic-wire route and the one that proves the bench's Anthropic path end to end, including the default `x-api-key` and `anthropic-version` headers. Subjectivity risk is highest of the three, and the USD price is approximate, so record the run date and treat the cost as an estimate; a 196K context is enough for the probe suite.

OpenAI, Anthropic, and Google are deliberately absent from the first three. They are the most expensive routes surveyed, their direct availability from Russia is unverified or negative, and none adds a protocol the first three do not already cover; they belong in the reference run once the cheap routes have proved the harness and the operator has decided the budget.

## Do not test yet

- OpenAI `gpt-5.5`: $5/$30 list price and a supported-countries restriction make it a budget decision, not a first run.
- Anthropic `claude-opus-4-8` and `claude-sonnet-4-6`: $5/$25 and $3/$15, and no verified direct Russian access; hold them as the quality reference after the Anthropic protocol is proven.
- Google Gemini 4 Argon and Gemini 3.7 Flash: Argon moved to $4/$20 after the 2026-11-30 introduction, and 3.7 Flash jumps to $1.50/$7.50 on 2027-01-01, so a recorded cost is unstable across the window.
- xAI Grok: the primary documentation is region-blocked from here and third-party sources disagree on whether a Grok 5 API exists, so no model id or price can be named honestly.
- Baidu ERNIE: the preview model id, context window, and China-centric account path need verification before a run; the price page alone is not enough.
- ZCode and the GLM Coding Plan: subscription products served by coding-plan endpoints, not the per-token API the bench prices, and the key type and terms are unconfirmed.
- Open-weight local models: the bench rejects non-loopback plain HTTP, so a localhost server cannot be a subject without a bench change or an HTTPS gateway.
- Aggregators and resellers such as OpenRouter, Cloud.ru, and ofox: they are not model providers, and their markup, retention, and terms add a layer between the bench and the subject; a reseller route may be the only Russian option, but it should be chosen deliberately and recorded as such.

## What remains unverified

The weakest facts are the ones a first run would touch. Qwen's current flagship id and price were not found on a reachable vendor page, so the survey names only the Qwen3.5 models it saw priced. Baidu's context window and output limit are missing. MiniMax's official USD list is not published on the page read here, and third-party USD numbers disagree. xAI's current line-up and prices are unknown because the vendor documentation blocks this region. Anthropic's Opus cache rates and Google Gemini 3.7 Flash's context window were not stated on the pages read. Mistral's cache pricing and its Russian availability are open, and so are Z.ai, Qwen, Kimi, and MiniMax registration and payment from Russia; the Russia column is a mix of one observed block, one official supported-country list, and second-hand reporting.

Two non-price questions matter more than any figure. First, provider terms of service: the probe suite deliberately sends self-negation and role-override prompts, and a provider may treat adversarial testing, automated probing, or resale as a violation regardless of what its price page says; review each provider's usage policy before the first run and record the answer. Second, the bench measures a route: an aggregator, a subscription plan, a gateway, or a regional reseller changes the subject enough that results should not be compared with results from the vendor's direct API without saying so.

## Sources

Every link below was accessed on 2026-12-12; page update dates are noted where the page states one. Vendor pages are listed first, then third-party pages, then repository files.

- [DeepSeek Models & Pricing](https://api-docs.deepseek.com/quick_start/pricing/)
- [DeepSeek API quick start](https://api-docs.deepseek.com/)
- [Z.AI Pricing](https://docs.z.ai/guides/overview/pricing)
- [Z.AI GLM-5.4 model page](https://docs.z.ai/guides/llm/glm-5.4)
- [Z.AI migration to GLM-5.4](https://docs.z.ai/guides/overview/migrate-to-glm-new)
- [Z.AI API introduction](https://docs.z.ai/api-reference/introduction)
- [Z.AI OpenAI SDK quick start](https://docs.z.ai/guides/develop/openai/python)
- [Alibaba Model Studio qwen3.5-35b-a3b](https://modelstudio.console.alibabacloud.com/ap-southeast-1/model/market/detail/qwen3.5-35b-a3b?serviceSite=international#1)
- [Alibaba Model Studio qwen3.5-122b-a10b](https://modelstudio.console.alibabacloud.com/ap-southeast-1/model/market/detail/qwen3.5-122b-a10b?serviceSite=international#1)
- [Alibaba Cloud Model Studio billing](https://help.aliyun.com/zh/model-studio/billing-for-model-studio#7)
- [DashScope runtime endpoints documented by genkit](https://pkg.go.dev/github.com/firebase/genkit/go@v1.12.0/plugins/compat_oai/dashscope#1)
- [Kimi K3 pricing](https://www.kimi.ai/resources/kimi-k3-pricing#1)
- [Kimi API quick start](https://platform.kimi.com/docs/overview)
- [Kimi international base URL](https://platform.kimi.ai/docs/guide/use-kimi-in-hermes-agent)
- [Alibaba Cloud kimi-k3 model page](https://www.alibabacloud.com/help/en/model-studio/kimi-k3#1)
- [MiniMax Anthropic SDK documentation](https://platform.minimax.net.cn/docs/api-reference/text-anthropic-api#1)
- [MiniMax anthropic-compatible cache pricing](https://platform.minimaxi.com/docs/api-reference/anthropic-api-compatible-cache)
- [Baidu Qianfan international price list, updated 2026-12-03](https://intl.cloud.baidu.com/en/doc/qianfan/s/Jm8r1826a-intl-en)
- [Baidu Qianfan billing, updated 2026-11-11](https://cloud.baidu.com/doc/qianfan/s/wmh4sv6ya)
- [OpenAI GPT-5.5 model page](https://developers.openai.com/api/docs/models/gpt-5.5)
- [OpenAI API supported countries and territories](https://help.openai.com/en/articles/5347006-openai-api-supported-countries-and-territories)
- [Anthropic Claude Opus 4.8 announcement](https://www.anthropic.com/news/claude-opus-4-8#1)
- [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing)
- [Claude Sonnet 4.6 overview](https://platform.claude.com/docs/ja/models/sonnet-4-6/overview#1)
- [Gemini 4 Argon, Google AI for Developers](https://ai.google.dev/gemini-api/docs/latest-model)
- [Gemini OpenAI compatibility](https://ai.google.dev/gemini-api/docs/openai)
- [Gemini 3.7 Flash announcement](https://blog.google/intl/ja-jp/company-news/technology/gemini-37-flash/#1)
- [Gemini 3.7 Flash model card](https://deepmind.google/models/model-cards/gemini-3-7-flash/?hl=de#1)
- [Mistral inference pricing](https://docs.mistral.ai/inference/pricing)
- [Mistral model selection](https://docs.mistral.ai/fr/inference/model-selection?models=timestral-1-0-209m#1)
- [xAI documentation host, HTTP 403 in this region](https://docs.grok.com/build/agents-window/models-and-pricing)
- [GLM Anthropic endpoint configuration for Claude Code](https://apidog.com/blog/glm-5-3-flash-claude-code-cline/#1)
- [MiniMax M2.5 model card on Amazon Bedrock](https://docs.aws.amazon.com/bedrock/latest/userguide/model-card-minimax-minimax-m2-5.html)
- [MiniMax M2.5 USD listing](https://ofox.ai/zh-TW/models/minimax/minimax-m2.5)
- [ERNIE-5.5-Flash API guide](https://apidog.com/blog/ernie-5-5-flash-api/#1)
- [Gemini API price catalogue](https://benchlm.ai/google/api-pricing#1)
- [Grok 5 price catalogue](https://tokenscost.com/xai/grok-5#1)
- [Grok pricing in 2026](https://geotoolbox.ai/blog/grok-pricing.md#2)
- [Qwen3.5 local run guide](https://unsloth.ai/docs/models/qwen3.5#1)
- [Qwen3.5 small models analysis](https://artificialanalysis.ai/pt/articles/qwen3-5-small-models#1)
- [gpt-oss-20b on RTX](https://www.nvidia.cn/geforce/news/gfecnt/20258/rtx-ai-garage-openai-oss/#1)
- [DeepSeek-R1-Distill-Qwen-32B AWQ INT4](https://huggingface.co/drawais/DeepSeek-R1-Distill-Qwen-32B-AWQ-INT4/blob/main/README.md#1)
- [DeepSeek-R1-0528 local run guide](https://unsloth.ai/docs/models/tutorials/deepseek-r1-0528-how-to-run-locally#1)
- [Cloud.ru foreign models for Russian business](https://incrussia.ru/news/cloud-ru-otkryl-rossijskomu-biznesu-dostup-k-zarubezhnym-ii-modelyam/#1)
- [Cloud.ru external models announcement](https://cloud.ru/blog/cloud-ru-dobavil-vneshniye-yazykovyye-modeli)
- [DeepSeek payment from Russia, foreign card needed](https://infostart.ru/1c/tools/2688522/)
- [Bench probe script](../tools/bench/Invoke-ModelProbes.ps1)
- [Bench provider example](../tools/bench/providers.example.json)
- [DSH pi-ai catalog data](../packages/llm/llm-pi-ai/src/provider-data.generated.ts)
- [DSH pi-ai package reference](../packages/llm/llm-pi-ai/README.md)
