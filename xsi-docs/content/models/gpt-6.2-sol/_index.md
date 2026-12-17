+++
title = "GPT-6.2 Sol"
description = "OpenAI GPT-6.2 系列主力模型，面向日常编程、知识工作与大规模智能体"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-6.2-sol"
category = "llm"
apis = ["responses", "chat"]
featured = true

[[extra.specs]]
label = "模型定位"
value = "GPT-6.2 系列的日常主力模型，兼顾能力与成本"

[[extra.specs]]
label = "上下文长度"
value = "1,050,000 tokens"

[[extra.specs]]
label = "最大输出"
value = "128K tokens"

[[extra.specs]]
label = "多模态"
value = "文本、图像输入，文本输出"

[[extra.specs]]
label = "推理强度"
value = "low、medium、high、xhigh、max，新集成建议从 medium 开始；不支持 none 或 minimal"

[[extra.specs]]
label = "工具调用"
value = "工具调用请使用 Responses API；Chat Completions 不支持工具调用"

[[extra.specs]]
label = "Fast 模式"
value = "按适用 token 价格的 2 倍计费，可叠加长上下文价格"

[[extra.specs]]
label = "发布时间"
value = "2026年11月17日"

[[extra.specs]]
label = "知识截止日期"
value = "2026年6月1日"

+++

官方资料（核对日期：2026年11月18日）：[GPT-6.2 Sol](https://developers.openai.com/api/docs/models/gpt-6.2-sol) · [OpenAI Pricing](https://developers.openai.com/api/docs/pricing).
