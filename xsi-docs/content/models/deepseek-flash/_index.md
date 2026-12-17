+++
title = "DeepSeek Flash"
description = "DeepSeek 面向高并发、低延迟场景的 Flash 模型，支持文本输入与文本输出"
template = "model-detail.html"

[extra]
icon = "/images/models/deepseek.svg"
provider = "DeepSeek"
model_id = "deepseek-flash"
category = "llm"
apis = ["chat", "messages", "responses"]

[[extra.specs]]
label = "模型类型"
value = "大语言模型 (LLM)"

[[extra.specs]]
label = "多模态"
value = "支持文本输入，文本输出"

[[extra.specs]]
label = "缓存支持"
value = "支持缓存输入计费（Cached Input）"

[[extra.specs]]
label = "定位"
value = "面向低延迟、高并发、成本敏感场景优化"

[[extra.specs]]
label = "提供方"
value = "DeepSeek"
+++
