+++
title = "快速开始"
description = "使用 XSI Router 在线服务或自行部署 XSI，发送第一次 API 请求。"
date = 2025-03-01T08:00:00+00:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 2
sort_by = "weight"

[extra]
toc = true
top = false
+++

## 选择方式

| 方式 | 适合 | 你需要准备 |
|---|---|---|
| **XSI Router 在线服务** [xsirouter.com](https://xsirouter.com) | 按用量付费，平台提供上游密钥 | 邮箱，注册后需充值 |
| **XSI Control 托管服务** [xsicontrol.com](https://xsicontrol.com) | 使用自己的上游 Key，无需部署 | 邮箱、上游 Key |
| **自行部署 XSI** | 自行运营和维护网关 | Linux 主机、域名和上游密钥 |

下文介绍如何使用 XSI Router 在线服务或自行部署。使用 XSI Control，请看[租户开通指南](https://xsicontrol.com/docs/getting-started/quick-start/)。`XSI_BASE_URL` 填写网关地址，末尾不加斜杠或 `/v1`。`XSI_API_KEY` 填写 XSI 账号密钥，上游密钥只在网关配置。

## 路径一：使用 XSI Router 按量调用模型

1. 在 [m.xsirouter.com](https://m.xsirouter.com) 用邮箱注册，打开激活邮件中的链接完成激活，页面会显示你的 API Key。
2. 在控制台充值后即可调用。
3. 设置环境变量：

```bash
export XSI_BASE_URL="https://api.xsirouter.com"
export XSI_API_KEY="sk-Xvs..."
```

## 路径二：自行部署

1. 按 [Docker Compose 部署指南](/docs/deployment/docker-compose/)配置 API、控制台、邮件和 [HTTPS 反向代理](/docs/deployment/reverse-proxy/)。模板默认开放邮箱注册。建议在邮件服务就绪前先设置 `SIGN_ENABLE: "false"`。
2. 用 `INIT_USERS` 中的 root 密钥登录配置管理控制台，在“模型服务”中添加上游密钥，核对模型路由。
3. 在账户管理控制台创建子账号并分配额度。使用 API 域名和**子账号密钥**设置以下环境变量。

```bash
export XSI_BASE_URL="https://api.example.com"
export XSI_API_KEY="<子账号 Key>"
```

## 发出第一个请求

先检查账号状态，再查看租户价格表中的模型 ID。

```bash
curl -sS "$XSI_BASE_URL/dashboard/status" -H "Authorization: Bearer $XSI_API_KEY"
curl -sS "$XSI_BASE_URL/v1/models" -H "Authorization: Bearer $XSI_API_KEY"
```

在状态响应中查看余额 `balance` 和冻结状态 `suspended`。模型列表不按账号白名单过滤，也不检查上游是否可用。查询账号价格时，请携带 XSI 密钥调用 [`GET /x-pricing`](/docs/api-reference/pricing-api/)。从下列示例中选择**一个**已配置的服务商，按需替换模型 ID。

### OpenAI Responses

```bash
curl "$XSI_BASE_URL/v1/responses" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-6.2-sol", "input": "用一句话介绍你自己"}'
```

### OpenAI Chat Completions

```bash
curl "$XSI_BASE_URL/v1/chat/completions" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-6.2-sol", "messages": [{"role": "user", "content": "用一句话介绍你自己"}]}'
```

### Anthropic Messages

```bash
curl "$XSI_BASE_URL/v1/messages" \
  -H "x-api-key: $XSI_API_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model": "claude-sonnet-5-5", "max_tokens": 1024, "messages": [{"role": "user", "content": "用一句话介绍你自己"}]}'
```

### Gemini

默认价格表未包含 Gemini 模型。请将占位内容替换为运营方已配置的 Gemini 模型 ID，不含 `models/` 前缀。

```bash
export GEMINI_MODEL="<已配置的 Gemini 模型 ID>"
curl "$XSI_BASE_URL/v1beta/models/${GEMINI_MODEL}:generateContent" \
  -H "x-goog-api-key: $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"contents": [{"parts": [{"text": "用一句话介绍你自己"}]}]}'
```

### DeepSeek

```bash
curl "$XSI_BASE_URL/v1/chat/completions" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "deepseek-flash", "messages": [{"role": "user", "content": "用一句话介绍你自己"}]}'
```

## 查看用量

```bash
curl "$XSI_BASE_URL/dashboard/live" -H "Authorization: Bearer $XSI_API_KEY"
```

也可以在账户管理控制台查看实时用量、账单与模型明细。

## 下一步

- [SDK 集成](/docs/getting-started/sdk-integration/)：Python、Node.js 与各类客户端
- [Router API](/docs/api-reference/proxy/)：全部模型接口
- [账号体系](/docs/concepts/user-hierarchy/)：为团队或客户创建子账号
- [路由与故障转移](/docs/concepts/routing/)：配置多上游与容灾
