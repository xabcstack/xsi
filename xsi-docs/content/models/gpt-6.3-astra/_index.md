+++
title = "GPT-6.3 Astra"
description = "OpenAI GPT-6.3 系列旗舰模型，面向复杂编程、视觉设计与研究"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-6.3-astra"
category = "llm"
apis = ["responses", "chat", "codex"]
featured = true

[[extra.specs]]
label = "模型定位"
value = "GPT-6.3 系列旗舰模型，适合最复杂的项目；会遵循项目约定、检查自己的结果，检查未通过时换一种做法"

[[extra.specs]]
label = "上下文长度"
value = "1,050,000 tokens"

[[extra.specs]]
label = "最大输出"
value = "128K tokens"

[[extra.specs]]
label = "多模态"
value = "文本、图像、音频输入，文本输出；音频输入请使用 Responses API"

[[extra.specs]]
label = "推理强度"
value = "low、medium、high、xhigh、max"

[[extra.specs]]
label = "工具调用"
value = "支持函数调用；网页搜索、文件搜索、代码解释器、计算机操作等内置工具请使用 Responses API"

[[extra.specs]]
label = "缓存写入计费"
value = "30 分钟写入按对应上下文档位的缓存写入价计费，12 小时写入按该价格的 2 倍计费。写入不重复计入普通输入。"

[[extra.specs]]
label = "Fast 模式"
value = "按适用 token 价格的 2 倍计费，可叠加长上下文价格；不支持 Ultrafast"

[[extra.specs]]
label = "发布时间"
value = "2026年12月11日"

[[extra.specs]]
label = "知识截止日期"
value = "2026年5月18日"

[extra.examples.codex]
label = "Codex CLI"
shell = "codex -m gpt-6.3-astra"

+++

如果选择器中没有 Astra，请查看 [Codex CLI / App 接入指南](/docs/tools/codex/)。

官方资料（核对日期：2026年12月11日）：[GPT-6.3 Astra](https://developers.openai.com/api/docs/models/gpt-6.3-astra) · [OpenAI Pricing](https://developers.openai.com/api/docs/pricing).
