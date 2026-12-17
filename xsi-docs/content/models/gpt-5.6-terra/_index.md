+++
title = "GPT-5.6 Terra"
description = "OpenAI GPT-5.6 系列均衡型推理模型，在智能、速度与成本之间取得平衡，支持 105 万 tokens 上下文及文本、图像输入"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-5.6-terra"
category = "llm"
apis = ["responses", "chat"]

[[extra.specs]]
label = "上下文长度"
value = "1,050,000 tokens"

[[extra.specs]]
label = "最大输入"
value = "922K tokens"

[[extra.specs]]
label = "最大输出"
value = "128K tokens"

[[extra.specs]]
label = "模型定位"
value = "兼顾智能与成本，约对应早期 GPT-5 系列的 mini 档"

[[extra.specs]]
label = "多模态"
value = "支持文本和图像输入，文本输出"

[[extra.specs]]
label = "推理强度"
value = "支持 none、low、medium（默认）、high、xhigh 与 max"

[[extra.specs]]
label = "缓存支持"
value = "支持缓存读取和缓存写入；缓存写入按未缓存输入价格的 1.25 倍计费"

[[extra.specs]]
label = "模型快照"
value = "gpt-5.6-terra"

[[extra.specs]]
label = "知识截止日期"
value = "2026年2月16日"
+++
