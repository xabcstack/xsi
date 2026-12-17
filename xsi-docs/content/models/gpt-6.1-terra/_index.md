+++
title = "GPT-6.1 Terra"
description = "OpenAI GPT-6.1 快速、高效模型，擅长视觉推理、精确的计算机操作与清晰自然的写作"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-6.1-terra"
category = "llm"
apis = ["responses", "chat"]
featured = true

[[extra.specs]]
label = "上下文长度"
value = "1,050,000 tokens"

[[extra.specs]]
label = "最大输出"
value = "128K tokens"

[[extra.specs]]
label = "最大输入"
value = "922K tokens"

[[extra.specs]]
label = "多模态"
value = "文本、图像输入，文本输出"

[[extra.specs]]
label = "推理强度"
value = "none、low、medium（默认）、high、xhigh、max"

[[extra.specs]]
label = "工具调用"
value = "工具调用请使用 Responses API；Chat Completions 不支持工具调用"

[[extra.specs]]
label = "Fast 模式"
value = "按适用 token 价格的 2 倍计费，可叠加长上下文价格"

[[extra.specs]]
label = "发布时间"
value = "2026年10月26日"

[[extra.specs]]
label = "知识截止日期"
value = "2026年6月1日"

+++

官方资料（核对日期：2026年10月27日）：[GPT-6.1 Terra](https://developers.openai.com/api/docs/models/gpt-6.1-terra) · [OpenAI Pricing](https://developers.openai.com/api/docs/pricing).
