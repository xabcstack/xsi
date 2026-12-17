+++
title = "DeepSeek 全家桶接入"
description = "通过 XSI 使用 DeepSeek 的对话、联网工具、文件、OCR 与语音接口"
date = 2026-11-14T09:00:00+00:00
updated = 2026-11-19T00:00:00+08:00
draft = false
weight = 2

[extra]
toc = true
top = false
+++

XSI 对 DeepSeek 的接口做透传：请求体原样转发（只按模型映射改写 `model`），响应原样返回。DeepSeek 官方文档里的参数和返回字段都可以直接使用，包括 `safety_check`、`title`、`latest_reminder`、`deepseek_web_search`、`deepseek_read_url`。

所有路径带不带 `/v1` 前缀都可以。鉴权用 `Authorization: Bearer $XSI_API_KEY` 或 `x-api-key: $XSI_API_KEY`。

## 接口一览

| 接口 | 路径 | 计费模型 |
|---|---|---|
| Chat Completions | `POST /v1/chat/completions` | `deepseek-flash` |
| Responses | `POST /v1/responses` | 同上 |
| Messages（Anthropic 格式） | `POST /v1/messages`、`POST /v1/messages/count_tokens` | 同上 |
| 网页搜索 | `POST /v1/tools/search` | `deepseek-search` |
| 网页抓取 | `POST /v1/tools/fetch` | `deepseek-fetch` |
| OCR | `POST /v1/tools/ocr` | `deepseek-ocr` |
| 语音合成 | `POST /v1/tools/tts`，或 WebSocket 同一路径 | `deepseek-tts` |
| 语音识别 | `POST /v1/tools/asr` | `deepseek-asr` |
| 文件 | `POST /v1/files`、`GET /v1/files`、`GET /v1/files/{id}`、`DELETE /v1/files/{id}` | 文档解析为 `deepseek-files` |
| 余额 | `GET /user/balance` | 不计费 |

## 对话与联网工具

三种协议都支持服务端联网工具。下面是 Chat Completions 的例子：

```bash
curl $XSI_BASE_URL/v1/chat/completions \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "deepseek-flash",
    "thinking": {"type": "enabled"},
    "tools": [{"type": "deepseek_web_search"}, {"type": "deepseek_read_url"}],
    "messages": [{"role": "user", "content": "DeepSeek V4.1 有哪些更新？"}],
    "stream": true
  }'
```

计费按上游返回的最终用量：输入、缓存命中、输出 Token，加上联网工具次数。工具次数取 `usage.server_tool_use` 里的 `tool_search`、`tool_fetch`、`tool_image_search` 之和，按模型的 `Query` 单价计。

## 工具接口的计费单位

| 计费模型 | 计费单位 | 默认单价 |
|---|---|---|
| `deepseek-search` | 每次返回了结果的搜索 | ¥0.005 |
| `deepseek-fetch` | 每次成功的抓取 | ¥0.005 |
| `deepseek-ocr` | 识别成功的页数 | ¥0.0015 / 页 |
| `deepseek-tts` | 字符数，汉字算 2 个 | ¥3 / 万字符 |
| `deepseek-asr` | 音频秒数，不足 1 秒按 1 秒 | ¥0.78 / 小时 |
| `deepseek-files` | 文档解析页数，按文件大小估算 | ¥0.0015 / 页 |

没有结果的搜索、失败的请求不计费。

## 文件

上传、引用、查询、删除的用法与 DeepSeek 官方一致，OpenAI 格式和 Anthropic 格式都支持。Anthropic 格式需要带请求头 `anthropic-beta: files-api-2025-04-14`。

```bash
curl $XSI_BASE_URL/v1/files \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -F purpose="text_recognition" \
  -F file="@report.pdf"
```

需要了解的几点：

- **文件只属于上传它的用户。** 文件列表只显示本人登记的文件；其他用户按 ID 查询、删除或在对话中引用它会得到 400。
- **文档解析按大小估算页数计费。** 以 `text_recognition` 或 `rich_layout_recognition` 上传时，每 10 KiB 算一页，最少 1 页，最多 1000 页。以 `user_data` 上传不计费。
- **文件列表只包含用同一种格式上传的文件。** 用 OpenAI 格式上传的文件出现在 OpenAI 格式的列表里，Anthropic 格式同理。按 id 查询、删除和引用不受这个限制。
- 列表不支持 `before_id` 参数。

## 语音合成 WebSocket

连接 `wss://<XSI 域名>/v1/tools/tts`，消息格式与 DeepSeek 官方一致。鉴权有两种方式：

- 请求头 `Authorization: Bearer $XSI_API_KEY`；
- 浏览器里无法设置请求头时，用子协议 `Sec-WebSocket-Protocol: tts, bearer.$XSI_API_KEY`。

一次会话按发送的字符数计费。

## 余额

`GET /user/balance` 按 DeepSeek 的格式返回你在 XSI 的余额：

```json
{
  "is_available": true,
  "balance_infos": [
    {"currency": "CNY", "total_balance": "110.00", "granted_balance": "0.00", "topped_up_balance": "110.00"}
  ]
}
```

## 管理员须知

- 添加 Provider 为 `https://api.deepseek.com` 的 Key 后，`deepseek*` 会自动映射到这个分组，上表里的计费模型都匹配这条规则。
- 文件上传（`user_data`）和文件列表的请求里没有模型信息，使用 `files` 这个模型名做分组映射。分组里有多家服务商时，请把 `files` 映射到 DeepSeek 所在的分组。
- 同一个用户的文件会固定在同一个上游账号上，引用文件的对话请求也会发到这个账号。
- 使用文件功能的账号，其 Level 或 AllowLevels 需要包含 DeepSeek 所在的分组，最简单的做法是直接把 Level 设为该分组。只通过 `deepseek*` 的 Level 映射使用 DeepSeek 时，上传的文件之后无法查询、引用或删除（返回 503）。
- 文件登记保存在 Redis 里，默认在用户最后一次上传后保留 3 年，可用环境变量 `FILE_REGISTRY_TTL` 调整。删除用户时先删除登记，再尽力删除上游文件（上游 Key 不可用或删除失败时，上游文件可能残留）。
- 默认单价是 DeepSeek 的高峰时段刊例价，可以在定价里修改。
- 工具和文档解析的计费模型只对各自的接口有效：不能用在对话接口上，也不能通过模型映射换成别的模型，否则请求会得到 400。
