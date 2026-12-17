+++
title = "Claude Fable 5.2"
description = "Anthropic 最新 Fable 模型，面向复杂推理与长程智能体任务，支持 Fast 模式"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-fable-5-2"
category = "llm"
apis = ["messages", "claude-code"]
featured = true

[[extra.specs]]
label = "上下文长度"
value = "1M tokens"

[[extra.specs]]
label = "最大输出"
value = "128K tokens"

[[extra.specs]]
label = "多模态"
value = "文本、图像输入，文本输出"

[[extra.specs]]
label = "自适应思考"
value = "始终开启；省略 thinking，使用 output_config.effort 控制深度（默认 high）"

[[extra.specs]]
label = "工具调用"
value = "使用 tool_choice=auto；不支持强制 any/tool 选项"

[[extra.specs]]
label = "Fast 模式"
value = "按 token 价格的 2 倍计费"

[[extra.specs]]
label = "发布时间"
value = "2026年11月9日"

[[extra.specs]]
label = "知识截止日期"
value = "2026年6月"

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
export ANTHROPIC_AUTH_TOKEN=YOUR_API_KEY
export ANTHROPIC_BASE_URL=https://api.xsirouter.com
claude --model claude-fable-5-2
'''

+++

官方资料（核对日期：2026年11月10日）：[Claude Fable 5.2](https://platform.claude.com/docs/en/models/fable-5-2/overview) · [Anthropic Pricing](https://platform.claude.com/docs/en/about-claude/pricing).
