+++
title = "Enterprise services · AI API infrastructure"
description = "Dedicated AI gateway with team budgets. Base includes 2 US ChatGPT Pro accounts and a dedicated line for ¥6,000/month. Fully Managed includes 4 accounts, a dedicated line and hosting for ¥10,000/month."
template = "contact.html"

[extra]
service = "Enterprise services"
headline = "One AI gateway for every team"
intro = "Connect multiple model providers through one API endpoint. Give each team and application its own keys, permissions and budget. See which models each project uses and how much it spends."
view_plans = "See plans and pricing"
talk = "Talk to sales"
allocation_title = "Monthly AI budget"
example = "Example"
teams = [
  { name = "Engineering", policy = "Codex with per-developer quotas", share = 50 },
  { name = "Support", policy = "Ticket agent with model and IP limits", share = 30 },
  { name = "Data", policy = "Rate limits for batch jobs", share = 20 },
]

plans_title = "Enterprise plans"
included = "Both plans include a dedicated AI gateway and image app. Connect existing providers and track budgets and costs by team."
per_month = "/ month"
badge = "Recommended"
scope = "Both monthly plans include the listed ChatGPT Pro subscriptions and a dedicated line. Claude, Grok, DeepSeek and other models are optional add-ons, quoted separately."
compare_title = "Compare all plans"
item = "Feature"
comparison = [
  { label = "Price", key = "price" },
  { label = "Included accounts", key = "accounts" },
  { label = "Tier and connection", key = "access" },
  { label = "Deployment", key = "deployment" },
  { label = "Accounts and keys", key = "pool" },
  { label = "Other models", key = "providers" },
  { label = "Team access and quotas", key = "policy" },
  { label = "Operations and updates", key = "maintenance" },
  { label = "Image generation and editing", key = "images" },
]

teams_title = "From issuing keys to reviewing costs"
features = [
  { icon = "users", title = "Delegate access", body = "Create a subaccount for each department. Team leads can issue keys to people and apps within their permissions. Disable individual accounts when people leave." },
  { icon = "shield", title = "Set project budgets", body = "Grant or reclaim credits in bulk and set daily and monthly limits. Restrict test projects to selected models and production apps to approved endpoints and IPs." },
  { icon = "routing", title = "Handle traffic spikes", body = "Configure load balancing and failover for live support and separate rate limits for batch jobs. Change model mappings at the gateway when switching providers." },
  { icon = "bar-chart-2", title = "Trace changes in spend", body = "Review costs by subaccount and date. Check requests and tokens by model to see which team needs more budget next month." },
]
integrations = [
  { label = "Apps and agents", items = "Use OpenAI Responses, Chat Completions, Anthropic Messages or native Gemini APIs for support agents, knowledge bases and automated workflows." },
  { label = "Developer tools", items = "Codex CLI and app, Claude Code, Gemini CLI, OpenCode, Cline, Roo Code and OpenClaw" },
  { label = "Optional models", items = "Claude, Grok, DeepSeek, Gemini, Qwen, GLM, Kimi, MiniMax and Doubao" },
  { label = "Existing providers", items = "Bring keys for Volcengine Ark, Alibaba Cloud Model Studio, Baidu Qianfan or Tencent Cloud, or connect self-hosted vLLM and Ollama services." },
  { label = "Design and marketing", items = "Generate product images and edit campaign assets in the standalone app. Jobs run in the background and use separate image credits." },
]

steps_title = "Start with one team"
steps = [
  { title = "Choose a use case", body = "Tell us which teams, models and applications to connect and roughly how much traffic you expect." },
  { title = "Deploy the gateway", body = "We confirm the infrastructure, deploy your gateway and image app, then connect the included accounts." },
  { title = "Assign access", body = "Create subaccounts for people and apps. Choose models, quotas and rate limits for each." },
  { title = "Test a real workflow", body = "Send requests from a coding tool or production app, check usage and costs in the console, then scale as needed." },
]
direct_title = "Plan your AI deployment"
direct_hint = "Email us or use WeChat. Share your use case, team size and available servers so we can recommend a setup and estimate costs. We also handle invoicing and company payments."
inquiry = "XAI Router, YAI Router, XSI Router and XSI Control offer the same enterprise service. Each site maintains separate online accounts, API keys and balances."
mail_subject = "Enterprise AI API deployment inquiry"
mail_body = "Please recommend a plan and send us a quote.\r\n\r\nTeam size and use cases\r\nModels and expected traffic\r\nAvailable servers and model providers\r\nOther requirements"
wechat = "WeChat QR code for enterprise sales"
wechat_hint = "Scan to add us on WeChat and mention enterprise services."
related_title = "Related guides"
related = [
  { label = "Account hierarchy", path = "docs/concepts/user-hierarchy/" },
  { label = "Access control", path = "docs/concepts/access-control/" },
  { label = "Account console", path = "docs/consoles/manage-console/" },
  { label = "Gateway architecture", path = "docs/concepts/architecture/" },
]

[[extra.plans]]
name = "Enterprise Base"
price = "¥6,000"
accounts = "Includes 2 ChatGPT Pro accounts"
access = "US region · US$200/month per account · Dedicated line"
fit = "For teams with servers and an administrator to manage model access."
features = [
  "We deploy on your servers and install regular updates.",
  "You manage provider accounts and add existing model services.",
  "You allocate credits and track usage by team, project or person.",
]
cta = "Ask about Base"
deployment = "Dedicated, on your servers"
pool = "Your team"
providers = "Optional, connected by your team"
policy = "You configure access"
maintenance = "We install regular updates"
images = "Standalone app"

[[extra.plans]]
name = "Fully Managed"
featured = true
price = "¥10,000"
accounts = "Includes 4 ChatGPT Pro accounts"
access = "US$200/month per account · Dedicated line"
fit = "Double the number of Pro accounts and let us run the gateway."
features = [
  "We supply the servers, deploy, monitor and upgrade the system.",
  "We manage provider accounts and connect the models you select.",
  "We configure access, budgets and rate limits and investigate usage spikes.",
]
cta = "Ask about Fully Managed"
deployment = "Dedicated, on our servers"
pool = "Our team"
providers = "Optional, set up and managed by us"
policy = "We apply your policies"
maintenance = "We run and upgrade the system"
images = "Standalone app"

[extra.custom]
name = "Enterprise Custom"
summary = "Need dedicated clusters, private networks or local infrastructure? We plan for peak traffic and can integrate your billing and audit systems."
cta = "Request a quote"
price = "Custom quote"
accounts = "By agreement"
access = "By agreement"
deployment = "Dedicated cluster or private network"
pool = "By agreement"
providers = "Custom integrations"
policy = "Internal integrations available"
maintenance = "Agreed maintenance windows"
images = "Customizable"

[extra.online]
byok = true
name = "Bring your own keys"
summary = "Create a tenant on a free or paid plan. We host the gateway. You add your keys and pay your model providers directly."
cta = "Create a tenant"
price = "Hosting plan plus provider fees"
accounts = "—"
access = "—"
deployment = "Hosted tenant"
pool = "Your team"
providers = "Your own keys"
policy = "You configure access"
maintenance = "Platform"
images = "No standalone app"
+++
