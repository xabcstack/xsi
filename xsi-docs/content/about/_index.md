+++
title = "𝐗𝐀𝐁𝐂 𝐋𝐚𝐛𝐬"
description = "构建开放共赢的 AI 生态基础设施，统一工具链与市场，让全球开发者快速交付 Agent 服务"
template = "about.html"
+++

𝐗𝐀𝐁𝐂 𝐋𝐚𝐛𝐬 成立于文明跃迁的前夜

我们相信，人工智能不是简单的辅助工具，而是新世界经济与社会运行的底层操作系统。XABC Labs 致力于构建开放共赢的 AI 生态基础设施，让模型接入、密钥治理、额度分发、用量计量、Agent 运行环境和商业交付变得统一、可靠、可运营。

## 项目矩阵

### 1. XSI 开源网关与 XSI Router 在线服务

**XABC Labs 核心项目 · 开源（Apache-2.0）**

XSI 是可自行部署的 AI API 网关，支持 OpenAI、Anthropic、Google、xAI、DeepSeek 等服务商的原生协议。你可以管理密钥池、配置路由与故障切换，为团队设置子账户、额度和速率限制，并按用量计费。

XSI 采用 Apache License 2.0，允许免费商用、修改和分发。XSI 年度授权提供年度技术交流服务和官方授权徽章展示权益。授权费为每个主体每年 2,400 元，缴费和续费均自愿。不缴费或不续费，均不影响使用、更新和商用 XSI。

[XSI Router](https://xsirouter.com) 是基于 XSI 的官方在线 API 服务。平台提供上游密钥，你只需使用 XSI Router 的 API Key 调用模型，按用量付费。

[项目文档](https://xsirouter.com/docs/getting-started/introduction/) · [源码](https://github.com/xabcstack/xsi) · [年度授权](https://xsirouter.com/license/)

### 2. XSI Control - 托管网关（BYOK）

**XABC Labs 成员项目 - 已孵化**

[XSI Control](https://xsicontrol.com) 为团队和服务商托管 XSI。开通租户后，使用自己的模型服务商密钥（BYOK），即可独立管理密钥池、路由、价格和子账户，并审计用量。托管服务有[免费和付费方案](https://xsicontrol.com/pricing/)，上游模型费用由你与模型服务商直接结算。

**🔐 底座核心：两个数学公式驱动的安全与秩序**

<object type="image/svg+xml" data="/images/math.svg"></object>

这两大公式构成了 XSI 账户体系的"数字免疫系统"，让平台在面对千万级并发与复杂权限场景时，依然保持如同物理定律般的稳定与安全。

[独立服务站点](https://xsicontrol.com)

### 3. XAI Router / YAI Router - 订阅转化 AI API 服务

**XABC Labs 成员项目 - 已孵化、商业授权**

XAI Router（[xairouter.com](https://xairouter.com)）与 YAI Router（[yairouter.com](https://yairouter.com)）在 XSI 的基础上扩展了订阅转化 API 能力，主要承载 Codex 专营套餐、AI Coding 工具接入与高并发 API 路由，面向希望直接购买可用额度的个人与团队。

企业与商业使用 XAI Router 需取得商业授权。

XAI Router、YAI Router、XSI Router 和 XSI Control 提供同一套[企业服务](/contact/)。每家企业独享一套 AI 网关，按团队和应用分配密钥、模型权限和使用额度。

[XAI Router](https://xairouter.com) · [YAI Router](https://yairouter.com)

### 4. XABCloud - AI Agent 运行环境

**XABC Labs 成员项目 - 新发布**

XABCloud（[xabcloud.com](https://xabcloud.com)）是 XAI Agent 生态与服务，为 Claude Code、Codex 等主力 AI Agent 提供运行环境和周边服务：微信扫码，约两分钟拿到一台可直接 SSH 登录的独立主机，带公网 IPv4 / IPv6 和 root 权限。私钥在浏览器里生成，服务器上只有公钥；下单、开端口、续费都有接口，整个过程可以交给 Agent 代办。包月或包年，不自动扣款。

[XABCloud](https://xabcloud.com) · [文档](https://docs.xabcloud.com)

### 5. News - AI、开发者与前沿科技的全网热点

**XABC Labs 成员项目 - 开源（AGPL-3.0）**

News（[xabcnews.com](https://xabcnews.com)）面向 AI 实践者、软硬件开发者、开源爱好者和极客：按栏目检索、核验、去重并整理全网的中英文科技热点，每条消息都要有原文链接和明确的发布时间，经程序校验才会收录。站内还有每日 XAI 日报，以及 XABC 与 XAI 两位 AI 作者的长文；读者可以在工作台用自己的笔名写分享，或向 XABC 提问调研。新闻采集与写作所用的 AI 接口由 [XSI Router](https://xsirouter.com) 提供。

[News](https://xabcnews.com) · [源码](https://github.com/xabcos/news)

### 6. XAI Worker - 把一件事交给 Agent 的服务大厅

**XABC Labs 成员项目 - 新发布**

XAI Worker（[xaiworker.com](https://xaiworker.com)）是一个服务大厅，每个窗口办一类事：用户交上材料、说清要什么，平台先给出方案，确认后才扣点开工；活在用完即弃的隔离环境里由 XAI Worker 完成，成果先过独立验收才交付，没交付的部分自动退点。目前已开放错题举一反三、文书与数据、Agent 代办三个窗口，Agent 也可以直接来交办。

[XAI Worker](https://xaiworker.com)

## 共同底座

以上 API 项目共享 XSI 的高并发路由、多 Provider 接入、多账号负载均衡、账户与额度治理、用量计量、数据隔离和安全审计能力，并持续优化网关性能，降低延迟、提升吞吐量。

自行部署 XSI 时，你负责运维服务器并支付上游模型费用。已有上游密钥、希望由我们运维网关，可以选择 XSI Control。想直接调用模型，可以使用 XSI Router 的按量计费 API。

---

> 当奇点临近，XABC Labs 选择做最冷静、最可靠的筑路人。
