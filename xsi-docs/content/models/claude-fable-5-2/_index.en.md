+++
title = "Claude Fable 5.2"
description = "Anthropic's latest Fable model for demanding reasoning and long-horizon agentic work, with fast mode support"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-fable-5-2"
category = "llm"
apis = ["messages", "claude-code"]
featured = true

[[extra.specs]]
label = "Context Length"
value = "1M tokens"

[[extra.specs]]
label = "Max Output"
value = "128K tokens"

[[extra.specs]]
label = "Multimodal"
value = "Text and image input; text output"

[[extra.specs]]
label = "Adaptive Thinking"
value = "Always on; omit thinking and control depth with output_config.effort (default: high)"

[[extra.specs]]
label = "Tool Calling"
value = "Use tool_choice=auto; forced any/tool choices are unsupported"

[[extra.specs]]
label = "Fast Mode"
value = "2x token rates"

[[extra.specs]]
label = "Release Date"
value = "November 9, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "June 2026"

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
export ANTHROPIC_AUTH_TOKEN=YOUR_API_KEY
export ANTHROPIC_BASE_URL=https://api.xsirouter.com
claude --model claude-fable-5-2
'''

+++

Official references (verified November 10, 2026): [Claude Fable 5.2](https://platform.claude.com/docs/en/models/fable-5-2/overview) · [Anthropic Pricing](https://platform.claude.com/docs/en/about-claude/pricing).
