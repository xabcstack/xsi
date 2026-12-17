+++
title = "XSI Control 定价"
description = "比较 XSI Control 托管服务与私有部署的费用、子账号数量、请求限速和支持服务。"
template = "pricing.html"
sort_by = "weight"
weight = 1

[extra]
class = "pricing"

[[extra.hero_highlights]]
value = "99.9999%"
label = "服务可用性"

[[extra.hero_highlights]]
value = "200+"
label = "模型终端"

[[extra.hero_highlights]]
value = "24/7"
label = "运维保障"
[[extra.plans]]
type = "cloud"
name = "免费版"
subtitle = "最适合个人开发者"
price = "0"
currency = "¥"
period = "永久"
cta_url = "https://a.xsicontrol.com"
cta_label = "免费开始"
features = [
  { text = "1 个子账户" },
  { text = "RPM=60" },
  { text = "社区支持" }
]

[[extra.plans]]
type = "cloud"
name = "团队版"
subtitle = "最适合小型团队"
price = "64"
currency = "¥"
period = "月"
cta_url = "https://a.xsicontrol.com"
cta_label = "立即注册"
features = [
  { text = "16 个子账户" },
  { text = "RPM=1024" },
  { text = "专属技术支持" },
  { text = "7 天免费试用" }
]

[[extra.plans]]
type = "cloud"
badge = "推荐"
name = "团队版 Pro"
subtitle = "最适合小型团队"
price = "256"
currency = "¥"
period = "月"
cta_url = "https://a.xsicontrol.com"
cta_label = "立即注册"
features = [
  { text = "32 个子账户" },
  { text = "RPM=2048" },
  { text = "专属技术支持" },
  { text = "7 天免费试用" }
]

[[extra.plans]]
type = "onprem"
name = "独立开发者版"
subtitle = "独立开发者专属"
price = "1999"
currency = "¥"
period = "月"
cta_url = "/about/#contact-support"
cta_label = "联系我们"
features = [
  { text = "专属技术支持" },
  { text = "LLM API 网关" },
  { text = "7 天免费试用" }
]

[[extra.plans]]
type = "onprem"
name = "旗舰版"
subtitle = "最适合成长型企业"
price = "3999"
currency = "¥"
period = "月"
cta_url = "/about/#contact-support"
cta_label = "联系我们"
features = [
  { text = "账户无上限" },
  { text = "专属技术支持" },
  { text = "LLM API 网关" },
  { text = "<b>扩展接入微信/Stripe支付</b>[可选]" },
  { text = "SLA 保障" },
  { text = "7 天免费试用" }
]

[[extra.plans]]
type = "onprem"
badge = "推荐"
name = "旗舰版+"
subtitle = "AI 编码，灵活扩展"
price = "9999"
currency = "¥"
period = "月"
cta_url = "/about/#contact-support"
cta_label = "联系我们"
features = [
  { text = "Codex-Cloud / Claude-Cloud / Gemini-Cloud 扩展组件" },
  { text = "<b>无缝对接以上 AI 编码服务，极速上手</b>" },
  { text = "无缝对接 AWS Bedrock / Azure Foundry / Google Vertex 多区域负载均衡" },
  { text = "专属架构师支持" },
  { text = "<b>扩展接入微信/Stripe支付</b>[可选]" },
  { text = "SLA 保障" },
  { text = "7 天免费试用" }
]

[[extra.plans]]
type = "onprem"
name = "旗舰版+Codex Pro 2 个账号"
subtitle = "适合核心研发团队快速落地 AI 编程"
price = "6000"
currency = "¥"
period = "月"
cta_url = "/about/#contact-support"
cta_label = "联系我们"
features = [
  { text = "含 2 个 OpenAI Codex Pro 账号" },
  { text = "支持 Codex CLI / App" },
  { text = "DeepSeek / OpenAI Responses API / OpenAI Chat API / Claude API 全兼容" },
  { text = "既满足内部员工编程辅助，也支持业务 AI API 大量调用" },
  { text = "XSI 系统可扩展接入全球主流 LLM 服务商及本地私有部署模型，作为企业统一 AI API 底座" },
  { text = "专属技术支持" },
  { text = "SLA 保障" }
]

[[extra.plans]]
type = "onprem"
name = "旗舰版+Codex Pro 5 个账号"
subtitle = "适合研发团队规模化接入与统一治理"
price = "12000"
currency = "¥"
period = "月"
cta_url = "/about/#contact-support"
cta_label = "联系我们"
features = [
  { text = "含 5 个 OpenAI Codex Pro 账号" },
  { text = "支持 Codex CLI / App" },
  { text = "DeepSeek / OpenAI Responses API / OpenAI Chat API / Claude API 全兼容" },
  { text = "既满足内部员工编程辅助，也支持业务 AI API 大量调用" },
  { text = "XSI 系统可扩展接入全球主流 LLM 服务商及本地私有部署模型，作为企业统一 AI API 底座" },
  { text = "专属技术支持" },
  { text = "SLA 保障" }
]

[[extra.plans]]
type = "onprem"
badge = "推荐"
name = "旗舰版+Codex Pro 10+ 账号"
subtitle = "适合大型企业按需定制 AI 编程与 API 能力"
currency = ""
price = "定制单"
period = "月"
cta_url = "/about/#contact-support"
cta_label = "联系我们"
features = [
  { text = "支持 10+ OpenAI Codex Pro 账号按需配置" },
  { text = "支持 Codex CLI / App" },
  { text = "DeepSeek / OpenAI Responses API / OpenAI Chat API / Claude API 全兼容" },
  { text = "既满足内部员工编程辅助，也支持业务 AI API 大量调用" },
  { text = "XSI 系统可扩展接入全球主流 LLM 服务商及本地私有部署模型，作为企业统一 AI API 底座" },
  { text = "专属架构师支持" },
  { text = "SLA 保障" }
]

[[extra.benefits]]
title = "模型接入"
desc = "接入云端和本地模型，统一管理路由和审计。"

[[extra.benefits]]
title = "治理与合规"
desc = "按子账号设置额度、访问权限和密钥策略。"

[[extra.benefits]]
title = "用量监控"
desc = "实时查看用量、成本和用户排名，支持告警与报表。"
+++
