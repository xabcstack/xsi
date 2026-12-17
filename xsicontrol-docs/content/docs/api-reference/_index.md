+++
title = "API 参考"
description = "XSI 的模型调用接口与管理接口：认证、约定、错误格式与完整端点索引"
template = "docs/section.html"
page_template = "docs/page.html"
sort_by = "weight"
weight = 10
draft = false

[extra]
toc = true
+++

XSI 在**同一个 HTTP 入口**上提供两类接口：

- **数据面（Router API）**：模型调用。XSI 保持 OpenAI、Anthropic、Gemini 等上游协议的原生语义，替换 `base_url` 与 API Key 即可接入。
- **控制面（Management API）**：账号、额度、上游 Key、租户配置与价格目录，路径统一以 `/x-` 或 `/dashboard/` 开头。

接口实现见[路由注册](https://github.com/xabcstack/xsi/blob/main/api/main.go)和[请求处理代码](https://github.com/xabcstack/xsi/tree/main/api/handler)。自部署时请对照实际运行的版本。

## 基础地址

```bash
export XSI_BASE_URL="https://api.xsicontrol.com"   # XSI Control；自行部署时替换为你的 API 域名
export XSI_API_KEY="sk-Xvs..."
```

`XSI_BASE_URL` 不含 `/v1`。模型接口通常写作 `$XSI_BASE_URL/v1/...`；SDK 中的 `base_url` 一般设为 `$XSI_BASE_URL/v1`（Anthropic SDK 设为 `$XSI_BASE_URL`）。

## 认证

所有接口都使用 XSI 账号的 API Key。Key 以 `sk-Xvs` 开头，总长 **51** 个字符；格式不符的 Key 会被直接拒绝。

| 接口类型 | 接受的凭证位置 |
|---|---|
| 模型调用与 `/dashboard/*` | `Authorization: Bearer <key>`、`x-api-key: <key>`、`x-goog-api-key: <key>`（按此顺序取第一个非空值） |
| DeepSeek 语音合成 WebSocket | 额外接受子协议 `Sec-WebSocket-Protocol: tts, bearer.<key>` |
| 管理接口 `/x-*` | 仅 `Authorization` 头（推荐 `Bearer <key>`，也接受裸 Key） |
| 公开接口 | `GET /x-pricing`、`/x-sign/*`、`GET /healthz` 无需认证；写给 AI Agent 的接口说明 `GET /llms.txt` 同样公开 |

- 不支持在查询参数中传递 Key（例如 Gemini 风格的 `?key=`）。
- XSI 在转发前会剥离调用方的全部凭证头（`Authorization`、`x-api-key`、`x-goog-api-key`、`api-key`、`Cookie` 等）以及客户端 IP 相关的转发头，再按上游类型写入上游 Key。调用方的 XSI Key 永远不会发送给模型服务商。

## 权限级别

| 级别 | 判定条件 | 典型接口 |
|---|---|---|
| 任意账号 | Key 有效且账号启用 | 模型调用、`/dashboard/*`、`POST /x-self` |
| 管理者（Manager） | root；或同时满足 `TPD > 800000000`、具备子账号能力（`UserLimit > 0` 或已有子账号）、余额高于 `USER_API_BALANCE`（默认 100） | `/x-users`、`/x-dna`、`/x-bill`、`/x-news`、`/dashboard/logs` |
| 租户所有者（Owner） | `ID == OID`，root 也是 Owner | `/x-keys`、`/x-config`、`/x-conf`、`/x-info` |

`GET /dashboard/status` 返回的 `manage` 字段即“管理者”判定结果，`owner` 字段即“租户所有者”判定结果。

## 通用约定

- **编码**：请求与响应均为 UTF-8。模型接口请正确设置 `Content-Type: application/json` 或 `multipart/form-data`。
- **压缩请求体**：支持 `Content-Encoding: gzip`、`deflate`、`br`、`zstd`，XSI 解压后再转发。
- **请求体上限**：请求体过大时一般返回 `413`；Realtime 通话、Live 与注册等接口以各自的说明为准。
- **日期**：查询参数使用 `YYYY-MM-DD`，按服务器时区（部署模板默认 `Asia/Shanghai`）解释；响应中的时间为 RFC 3339。
- **货币**：账号余额、扣费和价格目录的 `final` 以人民币（CNY）计。`base` 和 `effective` 的单价保留原币种。
- **管理接口字段名**：`/x-users`、`/x-keys`、`/x-conf` 的请求与响应使用 PascalCase 字段名（例如 `CreditGranted`）；`/dashboard/*`、`/x-info`、`/x-pricing` 使用 snake_case。请严格按本参考的大小写书写字段名。
- **分页**。账号和上游密钥列表支持 `page` 与 `size`，每页最多 8192 条。分页响应包含 `X-Page`、`X-Per-Page` 和 `X-Total-Pages`。账号列表返回 `X-Total-Count`，`/x-keys` 仅在传入过滤或分页参数时返回该响应头。`/dashboard/logs` 的 `size` 为 1–100，总数见 JSON 正文的 `total`。
- **管理调用费**：部分管理查询会按 `XAPI_FEE`（默认 ¥0.012）扣费，并以模型名 `XAPI` 计入账单，见各接口说明。

## 错误格式

- **XSI 自身产生的错误**通常为 `text/plain` 单行文本（例如 `Unauthorized`），HTTP 状态码表达错误类别。
- **上游错误**通常保留上游状态码与正文。启用 `MASK_ERRORS=true` 后，普通 HTTP 代理使用统一 JSON 错误正文。
- 注册接口 `/x-sign` 与配置接口 `/x-config` 返回 JSON 结构的结果。

完整的状态码与错误文本见《[错误码](/docs/api-reference/errors/)》。

## 端点索引

### 数据面

| 端点 | 文档 |
|---|---|
| `POST /v1/chat/completions`、`/v1/responses`、`/v1/messages`、`/v1/embeddings`、`/v1/images/*`、`/v1/audio/*`、`/v1/videos/*`、Gemini `/v1beta/models/*` 等 | [Router API](/docs/api-reference/proxy/) |
| Responses WebSocket、Realtime、Live、DeepSeek TTS | [WebSocket 与实时接口](/docs/api-reference/realtime/) |
| `GET /v1/models`、`GET /user/balance` | [Router API](/docs/api-reference/proxy/#cha-xun-jie-kou) |

### 控制面

| 端点 | 说明 | 文档 |
|---|---|---|
| `GET /dashboard/status`、`/dashboard/info`、`/dashboard/live`、`/dashboard/bill`、`/dashboard/logs`、`/dashboard/news`、`/dashboard/ips`、`/dashboard/models` | 当前账号状态与用量 | [账号与用量 API](/docs/api-reference/usage/) |
| `GET /x-bill` | 后代账号用量与排行 | [账号与用量 API](/docs/api-reference/usage/#hou-dai-zhang-hao-yong-liang) |
| `/x-users`、`/x-dna`、`/x-users/batch-credit`、`/x-self`、`/x-news` | 子账号、额度与公告 | [账号管理 API](/docs/api-reference/manage-api/) |
| `/x-keys` | 上游 Provider Key | [Provider Key API](/docs/api-reference/admin-api/) |
| `/x-config`、`/x-conf`、`/x-info?u=<ID 或名称>` | 租户配置与运行时控制 | [租户配置 API](/docs/api-reference/tenant-config/) |
| `GET /x-pricing` | 价格目录 | [价格目录 API](/docs/api-reference/pricing-api/) |
| `/x-sign` | 自助注册 | [注册 API](/docs/api-reference/signup/) |
| `GET /healthz` | 健康检查，返回 `OK` | — |
