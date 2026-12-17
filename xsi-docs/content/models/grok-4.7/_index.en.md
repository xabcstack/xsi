+++
title = "Grok-4.7"
description = "xAI's latest flagship with a 500K context window, stronger performance on long coding tasks, self-verification, and knowledge work"
template = "model-detail.html"
aliases = ["/en/models/grok-4.6/"]

[extra]
icon = "/images/models/xai.svg"
provider = "xAI"
model_id = "grok-4.7"
category = "llm"
apis = ["responses", "chat", "messages"]

[[extra.specs]]
label = "Context Length"
value = "500K tokens"

[[extra.specs]]
label = "Model Type"
value = "Large Language Model (LLM)"

[[extra.specs]]
label = "Multimodal"
value = "Text and image input; text output"

[[extra.specs]]
label = "Output Length"
value = "No separate text output limit"

[[extra.specs]]
label = "Special Capabilities"
value = "Function calling, Web / X search, code execution"

[[extra.specs]]
label = "Reasoning"
value = "Low, medium, high (default), or xhigh"

[[extra.specs]]
label = "Release Date"
value = "September 21, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "May 2026"
+++

## Model highlights

Grok 4.7 uses a larger base model trained for longer coding, agentic, and knowledge-work tasks. It improves self-verification, long-context management, and document and presentation creation. See the [official announcement](https://x.ai/news/grok-4-7).

## API usage

- Use model ID `grok-4.7` with the Responses API or Chat Completions.
- The Responses API automatically returns `reasoning.encrypted_content`, even without an explicit `include`. When managing conversation history yourself, pass reasoning items unchanged in the next request's `input`.
- Once the prompt reaches 200K tokens, long-context pricing applies to the entire request. The API examples and base prices on this page use the standard model.

Grok 4.7 Fast is available only in Cursor and Grok Build, with no public xAI API access.

References: [Model overview](https://docs.x.ai/developers/grok-4-7), [model pricing](https://docs.x.ai/developers/models/grok-4.7).
