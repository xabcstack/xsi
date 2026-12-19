+++
title = "WebSocket 与实时接口"
description = "Responses WebSocket 模式、Realtime（WebSocket / WebRTC）、Live 会话与 DeepSeek 语音合成 WebSocket"
date = 2026-11-19T00:00:00+08:00
updated = 2026-11-19T00:00:00+08:00
draft = false
weight = 2
sort_by = "weight"

[extra]
toc = true
top = false
+++

XSI 为长连接与实时语音场景提供专门的适配器。它们与 HTTP 接口共用同一个入口和同一套认证、权限、计费体系。

一个请求同时满足以下条件时按 WebSocket 处理：`Connection` 含 `upgrade`、`Upgrade: websocket`、`Sec-WebSocket-Key` 非空。

<div class="infobox">
通过反向代理部署时，API 域名必须允许 WebSocket 升级，见《<a href="/docs/deployment/reverse-proxy/">反向代理</a>》。
</div>

## 公共规则

| 项目 | 规则 |
|---|---|
| 认证 | 与 HTTP 相同，使用 `Authorization`、`x-api-key` 或 `x-goog-api-key` 请求头 |
| 单连接时长 | 默认 60 分钟（`WS_MAX_CONN_DURATION`）；DashScope Realtime 默认 120 分钟 |
| 握手前失败 | 以 HTTP 状态码加纯文本返回，上游不可用时为 `502 WebSocket upstream failure` |
| 服务关闭中 | `503 Server is shutting down` |
| 转发前处理 | 剥离调用方凭证、`Sec-WebSocket-*` 等逐跳头；子协议 `openai-insecure-api-key.*` 与 `bearer.*` 不会发给上游 |

浏览器无法为 WebSocket 设置自定义请求头，而 XSI 不把 `openai-insecure-api-key.*` 子协议当作 XSI 凭证。浏览器端实时语音请使用 [Realtime WebRTC](#realtime-webrtc) 或由服务端代理连接。

## Responses WebSocket 模式

与 OpenAI Responses WebSocket 模式语义一致：

```text
wss://<API 域名>/v1/responses
```

- 每个 `response.create` 都会独立做准入：资源白名单、账号状态与额度、账号级限速、模型白名单与模型限额。不支持 `response.steer`，收到时返回错误事件，连接保持可用。
- 一条连接同一时间只处理一个响应：前一个响应收到终止事件之前发送的 `response.create` 会收到错误事件；出错后请重新连接（Codex 会自动重连）。
- 准入失败时，XSI 发送一个错误事件后关闭连接：

```json
{"type": "error", "status": 403, "error": {"message": "...", "type": "...", "code": "...", "status": 403, "retryable": false}}
```

  模型白名单或模型限额不通过时，此处一律为 `403`（HTTP 接口中模型限额返回 `429`）。
- 上游账号暂时不可用（例如额度用尽）时，XSI 以 `1013` 关闭连接，不转发上游错误；客户端重连后由其他上游服务，Codex 会自动重连。
- 粘性会话只依据握手请求头 `session_id`、`conversation_id`、`session-id`、`thread-id`。
- 首次连接上游时最多尝试 3 个 Key（`WS_RESPONSES_INITIAL_CONNECT_ATTEMPTS`）。
- 每个 response 按上游返回的用量单独计费。

Codex 的 WebSocket 配置示例见《[Codex CLI / App](/docs/tools/codex/)》。

## Realtime

Router 按上游报告的 Token 数和转写时长结算。若 WebSocket 关闭时整场会话都没有有效用量，系统只记一次请求，费用为零。

### WebSocket

```text
wss://<API 域名>/v1/realtime?model=<model>
```

- `/realtime`、`/v1/realtime` 均可。模型来自查询参数 `model`。
- 支持 `api.openai.com` 与阿里云 DashScope（`dashscope.aliyuncs.com`、`dashscope-intl.aliyuncs.com`，XSI 自动映射到 `/api-ws/v1/realtime`）上游。
- 附着到已存在的 WebRTC 通话：`?call_id=<XSI 返回的通话 ID>`。XSI 会校验通话属于当前账号且模型一致，找不到时返回 `404`，模型不一致时返回 `409`。

<a id="realtime-webrtc"></a>

### WebRTC 通话

```text
POST /v1/realtime/calls
```

- 请求体为 JSON 或 multipart，必须包含 `sdp` 与 `session.model`；只接受 POST，否则返回 `405`。
- 仅使用 `api.openai.com` 上游 Key：Key 池为空时返回 `503 No available key`，选中的 Key 不是 OpenAI 时返回 `503 No available Realtime provider key`。请求体过大时返回 `400 Invalid realtime call body`。
- 响应中的 `Location` 被改写为 `/v1/realtime/calls/<XSI 通话 ID>`，绑定有效期 65 分钟。服务端可用这个 ID 通过 WebSocket `?call_id=` 附着到通话。

### 临时客户端密钥

```text
POST /v1/realtime/client_secrets
```

透传给上游。用于路由、权限与计费的模型名依次取请求体顶层 `model`、查询参数 `model`，都没有时为 `gpt-realtime`；`session.model` 不参与判断。

## Live 会话

`gpt-live-1.2` 支持全双工语音会话。WebRTC 建会成功后最低计费 15 秒，通话 20 秒就按 20 秒计费。主 WebSocket 按上游上报的累计秒数计费。上游返回的 `paused_seconds` 已包含在总时长内，这部分按 `/x-pricing` 中的 `Standby` 单价结算。套餐未单独配置待机单价时，全程使用 `Input` 单价。委派给其他模型的 Token 与工具费用另计。

**WebRTC（HTTP）**

```text
POST /v1/live/sessions
```

请求体为 JSON，必须包含 `session.model`（非空，≤ 256 字节）、`transport.type = "webrtc"` 与 `transport.sdp`。

**WebSocket**

```text
wss://<API 域名>/v1/live/sessions
wss://<API 域名>/v1/live/sessions/{id}/attach
```

- 主连接（`/v1/live/sessions`）升级后，须在 30 秒内发送首帧 `{"type": "session.start", "session": {"model": "gpt-live-1.2"}}`；附着连接（`/attach`）直接使用已有会话，不能再发送 `session.start`。
- 不接受查询参数，否则返回 `400 Live sessions do not accept query parameters; put the model in session.start`。
- 映射后的模型必须是 `gpt-live-1.2`。WebRTC 建会以 HTTP `400 Public Live sessions require gpt-live-1.2` 返回；WebSocket 升级后发生的错误以错误事件与关闭帧报告。
- 仅使用 OpenAI 上游 Key，或 `config.provider_type` 为 `openai-live` 的兼容上游。

## DeepSeek 语音合成 WebSocket

```text
wss://<API 域名>/v1/tools/tts
```

- 仅适用于 DeepSeek 上游，消息格式与 DeepSeek 官方一致。
- 认证可以使用请求头，也可以在浏览器中使用子协议：`Sec-WebSocket-Protocol: tts, bearer.<XSI API Key>`。该子协议凭证只对这一路由有效。
- 按客户端提交的累计字符数计费（汉字计 2 个字符）：会话结束时只要已提交字符且未收到失败的 `finish` 事件即计费，提前断开也可能计费。
- 请使用带 `/v1` 的路径。

## 相关文档

- [Router API](/docs/api-reference/proxy/)
- [DeepSeek 全家桶接入](/docs/guides/deepseek/)
- [反向代理](/docs/deployment/reverse-proxy/)
