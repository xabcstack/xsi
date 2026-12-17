+++
title = "GPT-5.6 Luna"
description = "OpenAI's efficient GPT-5.6 reasoning model for cost-sensitive, high-volume workloads, with a 1.05M-token context window and text and image input"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-5.6-luna"
category = "llm"
apis = ["responses", "chat"]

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
value = "Designed for cost-sensitive, high-volume workloads, roughly corresponding to the nano tier in earlier GPT-5 families"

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
value = "gpt-5.6-luna"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "February 16, 2026"
+++
