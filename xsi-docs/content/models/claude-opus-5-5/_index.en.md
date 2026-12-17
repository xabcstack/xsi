+++
title = "Claude Opus 5.5"
description = "Anthropic's latest Opus model for long-running coding agents and knowledge work, with always-on adaptive thinking"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-opus-5-5"
category = "llm"
apis = ["messages", "claude-code"]
featured = true

[[extra.specs]]
label = "Context Length"
value = "1M tokens; standard rates across the full window"

[[extra.specs]]
label = "Max Output"
value = "128K tokens"

[[extra.specs]]
label = "Multimodal"
value = "Text and image input; text output"

[[extra.specs]]
label = "Adaptive Thinking"
value = "Always on; omit thinking and control depth with output_config.effort (default: medium)"

[[extra.specs]]
label = "Tool Calling"
value = "Use tool_choice=auto; forced any/tool choices are unsupported"

[[extra.specs]]
label = "Fast Mode"
value = "2x token rates; upstream research preview"

[[extra.specs]]
label = "Release Date"
value = "September 22, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "June 2026"

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
export ANTHROPIC_AUTH_TOKEN=YOUR_API_KEY
export ANTHROPIC_BASE_URL=https://api.xsirouter.com
claude --model claude-opus-5-5
'''

+++

Official references (verified September 30, 2026): [Claude Opus 5.5](https://platform.claude.com/docs/en/models/opus-5-5/overview) · [Anthropic Pricing](https://platform.claude.com/docs/en/about-claude/pricing).
