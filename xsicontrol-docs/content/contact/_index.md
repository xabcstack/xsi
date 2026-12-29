+++
title = "企业服务 · 企业级 AI API 底座"
description = "企业独享 AI API 网关，按团队分配密钥和额度，按项目核算成本。基础版 ¥6,000/月含 2 个美区 ChatGPT Pro 账号和专线，全托管版 ¥10,000/月含 4 个 ChatGPT Pro 账号、专线和服务器。每个账号均为 200 美元/月档。"
template = "contact.html"

[extra]
service = "企业服务"
headline = "企业级 AI API 底座"
intro = "用一个 API 入口接入多家模型服务。为每个团队和应用分配密钥、模型权限和预算，随时看清哪个项目用了什么模型、花了多少钱。"
view_plans = "查看套餐与价格"
talk = "咨询部署方案"
allocation_title = "团队月度预算分配"
example = "示例"
teams = [
  { name = "研发团队", policy = "Codex 编程，按成员分配额度", share = 50 },
  { name = "客服系统", policy = "工单助手，限定模型和来源 IP", share = 30 },
  { name = "数据团队", policy = "批量处理，限制每分钟请求数", share = 20 },
]

plans_title = "企业套餐"
included = "每家企业独享一套 AI 网关和生图应用。两档都能接入已有模型服务，按团队分配额度、核算费用。"
per_month = "/ 月"
badge = "推荐"
scope = "两档月费均含上述 ChatGPT Pro 订阅和专线。Claude、Grok、DeepSeek 等主流模型可额外选配，费用按所选配置另行确认。"
compare_title = "查看完整套餐对比"
item = "对比项"
comparison = [
  { label = "价格", key = "price" },
  { label = "包含账号", key = "accounts" },
  { label = "账号规格与接入", key = "access" },
  { label = "部署方式", key = "deployment" },
  { label = "账号池与密钥", key = "pool" },
  { label = "其他模型", key = "providers" },
  { label = "团队权限与额度", key = "policy" },
  { label = "运维与升级", key = "maintenance" },
  { label = "生图与修图", key = "images" },
]

teams_title = "从发放密钥到核对账单"
features = [
  { icon = "users", title = "让负责人管理团队权限", body = "企业按部门开子账户，负责人在授权范围内给成员和应用发密钥。人员变动时，单独停用对应账户即可。" },
  { icon = "shield", title = "为每个项目设预算", body = "批量发放或回收额度，设置日限额和月限额。为测试项目限定可用模型，为生产应用限制接口和来源 IP。" },
  { icon = "routing", title = "高峰期按应用分配流量", body = "为在线客服配置负载均衡和故障切换，给批处理任务单独限速。更换上游模型时，可在网关调整模型映射。" },
  { icon = "bar-chart-2", title = "找到费用增长的原因", body = "按日期查看各子账户的用量和费用，再按模型核对请求数与 Token 消耗，决定下个月给哪个团队增加额度。" },
]
integrations = [
  { label = "业务应用与 Agent", items = "沿用 OpenAI Responses、Chat Completions、Anthropic Messages 或 Gemini 原生接口，接入客服、知识库和自动化流程。" },
  { label = "研发工具", items = "Codex CLI / App、Claude Code、Gemini CLI、OpenCode、Cline、Roo Code、OpenClaw" },
  { label = "可选扩展模型", items = "Claude、Grok、DeepSeek、Gemini、通义千问、GLM、Kimi、MiniMax、豆包等" },
  { label = "企业已有资源", items = "可使用自备密钥接入火山方舟、阿里云百炼、百度千帆、腾讯云，或接入自建的 vLLM、Ollama 服务。" },
  { label = "设计与运营", items = "使用独立生图应用生成商品配图、编辑营销素材，图片任务在后台运行，按图点分配和计费。" },
]

steps_title = "从第一个团队开始部署"
steps = [
  { title = "选定首批场景", body = "告诉我们哪些团队要用、要接哪些模型和应用，以及大致的调用量。" },
  { title = "部署专属环境", body = "确认服务器和接入方案后，我们部署网关和生图应用，接入套餐资源。" },
  { title = "分配团队额度", body = "为成员和应用创建子账户，分别设置模型权限、额度和速率限制。" },
  { title = "用真实请求验收", body = "用编程工具或业务系统发起调用，在控制台核对用量和费用，再按需扩容。" },
]
direct_title = "获取部署建议和报价"
direct_hint = "发邮件或加微信，告诉我们使用场景、团队人数和现有服务器情况。我们会帮你评估配置与费用，也可咨询对公付款和开票。"
inquiry = "XAI Router、YAI Router、XSI Router 和 XSI Control 提供同一套企业服务。各站在线账户、API 密钥和余额分别管理。"
mail_subject = "咨询企业 AI API 部署方案"
mail_body = "我们想了解企业服务，烦请推荐套餐并提供报价。\r\n\r\n团队人数与使用场景\r\n所需模型与预计调用量\r\n现有服务器和模型资源\r\n其他要求"
wechat = "企业服务微信二维码"
wechat_hint = "扫码添加微信，备注“企业服务”"
related_title = "相关资料"
related = [
  { label = "账户层级", path = "docs/concepts/user-hierarchy/" },
  { label = "访问控制", path = "docs/concepts/access-control/" },
  { label = "账户管理控制台", path = "docs/consoles/manage-console/" },
  { label = "网关架构", path = "docs/concepts/architecture/" },
]

[[extra.plans]]
name = "企业基础版"
price = "¥6,000"
accounts = "含 2 个 ChatGPT Pro 账号"
access = "美区账号 · 每个 200 美元/月 · 含专线"
fit = "适合已有服务器、希望自己管理模型和成员的团队。"
features = [
  "你提供服务器，我们负责部署和定期升级",
  "你管理账号池，接入已有模型服务",
  "按部门、项目或成员分配额度并查看用量",
]
cta = "咨询企业基础版"
deployment = "企业提供服务器，独立部署"
pool = "企业自管"
providers = "按需选配，企业自行接入"
policy = "企业自主配置"
maintenance = "我们定期升级"
images = "独立应用"

[[extra.plans]]
name = "全托管版"
featured = true
price = "¥10,000"
accounts = "含 4 个 ChatGPT Pro 账号"
access = "每个 200 美元/月 · 含专线"
fit = "Pro 账号数量翻倍，服务器和日常运维也交给我们。"
features = [
  "我们提供服务器，负责部署、巡检和升级",
  "我们管理账号池，接入你选配的模型",
  "按团队配置模型权限、额度与限速，排查用量异常",
]
cta = "咨询全托管版"
deployment = "我们提供服务器，独立部署"
pool = "我们负责日常管理"
providers = "按需选配，我们负责接入和维护"
policy = "我们按需配置"
maintenance = "我们负责日常运维和升级"
images = "独立应用"

[extra.custom]
name = "企业定制"
summary = "需要独立集群、内网隔离或国产化适配？我们按峰值并发规划容量，可对接内部计费和审计系统。"
cta = "获取定制报价"
price = "按规模报价"
accounts = "按需配置"
access = "按需配置"
deployment = "独立集群或内网部署"
pool = "按方案确定"
providers = "定制适配"
policy = "可对接内部系统"
maintenance = "约定维护窗口"
images = "可定制"

[extra.online]
byok = true
name = "自备密钥托管"
summary = "开通租户后使用自己的模型密钥。我们托管网关，你直接与模型服务商结算费用，有免费和付费方案。"
cta = "开通租户"
price = "按托管方案，模型费用另计"
accounts = "—"
access = "—"
deployment = "在线开通租户"
pool = "企业自管"
providers = "自备密钥"
policy = "企业自主配置"
maintenance = "平台负责"
images = "无独立应用"
+++
