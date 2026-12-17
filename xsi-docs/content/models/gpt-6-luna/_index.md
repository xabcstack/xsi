+++
title = "GPT-6 Luna"
description = "OpenAI GPT-6 系列高性价比模型，面向高吞吐、成本敏感任务"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-6-luna"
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
label = "多模态"
value = "文本、图像输入，文本输出"

[[extra.specs]]
label = "推理强度"
value = "none、low、medium（默认）、high、xhigh、max"

[[extra.specs]]
label = "工具调用"
value = "推理与工具调用请使用 Responses API；Chat Completions 工具调用需设置 reasoning_effort=none"

[[extra.specs]]
label = "Fast 模式"
value = "按适用 token 价格的 2 倍计费，可叠加长上下文价格"

[[extra.specs]]
label = "发布时间"
value = "2026年9月22日"

[[extra.specs]]
label = "知识截止日期"
value = "2026年5月18日"

+++

官方资料（核对日期：2026年9月23日）：[GPT-6 Luna](https://developers.openai.com/api/docs/models/gpt-6-luna) · [OpenAI Pricing](https://developers.openai.com/api/docs/pricing).
