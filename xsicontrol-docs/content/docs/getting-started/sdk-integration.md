+++
title = "SDK 集成"
description = "在 OpenAI、Anthropic、Google GenAI 官方 SDK 与常见客户端中使用 XSI"
draft = false
weight = 3
sort_by = "weight"

[extra]
toc = true
top = false
+++

`XSI_BASE_URL` 填写网关根地址，末尾不加斜杠或 `/v1`。各 SDK 按下表设置请求路径。请从环境变量读取 XSI 密钥，并使用网关已配置且账号有权调用的模型 ID。

| SDK / 协议 | Base URL | Key 传递方式 |
|---|---|---|
| OpenAI | `https://<API 域名>/v1` | `Authorization: Bearer` |
| Anthropic | `https://<API 域名>` | `x-api-key` |
| Google GenAI | `https://<API 域名>` | `x-goog-api-key` |

```bash
export XSI_API_KEY="sk-Xvs..."
export XSI_BASE_URL="https://api.xsicontrol.com"   # 或你自己的 API 域名
```

## OpenAI SDK

### Python

```python
import os
from openai import OpenAI

client = OpenAI(
    api_key=os.environ["XSI_API_KEY"],
    base_url=os.environ["XSI_BASE_URL"] + "/v1",
)

# Responses
resp = client.responses.create(model="gpt-6.2-sol", input="解释什么是第一性原理")
print(resp.output_text)

# Chat Completions（流式）
stream = client.chat.completions.create(
    model="gpt-6.2-sol",
    messages=[{"role": "user", "content": "写一首关于路由器的短诗"}],
    stream=True,
    stream_options={"include_usage": True},
)
for chunk in stream:
    if chunk.choices and chunk.choices[0].delta.content:
        print(chunk.choices[0].delta.content, end="")

# Embeddings
emb = client.embeddings.create(model="text-embedding-3-small", input="XSI")
print(len(emb.data[0].embedding))
```

### Node.js / TypeScript

```typescript
import OpenAI from "openai";

const client = new OpenAI({
  apiKey: process.env.XSI_API_KEY,
  baseURL: `${process.env.XSI_BASE_URL}/v1`,
});

const resp = await client.responses.create({
  model: "gpt-6.2-sol",
  input: "解释什么是第一性原理",
});
console.log(resp.output_text);
```

OpenAI SDK 也会读取环境变量 `OPENAI_API_KEY` 与 `OPENAI_BASE_URL`，可直接设置为 XSI 的值。

## Anthropic SDK

### Python

```python
import os
from anthropic import Anthropic

client = Anthropic(
    api_key=os.environ["XSI_API_KEY"],
    base_url=os.environ["XSI_BASE_URL"],
)

message = client.messages.create(
    model="claude-sonnet-5-5",
    max_tokens=1024,
    messages=[{"role": "user", "content": "解释什么是第一性原理"}],
)
for block in message.content:
    if block.type == "text":
        print(block.text)
```

### Node.js / TypeScript

```typescript
import Anthropic from "@anthropic-ai/sdk";

const anthropic = new Anthropic({
  apiKey: process.env.XSI_API_KEY,
  baseURL: process.env.XSI_BASE_URL,
});

const message = await anthropic.messages.create({
  model: "claude-sonnet-5-5",
  max_tokens: 1024,
  messages: [{ role: "user", content: "解释什么是第一性原理" }],
});
for (const block of message.content) {
  if (block.type === "text") console.log(block.text);
}
```

Anthropic SDK 也会读取 `ANTHROPIC_API_KEY` 与 `ANTHROPIC_BASE_URL`。

## Google GenAI SDK

默认价格表未包含 Gemini 模型。请将占位内容替换为运营方已配置的模型 ID，不含 `models/` 前缀。

```bash
export GEMINI_MODEL="<已配置的 Gemini 模型 ID>"
```

```python
import os
from google import genai
from google.genai import types

client = genai.Client(
    api_key=os.environ["XSI_API_KEY"],
    http_options=types.HttpOptions(base_url=os.environ["XSI_BASE_URL"]),
)
resp = client.models.generate_content(model=os.environ["GEMINI_MODEL"], contents="你好")
print(resp.text)
```

## 会话粘性与缓存

以下示例沿用上文的 OpenAI Python 客户端。启用粘性调度后，为同一会话提供稳定标识有助于复用上游密钥。对话历史仍需由应用另行传递。

```python
resp = client.responses.create(
    model="gpt-6.2-sol",
    input="简要说明缓存的工作原理",
    prompt_cache_key="session-7f3a",
)
```

也可以使用请求头 `session_id` 或 `conversation_id`，见《[Router API](/docs/api-reference/proxy/#nian-xing-hui-hua)》。

## 其他客户端

任何支持自定义 OpenAI 或 Anthropic 地址的客户端都可以接入：

1. API Key 填入 XSI Key（`sk-Xvs...`）。
2. Base URL 填入 `https://<API 域名>/v1`（OpenAI 格式）或 `https://<API 域名>`（Anthropic 格式），以客户端要求为准。
3. 模型名填写价格表中的名称。

Codex 与 Claude Code 的配置见《[Codex CLI / App](/docs/tools/codex/)》与《[Claude Code](/docs/tools/claude-code/)》。

## 相关文档

- [Router API](/docs/api-reference/proxy/)
- [WebSocket 与实时接口](/docs/api-reference/realtime/)
- [错误码](/docs/api-reference/errors/)
