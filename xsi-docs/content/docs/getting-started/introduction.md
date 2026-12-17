+++
title = "产品介绍"
aliases = ["/docs/products/", "/docs/products/xai-control/", "/docs/products/xai-router/", "/docs/products/xapi/", "/docs/concepts/byok/"]
description = "了解 XSI Router 按量计费 API、XSI Control 托管服务与开源网关 XSI 的自部署方式。"
date = 2025-03-01T08:00:00+00:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 1
sort_by = "weight"

[extra]
toc = true
top = false
+++

**XSI Router** 是基于 XSI 的官方在线 API 服务。平台提供上游密钥，你可以按[快速开始](/docs/getting-started/quick-start/)注册并充值，按模型用量付费。需要自己运营网关时，可以[自行部署 XSI](/docs/deployment/docker-compose/)，免费商用。

## XSI 是什么

**XSI** 是开源的多租户 AI API 网关，通过一个入口连接 OpenAI、Anthropic、Google、xAI 和 DeepSeek 等服务商。

在 [SDK](/docs/getting-started/sdk-integration/)、[Codex](/docs/tools/codex/) 或 [Claude Code](/docs/tools/claude-code/) 中设置网关地址和 XSI API Key。网关为每次请求选择上游密钥，应用无需持有上游密钥。

## 设计原则

- **使用服务商原生接口**。应用按上游协议发起请求，例如 OpenAI Responses、Anthropic Messages 或 Gemini `generateContent`。具体接口见[支持的服务商](/docs/getting-started/supported-providers/)。
- **按配置路由**。XSI 检查账号权限，应用模型映射，再从对应的密钥池选择上游密钥。可用功能和参数取决于上游服务。
- **流式转发与用量统计**。网关收到流式响应后逐步转发，并统计计费用量。上游未返回用量时的处理方式见[计费与定价](/docs/concepts/billing/)。

## 核心能力

| 能力 | 说明 |
|---|---|
| 多协议接入 | OpenAI 兼容（Chat、Responses、Embeddings、Images、Audio、Videos、Files、Realtime、Live）、Anthropic Messages、Gemini 原生、DeepSeek 接口 |
| 多服务商 | OpenAI、Azure、Anthropic、Gemini、Vertex AI、xAI、DeepSeek、阿里云、火山方舟、智谱、Moonshot 等，以及其他 OpenAI 兼容服务 |
| 路由与容错 | 按 Level 分组的密钥池、模型映射、粘性会话、服务端自动重试、Key 休眠与自动禁用、分组切换与模型故障替换 |
| 多租户与账号树 | 租户隔离、多级子账号、额度划转、继承与收窄、DNA 谱系查询 |
| 访问控制 | IP、接口与模型白名单，日/月额度，账号级与模型级 RPM/TPM 等六维限速 |
| 计量与计费 | Token、缓存读写、推理、图片、视频秒数、音频时长、搜索与工具调用分项计费；快速档位与长上下文分档；租户价格覆盖 |
| 双控制台 | 配置管理（上游、路由、价格、通知）与账户管理（用量、账单、子账号、额度），中英文双语 |
| 安全 | 上游 Key 按租户加密存储、凭证隔离、认证防护、注册防刷 |

## 适用场景

- **企业内部 AI 网关**：统一采购上游资源，按部门与项目分发额度、控制模型与成本，集中审计。
- **AI API 服务**：以自有品牌对外提供模型 API，按客户设定价格、额度与权限。
- **多租户 BYOK 平台**：每个租户录入自己的上游 Key，独立管理账号、配置与价格。
- **开发工具接入**：为 Codex、Claude Code 等工具提供统一入口与用量治理。

## 产品与服务

| | 定位 | 地址 |
|---|---|---|
| **XSI** | 从[源码](https://github.com/xabcstack/xsi)构建或使用官方镜像自部署，可免费商用 | [部署文档](/docs/deployment/docker-compose/) |
| **XSI Router** | 官方在线 API，平台提供上游密钥，注册充值后按用量付费 | [xsirouter.com](https://xsirouter.com) |
| **XSI Control** | 托管 XSI 网关，自备上游密钥，托管费和模型费用分别结算 | [xsicontrol.com](https://xsicontrol.com) |
| **XAI Router / YAI Router** | 在 XSI 基础上扩展订阅转 API 能力的商业 AI API 服务 | [xairouter.com](https://xairouter.com) · [yairouter.com](https://yairouter.com) |

## 架构概览

<div class="xd xd-arch">
<div class="xd-col"><span class="xd-node">应用 / SDK</span><span class="xd-node">Codex</span><span class="xd-node">Claude Code</span></div>
<span class="xd-arrow">→</span>
<div class="xd-core"><strong>XSI</strong><small>数据面 + 控制面</small><div class="xd-plane">认证 → 准入 → 模型映射 → Level 路由 → Key 池</div><div class="xd-plane">重试与故障转移 · 计量与计费</div></div>
<span class="xd-arrow">→</span>
<div class="xd-col"><span class="xd-node">OpenAI / Azure</span><span class="xd-node">Anthropic</span><span class="xd-node">Gemini / Vertex</span><span class="xd-node">DeepSeek / xAI</span><span class="xd-node xd-more">更多服务商</span></div>
<span class="xd-vlink">↕</span>
<div class="xd-store"><span class="xd-node"><strong>PostgreSQL</strong></span><span class="xd-node"><strong>Redis</strong></span></div>
</div>

详见《[架构](/docs/concepts/architecture/)》。

## 开源许可与年度授权

XSI 采用 Apache License 2.0，允许免费商用、修改与分发。自部署无需向 XABC Labs 注册或联网核验。你可以[申请年度授权](/license/)，参加每月技术分享并展示官方授权徽章。缴费和续费均自愿，不影响使用、更新和商用。

## 下一步

- [快速开始](/docs/getting-started/quick-start/)
- [Docker Compose 部署](/docs/deployment/docker-compose/)
- [Router API](/docs/api-reference/proxy/)
- [项目源码](https://github.com/xabcstack/xsi) · [贡献指南](https://github.com/xabcstack/xsi/blob/main/CONTRIBUTING.md)
