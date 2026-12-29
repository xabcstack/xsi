+++
title = "服务"
description = "比较 XSI Router 按量计费 API、XSI Control 托管网关、开源 XSI 自部署与 XAI Router、YAI Router 编程工具套餐。"
template = "services.html"
draft = false

[extra]
class = "page single"
lead = "选服务时，先看你是否已有模型服务商的密钥，再决定由谁部署和维护网关。"

[[extra.services]]
name = "XSI Router 在线服务"
keys = "平台提供上游密钥"
serves = "用 SDK 或 HTTP 调用模型"
text = "注册并充值后，用 XSI Router 的 API Key 调用模型，按用量付费。"
links = [{ label = "xsirouter.com", url = "https://xsirouter.com" }]

[[extra.services]]
name = "XAI Router / YAI Router"
keys = "平台提供上游密钥"
serves = "接入 AI 编程工具"
text = "支持 Codex CLI 和 App、Claude Code、Grok CLI，提供工具专属套餐。"
links = [{ label = "xairouter.com", url = "https://xairouter.com" }, { label = "yairouter.com", url = "https://yairouter.com" }]

[[extra.services]]
name = "XSI Control"
keys = "自备上游密钥"
serves = "托管自己的密钥池"
text = "我们托管网关，你自备密钥（BYOK），直接与模型服务商结算上游费用。"
links = [{ label = "xsicontrol.com", url = "https://xsicontrol.com" }]

[[extra.services]]
name = "自行部署 XSI"
keys = "自备上游密钥"
serves = "在自己的环境中运行网关"
text = "从源码构建或使用官方镜像部署。Apache-2.0 允许免费商用、修改和分发。"
links = [{ label = "部署文档", url = "https://xsirouter.com/docs/deployment/docker-compose/" }, { label = "年度授权", url = "https://xsirouter.com/license/" }]
+++

## 怎么选

- 已有应用？按 [SDK 集成指南](/docs/getting-started/sdk-integration/) 设置 `base_url` 与 API Key。
- 使用编程工具？查看 [Codex](https://xairouter.com/codex/)、[Claude](https://xairouter.com/claude/) 或 [Grok](https://xairouter.com/grok/) 的安装指南。
- XAI Router、YAI Router、XSI Router 和 XSI Control 提供同一套[企业服务](/contact/)。企业可独立部署 AI 网关，按团队和应用分配密钥与额度，按模型核算费用。

## 共同点

- 支持 **OpenAI 兼容接口、Anthropic Messages 和 Gemini 原生接口**。
- 可为**团队成员**分配子账号，设置额度、模型和访问限制，按账号查看用量与账单。
- 网关采用**零数据保留（ZDR）**，只在内存中转发请求和回复，不存储内容，也不用于训练。仅保留计费所需的计量数据。

## 常见问题

**账号和 Key 可以通用吗？**

各服务的账号、API Key 和余额相互独立。使用 XSI Router 时，注册充值后按调用量付费。XSI Control 提供免费和付费托管方案，模型用量由上游服务商直接结算。

**自行部署 XSI 需要付费吗？**

XSI 开源版按 Apache License 2.0 免费提供。你自行承担服务器和上游模型费用。

[XSI 年度授权](/license/)提供年度技术交流服务和官方授权徽章展示权益，授权费为每个主体每年 2,400 元。缴费和续费均自愿。不缴费或不续费，均不影响使用、更新和商用。

**可以先用托管服务，再自行部署吗？**

可以。部署完成后，在应用中更新 `base_url` 与 API Key 即可。

咨询年度授权或其他服务，请联系 [ywgx@xabcloud.com](mailto:ywgx@xabcloud.com)。
