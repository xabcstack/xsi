+++
title = "GPT-6.3 Astra"
description = "OpenAI's flagship GPT-6.3 model for complex coding, visual design, and research"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-6.3-astra"
category = "llm"
apis = ["responses", "chat", "codex"]
featured = true

[[extra.specs]]
label = "Positioning"
value = "The flagship GPT-6.3 model for the hardest projects; follows your project's conventions, checks its work, and tries another approach when a check fails"

[[extra.specs]]
label = "Context Length"
value = "1,050,000 tokens"

[[extra.specs]]
label = "Max Output"
value = "128K tokens"

[[extra.specs]]
label = "Multimodal"
value = "Text, image, and audio input; text output; send audio through the Responses API"

[[extra.specs]]
label = "Reasoning Effort"
value = "low, medium, high, xhigh, max"

[[extra.specs]]
label = "Tool Calling"
value = "Function calling is supported; use Responses API for built-in tools such as web search, file search, code interpreter, and computer use"

[[extra.specs]]
label = "Cache Write Pricing"
value = "30-minute writes use the applicable cache write rate. 12-hour writes cost twice that rate. Each write is counted once."

[[extra.specs]]
label = "Fast Mode"
value = "2x the applicable token rates, including long-context pricing; Ultrafast is not supported"

[[extra.specs]]
label = "Release Date"
value = "December 11, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "May 18, 2026"

[extra.examples.codex]
label = "Codex CLI"
shell = "codex -m gpt-6.3-astra"

+++

If Astra is missing from the picker, see the [Codex CLI and app setup guide](/en/docs/tools/codex/).

Official references (verified December 11, 2026): [GPT-6.3 Astra](https://developers.openai.com/api/docs/models/gpt-6.3-astra) · [OpenAI Pricing](https://developers.openai.com/api/docs/pricing).
