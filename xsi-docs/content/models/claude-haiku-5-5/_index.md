+++
title = "Claude Haiku 5.5"
description = "Anthropic 最新 Haiku 模型，面向低延迟、高吞吐任务，支持 1M 上下文并按 100K 输入分档计费"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-haiku-5-5"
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
value = "默认开启；省略 thinking 或使用 adaptive，通过 output_config.effort 控制深度（默认 medium）"

[[extra.specs]]
label = "分档口径"
value = "总输入包含普通输入、缓存读取和缓存写入 token；恰好 100,000 tokens 仍使用短上下文价格"

[[extra.specs]]
label = "采样参数"
value = "省略 temperature、top_p、top_k；不再使用 thinking.type=enabled 和 budget_tokens"

[[extra.specs]]
label = "工具调用"
value = "支持 auto、any 和指定工具；强制工具调用时响应不包含 thinking 块"

[[extra.specs]]
label = "发布时间"
value = "2026年10月7日"

[[extra.specs]]
label = "知识截止日期"
value = "2026年6月"

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
export ANTHROPIC_AUTH_TOKEN=YOUR_API_KEY
export ANTHROPIC_BASE_URL=https://api.xsirouter.com
claude --model claude-haiku-5-5
'''

+++

官方资料（核对日期：2026年10月8日）：[Claude Haiku 5.5](https://platform.claude.com/docs/en/models/haiku-5-5/overview) · [Anthropic Pricing](https://platform.claude.com/docs/en/about-claude/pricing)。

从 Haiku 4.5 升级时，请参阅[官方迁移指南](https://platform.claude.com/docs/en/models/haiku-5-5/migration-guide)。返回内容可能先包含思考块，示例按 `type` 提取文本；`max_tokens` 需要为思考和文本输出共同预留空间。
