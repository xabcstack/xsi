+++
title = "GPT-6 Luna"
description = "OpenAI's efficient GPT-6 model for focused, high-volume workloads"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-6-luna"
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
value = "none, low, medium (default), high, xhigh, max"

[[extra.specs]]
label = "Tool Calling"
value = "Use Responses API for reasoning with tools; Chat Completions tool calls require reasoning_effort=none"

[[extra.specs]]
label = "Fast Mode"
value = "2x the applicable token rates, including long-context pricing"

[[extra.specs]]
label = "Release Date"
value = "September 22, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "May 18, 2026"

+++

Official references (verified September 23, 2026): [GPT-6 Luna](https://developers.openai.com/api/docs/models/gpt-6-luna) · [OpenAI Pricing](https://developers.openai.com/api/docs/pricing).
