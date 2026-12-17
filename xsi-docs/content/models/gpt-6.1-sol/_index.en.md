+++
title = "GPT-6.1 Sol"
description = "OpenAI's GPT-6.1 model for complex coding, computer use, and professional tasks"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-6.1-sol"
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
label = "Multimodal"
value = "Text and image input; text output"

[[extra.specs]]
label = "Reasoning Effort"
value = "low, medium (default), high, xhigh, max; none and minimal are unsupported"

[[extra.specs]]
label = "Tool Calling"
value = "Use Responses API for tool calling; Chat Completions does not support tool calls"

[[extra.specs]]
label = "Fast Mode"
value = "2x the applicable token rates, including long-context pricing"

[[extra.specs]]
label = "Release Date"
value = "September 29, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "April 30, 2026"

+++

Official references (verified September 30, 2026): [GPT-6.1 Sol](https://developers.openai.com/api/docs/models/gpt-6.1-sol) · [OpenAI Pricing](https://developers.openai.com/api/docs/pricing).
