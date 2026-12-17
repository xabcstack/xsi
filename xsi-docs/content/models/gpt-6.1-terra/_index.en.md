+++
title = "GPT-6.1 Terra"
description = "OpenAI's fast, efficient GPT-6.1 model for visual reasoning, precise computer use, and clear, natural writing"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-6.1-terra"
category = "llm"
apis = ["responses", "chat"]
featured = true

[[extra.specs]]
label = "Context Length"
value = "1,050,000 tokens"

[[extra.specs]]
label = "Max Output"
value = "128K tokens"

[[extra.specs]]
label = "Max Input"
value = "922K tokens"

[[extra.specs]]
label = "Multimodal"
value = "Text and image input; text output"

[[extra.specs]]
label = "Reasoning Effort"
value = "none, low, medium (default), high, xhigh, max"

[[extra.specs]]
label = "Tool Calling"
value = "Use Responses API for tool calling; Chat Completions does not support tool calls"

[[extra.specs]]
label = "Fast Mode"
value = "2x the applicable token rates, including long-context pricing"

[[extra.specs]]
label = "Release Date"
value = "October 26, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "June 1, 2026"

+++

Official references (verified October 27, 2026): [GPT-6.1 Terra](https://developers.openai.com/api/docs/models/gpt-6.1-terra) · [OpenAI Pricing](https://developers.openai.com/api/docs/pricing).
