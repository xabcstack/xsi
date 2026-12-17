+++
title = "Codex CLI / App"
description = "使用 XSI API Key 驱动 Codex CLI 与 Codex App，支持 HTTP 与 Responses WebSocket"
date = 2025-07-20T09:19:42+00:00
updated = 2026-12-11T00:00:00+00:00
draft = false
weight = 1

[extra]
toc = true
top = false
+++

{{ <image src="/images/codex.webp" /> }}

Codex 通过自定义 Provider 使用 Responses 协议接入 XSI。完成 `~/.codex/config.toml` 与环境变量配置后，Codex CLI 与 Codex App 共用同一套连接参数。

## 配置

配置文件位置：Linux / macOS 为 `~/.codex/config.toml`，Windows 为 `%USERPROFILE%\.codex\config.toml`。

```toml
model_provider = "xsi"
model = "gpt-6.3-astra"
approval_policy = "on-request"
sandbox_mode = "workspace-write"

[features]
api_key_model_discovery = true

[model_providers.xsi]
name = "XSI"
base_url = "https://api.xsicontrol.com"   # 或你自己的 API 域名
wire_api = "responses"
requires_openai_auth = false
env_key = "XSI_API_KEY"
supports_websockets = false
```

设置 Key 并启动：

```bash
export XSI_API_KEY="sk-Xvs..."
codex
```

```powershell
$env:XSI_API_KEY="sk-Xvs..."
codex
```

验证：

```bash
codex exec "请用一句话回答：连接正常"
```

## 找不到 GPT-6.3 Astra 时

重启 Codex 后，在 CLI 输入 `/model` 或打开 App 的模型选择器。[Codex CLI 0.177.3](https://github.com/openai/codex/pull/67276) 已将 GPT-6.3 Astra 加入内置目录。如果列表里没有该模型，请升级 CLI 或更新 App。账号有使用权限时，也可以运行 `codex -m gpt-6.3-astra`，为本次会话指定模型。

开启 `api_key_model_discovery = true` 后，Codex 会向 HTTPS 网关请求原生目录。XSI 的 `/models` 返回通用 API 价格列表，Codex 会回退到内置目录。请省略 `model_catalog_url`，以保留回退能力。

控制台的一键命令会自动填入当前账号的 Key。已使用该命令的用户可以保留 `model_provider = "xai"` 与 `[model_providers.xai]`。上面的示例两处都使用 `xsi`，两处名称保持一致即可。

## Responses WebSocket

把 `supports_websockets` 改为 `true` 即使用 Responses WebSocket 模式：同一连接内只发送新增输入，长会话的延迟与流量更低。部署方需确保反向代理支持 WebSocket，见《[反向代理](/docs/deployment/reverse-proxy/)》。

**中途打断时的计费**：

- **HTTP 模式**：Codex 断开连接并携带完整历史重发。被打断的那次请求如果没有拿到上游用量，XSI 参考同一会话最近一次的真实用量估算缺失部分，会话中已缓存的部分按缓存价计费。
- **WebSocket 模式**：输入新内容打断时，Codex 会等待上游返回真实用量；按 Esc 时，XSI 请求上游中断，上游支持中断的模型按返回的真实用量计费，否则同样按会话用量估算。

长会话、频繁打断的场景建议开启 WebSocket；网络或代理不支持 WebSocket 时保持 HTTP。

## 会话粘性

Codex 会携带会话标识，XSI 据此把同一会话固定到同一个上游 Key，以提高提示缓存命中率并降低成本，无需额外配置。

## 相关资源

- [OpenAI Codex](https://openai.com/codex/)
- [Codex CLI 源码](https://github.com/openai/codex)
- [Router API](/docs/api-reference/proxy/)
- [WebSocket 与实时接口](/docs/api-reference/realtime/)
