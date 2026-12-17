+++
title = "GPT-5.6 Sol"
description = "OpenAI's flagship GPT-5.6 reasoning model for complex professional work, coding, and agentic workflows, with a 1.05M-token context window and text and image input"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-5.6-sol"
category = "llm"
apis = ["responses", "chat"]
featured = true

[[extra.specs]]
label = "Context Length"
value = "1,050,000 tokens"

[[extra.specs]]
label = "Max Input"
value = "922K tokens"

[[extra.specs]]
label = "Max Output"
value = "128K tokens"

[[extra.specs]]
label = "Positioning"
value = "Flagship GPT-5.6 model for complex professional work; the gpt-5.6 alias routes to this model"

[[extra.specs]]
label = "Multimodal"
value = "Supports text and image input, text output"

[[extra.specs]]
label = "Reasoning Effort"
value = "Supports none, low, medium (default), high, xhigh, and max"

[[extra.specs]]
label = "Caching Support"
value = "Supports cache reads and writes; cache writes cost 1.25x the uncached input rate"

[[extra.specs]]
label = "Snapshot"
value = "gpt-5.6-sol"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "February 16, 2026"
+++
