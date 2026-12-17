+++
title = "Claude Sonnet 5.5"
description = "Anthropic Sonnet 5.5，面向日常编程、文档制作与快速迭代，默认开启自适应思考"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-sonnet-5-5"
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
value = "默认开启；省略 thinking，使用 output_config.effort 控制深度（Claude API 默认 high）"

[[extra.specs]]
label = "工具调用"
value = "使用 tool_choice=auto；不支持强制 any/tool 选项"

[[extra.specs]]
label = "关闭预先思考"
value = "设置 thinking.type=between_tools，配合 low、medium 或 high effort；不支持 disabled"

[[extra.specs]]
label = "发布时间"
value = "2026年9月28日"

[[extra.specs]]
label = "知识截止日期"
value = "2026年6月"

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
export ANTHROPIC_AUTH_TOKEN=YOUR_API_KEY
export ANTHROPIC_BASE_URL=https://api.xsirouter.com
claude --model claude-sonnet-5-5
'''

+++

官方资料（核对日期：2026年9月30日）：[Claude Sonnet 5.5](https://platform.claude.com/docs/en/models/sonnet-5-5/overview) · [Anthropic Pricing](https://platform.claude.com/docs/en/about-claude/pricing).

接入已有应用时，请检查 [Sonnet 5.5 的思考与工具调用变更](https://platform.claude.com/docs/en/models/sonnet-5-5/whats-new-sonnet-5-5)。
