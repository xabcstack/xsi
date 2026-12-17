+++
title = "Claude Opus 5.5"
description = "Anthropic 最新 Opus 模型，面向长时间运行的编程智能体与知识工作，自适应思考始终开启"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-opus-5-5"
category = "llm"
apis = ["messages", "claude-code"]
featured = true

[[extra.specs]]
label = "上下文长度"
value = "1M tokens，全上下文按标准价格计费"

[[extra.specs]]
label = "最大输出"
value = "128K tokens"

[[extra.specs]]
label = "多模态"
value = "文本、图像输入，文本输出"

[[extra.specs]]
label = "自适应思考"
value = "始终开启；省略 thinking，使用 output_config.effort 控制深度（默认 medium）"

[[extra.specs]]
label = "工具调用"
value = "使用 tool_choice=auto；不支持强制 any/tool 选项"

[[extra.specs]]
label = "Fast 模式"
value = "按 token 价格的 2 倍计费；上游处于研究预览阶段"

[[extra.specs]]
label = "发布时间"
value = "2026年9月22日"

[[extra.specs]]
label = "知识截止日期"
value = "2026年6月"

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
export ANTHROPIC_AUTH_TOKEN=YOUR_API_KEY
export ANTHROPIC_BASE_URL=https://api.xsirouter.com
claude --model claude-opus-5-5
'''

+++

官方资料（核对日期：2026年9月30日）：[Claude Opus 5.5](https://platform.claude.com/docs/en/models/opus-5-5/overview) · [Anthropic Pricing](https://platform.claude.com/docs/en/about-claude/pricing).
