+++
title = "SDK Integration"
description = "Use XSI with the official OpenAI, Anthropic, and Google GenAI SDKs and common clients"
draft = false
weight = 3
sort_by = "weight"

[extra]
toc = true
top = false
+++

Use the gateway origin without a trailing slash or `/v1` for `XSI_BASE_URL`. Each SDK below adds the path it needs. Read the XSI key from the environment. Choose model IDs configured for your gateway and permitted for your account.

| SDK / protocol | Base URL | How the key is sent |
|---|---|---|
| OpenAI | `https://<API domain>/v1` | `Authorization: Bearer` |
| Anthropic | `https://<API domain>` | `x-api-key` |
| Google GenAI | `https://<API domain>` | `x-goog-api-key` |

```bash
export XSI_API_KEY="sk-Xvs..."
export XSI_BASE_URL="https://api.xsicontrol.com"   # or your own API domain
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
resp = client.responses.create(model="gpt-6.2-sol", input="Explain first-principles thinking")
print(resp.output_text)

# Chat Completions (streaming)
stream = client.chat.completions.create(
    model="gpt-6.2-sol",
    messages=[{"role": "user", "content": "Write a short poem about routers"}],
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
  input: "Explain first-principles thinking",
});
console.log(resp.output_text);
```

The OpenAI SDK also reads the `OPENAI_API_KEY` and `OPENAI_BASE_URL` environment variables, which you can set to your XSI values.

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
    messages=[{"role": "user", "content": "Explain first-principles thinking"}],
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
  messages: [{ role: "user", content: "Explain first-principles thinking" }],
});
for (const block of message.content) {
  if (block.type === "text") console.log(block.text);
}
```

The Anthropic SDK also reads `ANTHROPIC_API_KEY` and `ANTHROPIC_BASE_URL`.

## Google GenAI SDK

Set the model ID supplied by the operator, without the `models/` prefix. The default price table does not include Gemini models.

```bash
export GEMINI_MODEL="<configured Gemini model ID>"
```

```python
import os
from google import genai
from google.genai import types

client = genai.Client(
    api_key=os.environ["XSI_API_KEY"],
    http_options=types.HttpOptions(base_url=os.environ["XSI_BASE_URL"]),
)
resp = client.models.generate_content(model=os.environ["GEMINI_MODEL"], contents="Hello")
print(resp.text)
```

## Sticky sessions and caching

The following example reuses the OpenAI Python client from above. With sticky scheduling enabled, a stable identifier helps XSI choose the same upstream key across turns. Supply conversation history separately.

```python
resp = client.responses.create(
    model="gpt-6.2-sol",
    input="Explain how a cache works",
    prompt_cache_key="session-7f3a",
)
```

You can also use the `session_id` or `conversation_id` request header. See [Router API](/en/docs/api-reference/proxy/#sticky-sessions).

## Other clients

Any client that lets you set a custom OpenAI or Anthropic endpoint can connect:

1. Set the API key to your XSI key (`sk-Xvs...`).
2. Set the base URL to `https://<API domain>/v1` (OpenAI format) or `https://<API domain>` (Anthropic format), as the client requires.
3. Use a model name from the price list.

For Codex and Claude Code, see [Codex CLI / App](/en/docs/tools/codex/) and [Claude Code](/en/docs/tools/claude-code/).

## Related docs

- [Router API](/en/docs/api-reference/proxy/)
- [WebSocket and Realtime APIs](/en/docs/api-reference/realtime/)
- [Error Codes](/en/docs/api-reference/errors/)
