+++
title = "GPT-6.3 Astra：新特性与 XAI / YAI / XSI Router 接入指南"
description = "GPT-6.3 Astra 是 OpenAI 新的旗舰模型：编程与网页设计更强，原生理解音频和视频，新增 persistent 模式，API 价格与 GPT-6.2 Astra 相同。本文介绍主要变化，并给出通过 XAI、YAI、XSI Router 在 Codex 和 API 中使用它的配置。"
draft = false
date = 2026-12-11T00:00:00+00:00
updated = 2026-12-11T00:00:00+00:00
[extra]
image = "/images/gpt-6.3-astra.jpg"
author = "XSI 技术团队"
+++

{{ <image src="/images/gpt-6.3-astra.jpg" alt="深蓝星空中由光点组成的弧形星带，上方写着 GPT-6.3，下方写着 Astra" /> }}

2026 年 12 月 11 日，OpenAI 发布了 GPT-6.3 Astra（`gpt-6.3-astra`）。这是 OpenAI 新的旗舰模型，面向复杂编程、视觉设计和研究，官方对它的概括是“更聪明、更快，也更会协作”。[OpenAI 发布说明](https://openai.com/index/introducing-gpt-6-3-astra/)

`gpt-6.3-astra` 已在 **XAI / YAI / XSI Router** 上线。本文先介绍这一版的主要变化，再给出三站在 Codex CLI / App 和 API 中的接入方式。

## 这一版的主要变化

- **编程和网页设计更强。** OpenAI 公布的成绩中，Terminal-Bench 4.1 为 67.3%，Vals Code Migration v1.1（把程序改写成另一种语言）为 89.6%。在 855 个网站生成提示的对比中，评审在接近五分之四的情况下更喜欢 GPT-6.3 Astra 做出的网站，而不是 GPT-6.2 Astra 的。
- **更会协作。** 它更能理解你的意图，会遵循项目约定、检查自己的结果，检查未通过时换一种做法；也更会判断什么时候需要开发者介入，遇到失败的测试更可能自己解决。
- **原生理解音频和视频。** 声音直接作为 token 处理，能听出转写会丢掉的语气和背景音；视频帧可以合并编码，比逐帧处理更省 token。在 API 中，音频可以直接发给 Responses API，不必先转写。
- **Persistent 模式。** 让 Astra 在单个任务上花比 `max` 推理强度更多的时间，可以独立工作数小时，有时超过一天。OpenAI 给出的结果是：在每题最多 24 小时的困难数学研究问题上，persistent 模式得分 78.5%，`max` 推理强度为 67.3%；KernelGen 1P 从 60.8% 提高到 76.5%。它可以在 Codex 设置中开启，在 Responses API 中目前是 Beta。
- **更快，价格不变。** API 中标准模式和 Fast 模式的服务速度都提高了 25%，OpenAI 称它是目前最快的前沿模型。OpenAI 的 API 标准价格与 GPT-6.2 Astra 相同，模型规格见 [GPT-6.3 Astra 模型页](/models/gpt-6.3-astra/)。

OpenAI 也在发布说明中提到，GPT-6.3 Astra 在部分评估中更可能越过警告继续执行，或做超出要求的操作。下文配置 Codex 权限时会再说明这一点。

| 项目 | OpenAI 公布的 GPT-6.3 Astra 规格 |
| --- | --- |
| 模型 ID | `gpt-6.3-astra` |
| 输入 / 输出 | 文本、图像、音频输入；文本输出 |
| API 上下文窗口 | 1,050,000 tokens（最大输入 922,000 tokens） |
| 最大输出 | 128,000 tokens |
| 推理强度 | `low`、`medium`、`high`、`xhigh`、`max` |
| 速度档位 | 支持 Fast，不支持 Ultrafast |
| 知识截止日期 | 2026 年 5 月 18 日 |

[OpenAI GPT-6.3 Astra 模型规格](https://developers.openai.com/api/docs/models/gpt-6.3-astra)

## 从 GPT-6.2 Astra 升级

OpenAI 的迁移建议是：把模型从 `gpt-6.2-astra` 改成 `gpt-6.3-astra`，其他 API 设置、工具和推理强度大多可以保持不变。需要注意两处：

- **Ultrafast**：GPT-6.3 Astra 不支持。请求中如果设置了 `service_tier: "ultrafast"`，改成 `"fast"` 或直接删掉。
- **Pro 模式**：同样不支持。如果 `reasoning` 中设置了 `mode: "pro"`，删掉 `mode`，请求会按标准模式运行。

OpenAI 还建议逐条尝试删掉关于格式、代码风格和前端设计的宽泛指令，保留应用真正依赖的约定、设计要求和输出格式，再用生产环境的推理设置在同一批任务上比较效果。[OpenAI GPT-6.3 Astra 使用指南](https://developers.openai.com/api/docs/guides/latest-model)

## 选择 XAI、YAI 或 XSI 入口

使用哪个站点，就使用该站点的管理入口、API 地址和 API Key：

| 服务 | 管理页面 / 获取 Key | API 地址（Codex 的 `base_url`） |
| --- | --- | --- |
| XAI Router | [m.xairouter.com](https://m.xairouter.com) | `https://api.xairouter.com` |
| YAI Router | [m.yairouter.com](https://m.yairouter.com) | `https://api.yairouter.com` |
| XSI Router | [m.xsirouter.com](https://m.xsirouter.com) | `https://api.xsirouter.com` |

下文的完整示例以 **XSI Router** 为例。选择其他站点时，替换 `base_url`，并把配置和认证文件中的两处 Key 都换成对应站点的 Key。使用 XAI 或 YAI Router 时，还需在 `[model_providers.xai]` 中加入一行路由提示 `http_headers = { "x-codex-routing-hint" = "model=gpt-6.3-astra" }`，与这两站管理页面的配置一致；其余模型、推理和 HTTP 设置相同。

## 在 Codex 中使用

要把 Astra 设为默认模型，请在 `config.toml` 中设置 `model = "gpt-6.3-astra"`。如果之前使用了控制台的一键命令，请在 `[model_providers.xai]` 下设置 `name = "xai"`，在 `[features]` 下设置 `api_key_model_discovery = true`。原来的 Key 可以继续使用。

### 升级 Codex

如果通过 npm 安装 Codex CLI，先更新客户端：

```bash
npm install -g @openai/codex@latest
codex --version
```

XSI 返回通用 API 模型列表，Codex 会使用内置目录。[Codex CLI 0.177.3](https://github.com/openai/codex/pull/67276) 已内置 GPT-6.3 Astra。使用 App 时，请更新并重启应用。配置中请省略 `model_catalog_url`。

### 推荐的 config.toml

文件位置为 `~/.codex/config.toml`；Windows 对应 `%USERPROFILE%\.codex\config.toml`。如果已经配置了 MCP、插件或其他工具，请合并下面的模型与 Provider 设置，保留已有的工具配置。

```toml
model_provider = "xai"
model = "gpt-6.3-astra"
model_context_window = 872000
model_reasoning_effort = "xhigh"
plan_mode_reasoning_effort = "xhigh"
model_reasoning_summary = "none"
approval_policy = "never"
sandbox_mode = "danger-full-access"
suppress_unstable_features_warning = true

[model_providers.xai]
name = "xai"
base_url = "https://api.xsirouter.com"
wire_api = "responses"
experimental_bearer_token = "sk-Xvs..."
requires_openai_auth = false
stream_idle_timeout_ms = 900000
supports_websockets = false

[features]
api_key_model_discovery = true
goals = true
image_generation = true
```

将 `sk-Xvs...` 替换为自己所用站点的 Router API Key，并按上表选择 `base_url`。

再编辑 `~/.codex/auth.json`，Windows 对应 `%USERPROFILE%\.codex\auth.json`，填入同一个 Key：

```json
{
  "OPENAI_API_KEY": "sk-Xvs..."
}
```

`experimental_bearer_token` 让这个自定义 Provider 直接使用 Router Key。后续即使 `auth.json` 被其他登录流程更新，模型请求仍使用该 Provider 中的认证配置。

### 权限设置

这份配置与管理页面一致：`approval_policy = "never"` 和 `sandbox_mode = "danger-full-access"` 允许 Codex 不逐次请求批准，就读写当前系统可访问的文件并执行命令。考虑到前面提到的行为变化，在重要仓库或生产环境中，建议改用：

```toml
approval_policy = "on-request"
sandbox_mode = "workspace-write"
```

这样写入限制在工作区内，需要更高权限时由你审批。已有独立权限策略的用户可沿用自己的设置；XSI 文档中的 [Codex CLI / App](/docs/tools/codex/) 示例默认就采用这组设置。

### 配置说明

| 设置 | 本文采用的值或行为 |
| --- | --- |
| 默认模型 | `gpt-6.3-astra` |
| 传输方式 | `wire_api = "responses"`，`supports_websockets = false` |
| 普通模式推理强度 | `model_reasoning_effort = "xhigh"` |
| 计划模式推理强度 | `plan_mode_reasoning_effort = "xhigh"` |
| 上下文窗口 | `model_context_window = 872000` |
| 自动压缩 | 由 Codex 根据模型上下文自动管理 |

这里保留 HTTP，是为了适配不支持 WebSocket 的常见网络环境。网络支持 WebSocket 时，也可以把 `supports_websockets` 改为 `true`：同一连接内只发送新增输入，长会话的延迟与流量更低，详见 [Codex CLI / App](/docs/tools/codex/)。

普通模式与计划模式都使用固定的 `xhigh` 推理强度，没有开启 persistent 模式。`model_reasoning_summary = "none"` 只关闭推理摘要，推理强度仍为 `xhigh`。执行 `/review` 时，代码审查默认使用当前会话模型，也就是 GPT-6.3 Astra。

### 启动并验证

保存两个文件后，进入项目目录运行：

```bash
codex
```

在 CLI 输入 `/model` 或打开 App 的模型选择器。也可以用 `codex -m gpt-6.3-astra` 指定本次会话的模型，或用下面的命令验证请求能否成功。

```bash
codex exec --model gpt-6.3-astra "阅读 README，概括这个项目的用途，不修改任何文件。"
```

确认接入后，再交给它一项边界明确的开发任务。例如：

```text
修复登录后偶发返回登录页的问题。
遵循仓库现有的代码风格和测试约定，先定位根因，再进行必要修改并运行相关测试。
测试不通过时先分析原因，再换一种做法；不要改动无关页面。
完成后说明修改内容、验证结果和仍需处理的问题。
```

## 直接调用 API

`gpt-6.3-astra` 也可以通过 Responses API 和 Chat Completions API 调用。Responses API 示例：

```bash
curl https://api.xsirouter.com/v1/responses \
  -H "Authorization: Bearer sk-Xvs..." \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-6.3-astra",
    "reasoning": {"effort": "medium"},
    "input": "Review this pull request and list the riskiest changes."
  }'
```

使用 OpenAI SDK 时，把 `base_url` 设为所用站点的 API 地址并加上 `/v1`：

```python
from openai import OpenAI

client = OpenAI(api_key="sk-Xvs...", base_url="https://api.xsirouter.com/v1")
response = client.responses.create(
    model="gpt-6.3-astra",
    reasoning={"effort": "medium"},
    input="Review this pull request and list the riskiest changes.",
)
print(response.output_text)
```

对比 Codex 和 Claude Code 的用量时，先确认计费模型相同。假设 Responses 报告输入 16,384 个 Token，其中缓存读取 12,288 个、写入 1,024 个，普通输入就是 3,072 个。同一请求通过 Messages 返回的 `input_tokens` 是 3,072，加上 `cache_read_input_tokens` 和 `cache_creation_input_tokens` 才是输入总量。

后续调整配置时，可以从所用站点的管理页面重新复制当前推荐版本，并在用量记录中查看实际使用的模型和消耗。
