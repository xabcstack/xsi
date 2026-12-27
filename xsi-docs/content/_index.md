+++
title = "𝐗𝐒𝐈 𝐑𝐨𝐮𝐭𝐞𝐫"

[extra]
title_addition = "按量计费的模型 API 与开源 AI 网关"
lead = "无需自备上游密钥，按用量调用模型 API。也可自行部署开源网关 XSI，免费商用。"
url_button = "打开账户控制台"

[[extra.menu.main]]
name = "文档"
section = "docs"
url = "/docs/getting-started/introduction/"
weight = 10

[[extra.menu.main]]
name = "部署"
section = "deployment"
url = "/docs/deployment/docker-compose/"
weight = 20

[[extra.menu.main]]
name = "模型"
section = "models"
url = "/models/"
weight = 40

[[extra.menu.main]]
name = "博客"
section = "blog"
url = "/blog/"
weight = 50

[[extra.menu.main]]
name = "服务"
section = "services"
url = "/services/"
weight = 52

[[extra.menu.main]]
name = "企业服务"
section = "contact"
url = "/contact/"
weight = 55

[[extra.menu.main]]
name = "年度授权"
section = "supporters"
url = "/supporters/"
weight = 58

[[extra.menu.main]]
name = "商店"
section = "store"
url = "https://store.xabclabs.com/"
weight = 59

[[extra.menu.main]]
name = "社区"
section = "community"
url = "https://community.xabclabs.com/"
weight = 60

[[extra.menu.main]]
name = "关于"
section = "about"
url = "/about/"
weight = 70

[[extra.list]]
icon = "routing"
title = "原生协议"
content = "沿用 OpenAI、Anthropic、Gemini 和 DeepSeek 原生接口。"

[[extra.list]]
icon = "zap"
title = "流式转发"
content = "在内存中路由请求，实时转发响应，异步结算用量。"

[[extra.list]]
icon = "shuffle"
title = "故障切换"
content = "按模型分配 Key 池，保持会话，失败时自动重试或切换。"

[[extra.list]]
icon = "users"
title = "租户隔离"
content = "按租户隔离账号，逐级分配子账号权限和额度。"

[[extra.list]]
icon = "bar-chart-2"
title = "分项计费"
content = "分别计量缓存、推理、图片、视频和搜索用量。"

[[extra.list]]
icon = "lock"
title = "零数据保留（ZDR）"
content = "不存储请求和回复内容，加密保存上游 Key。"

+++
