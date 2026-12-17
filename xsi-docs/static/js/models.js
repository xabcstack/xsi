// Model square. Show /x-pricing base prices in their original currency:
// Rates=7 means USD, Rates=1 means CNY. Billing converts prices to CNY.
// How a model is called comes from its page: extra.apis lists the tabs and
// extra.examples supplies the page's own code, which replaces the generated
// code for that language or makes a tab of its own. A model without a page
// gets the protocols its kind implies. One base URL serves every SDK.
(() => {
  const square = document.getElementById('model-square');
  const pricing = document.querySelector('[data-live-pricing]');
  const usage = document.querySelector('[data-model-usage]');
  const host = square || pricing;
  if (!host) return;

  const base = host.dataset.api.replace(/\/+$/, '');
  const wsBase = base.replace(/^http/, 'ws');
  const zh = host.dataset.lang !== 'en';

  const t = zh ? {
    types: { all: '全部', llm: '文本', image: '图像', video: '视频', audio: '语音', embedding: '向量', rerank: '重排', moderation: '审核' },
    loading: '正在加载实时价格…',
    failed: '价格加载失败，请稍后刷新页面。',
    empty: '没有匹配的模型，试试更短的关键词或切换筛选。',
    noPrice: '暂无公开价格',
    free: '免费',
    undocumented: '该模型还没有文档页，以下为常用协议的写法，具体以厂商支持为准。',
    in: '输入', out: '输出', cacheHit: '缓存命中', cacheWrite: '缓存创建',
    unit: { m: '/ 1M tokens', image: '/ 张', second: '/ 秒', minute: '/ 分钟', call: '/ 次' },
    short: { m: '/M', image: '/张', second: '/秒', minute: '/分', call: '/次' },
    tier: (size) => `上下文 > ${size}`,
    prices: '价格', usage: '调用方式', details: '模型详情', close: '关闭',
    copy: '复制', copied: '已复制', copyId: '复制模型名',
    field: {
      InputText: '文本输入', CachedText: '缓存命中', CacheWrite: '缓存创建', OutputText: '文本输出', ReasonText: '推理输出',
      InputAudio: '音频输入', CachedAudio: '缓存音频', OutputAudio: '音频输出',
      InputImage: '图像输入', CachedImage: '缓存图像', OutputImage: '图像输出',
      Image: '每张图片', Input: '输入', Output: '输出', Call: '每次调用', Find: '检索', Page: '页面', Query: '查询',
      SizeHigh: '高质量', SizeMedium: '标准质量', SizeLow: '低成本', FastTokenMultiplier: 'Fast 倍率',
    },
  } : {
    types: { all: 'All', llm: 'Text', image: 'Image', video: 'Video', audio: 'Audio', embedding: 'Embedding', rerank: 'Rerank', moderation: 'Moderation' },
    loading: 'Loading live prices…',
    failed: 'Failed to load prices. Please refresh later.',
    empty: 'No models found. Try a shorter keyword or another filter.',
    noPrice: 'No public price yet',
    free: 'Free',
    undocumented: 'This model has no page yet. These are the common protocols; what works depends on the provider.',
    in: 'in', out: 'out', cacheHit: 'cache hit', cacheWrite: 'cache write',
    unit: { m: '/ 1M tokens', image: '/ image', second: '/ second', minute: '/ minute', call: '/ call' },
    short: { m: '/M', image: '/img', second: '/s', minute: '/min', call: '/call' },
    tier: (size) => `Context > ${size}`,
    prices: 'Pricing', usage: 'How to call', details: 'Model details', close: 'Close',
    copy: 'Copy', copied: 'Copied', copyId: 'Copy model ID',
    field: {
      InputText: 'Text input', CachedText: 'Cache hit', CacheWrite: 'Cache write', OutputText: 'Text output', ReasonText: 'Reasoning output',
      InputAudio: 'Audio input', CachedAudio: 'Cached audio', OutputAudio: 'Audio output',
      InputImage: 'Image input', CachedImage: 'Cached image', OutputImage: 'Image output',
      Image: 'Per image', Input: 'Input', Output: 'Output', Call: 'Per call', Find: 'Search', Page: 'Page', Query: 'Query',
      SizeHigh: 'High quality', SizeMedium: 'Standard quality', SizeLow: 'Low cost', FastTokenMultiplier: 'Fast multiplier',
    },
  };

  // The protocols a model page can list in extra.apis.
  const apis = {
    responses: { label: 'Responses', path: '/responses' },
    chat: { label: 'Chat Completions', path: '/chat/completions' },
    messages: { label: 'Claude Messages', path: '/messages' },
    images: { label: 'Images', path: '/images/generations' },
    embeddings: { label: 'Embeddings', path: '/embeddings' },
    moderations: { label: 'Moderations', path: '/moderations' },
    rerank: { label: 'Rerank', path: '/rerank' },
    videos: { label: 'Videos', path: '/videos/generations' },
    realtime: { label: 'Realtime', path: '/realtime' },
    live: { label: 'Live', path: '/v1/live/sessions' },
  };
  const textApis = ['chat', 'responses', 'messages'];
  const codeLabels = { curl: 'cURL', python: 'Python', node: 'Node.js', shell: 'Shell' };
  const codeRank = (code) => (Object.keys(codeLabels).indexOf(code) + 1) || 99;

  const vendors = [
    [/^(gpt|chat-latest|codex|o\d|text-embedding-3|omni-moderation|text-moderation)/, 'OpenAI'],
    [/^(claude|anthropic\/)/, 'Anthropic'],
    [/^(gemini|google\/)/, 'Google'],
    [/^grok/, 'xAI'],
    [/^deepseek/, 'DeepSeek'],
    [/^(qwen|text-embedding-v|gte-|z-image)/, 'Qwen'],
    [/^doubao/, 'Doubao'],
    [/^glm/, 'Zhipu'],
    [/^kimi/, 'Moonshot'],
    [/^minimax/, 'MiniMax'],
    [/^(mistral|magistral|codestral|pixtral)/, 'Mistral'],
    [/^(amazon\/|nova)/, 'Amazon'],
    [/^jamba/, 'AI21'],
    [/^palmyra/, 'Writer'],
    [/^sonar/, 'Perplexity'],
    [/^rerank/, 'Cohere'],
  ];

  const order = ['InputText', 'CachedText', 'CacheWrite', 'OutputText', 'ReasonText', 'Input', 'Output', 'Image',
    'InputImage', 'CachedImage', 'OutputImage', 'InputAudio', 'CachedAudio', 'OutputAudio',
    'SizeLow', 'SizeMedium', 'SizeHigh', 'Find', 'Page', 'Query', 'Call', 'FastTokenMultiplier'];

  const escapeHTML = (value) => String(value ?? '').replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

  // Returns [type shown in the filters, protocols implied by the kind].
  function classify(record) {
    const id = record.id.toLowerCase();
    if (record.category === 'VideoPricing') return ['video', ['videos']];
    if (record.category === 'ImgPricing') return ['image', ['images']];
    if (record.category === 'RerankPricing' || id.includes('rerank')) return ['rerank', ['rerank']];
    if (id.includes('embedding')) return ['embedding', ['embeddings']];
    if (id.includes('moderation')) return ['moderation', ['moderations']];
    if (id.startsWith('gpt-live')) return ['audio', ['live']];
    if (id.includes('realtime')) return ['audio', ['realtime']];
    if (record.category === 'AudioPricing' || id.startsWith('gpt-audio')) return ['audio', textApis];
    if (id.includes('image')) return ['image', ['images']];
    return ['llm', textApis];
  }

  function priceRows(record) {
    // System prices keep the public reference independent of owner/user pricing.
    // Owner-only models have no base entry, so use their unconverted prices.
    const source = record.base || record.effective || {};
    const rates = Number(source.Rates ?? record.rates?.model ?? 1);
    const rows = [];
    for (const [key, value] of Object.entries(source)) {
      if (key === 'Rates' || key === 'InputThreshold') continue;
      if (key === 'ContextTiers' && Array.isArray(value)) {
        for (const tier of value) {
          const tierRates = Number(tier.Rates) > 0 ? Number(tier.Rates) : rates;
          for (const [k, v] of Object.entries(tier)) {
            if (k !== 'InputThreshold' && k !== 'Rates' && typeof v === 'number') {
              rows.push({ key: k, value: v, rates: tierRates, tier: tier.InputThreshold });
            }
          }
        }
      } else if (value && typeof value === 'object') {
        for (const [k, v] of Object.entries(value)) {
          if (typeof v === 'number') rows.push({ key: k, value: v, rates, group: key });
        }
      } else if (typeof value === 'number') {
        rows.push({ key, value, rates });
      }
    }
    // Without size prices each image is billed at Call, and Call is charged once more per request.
    if (record.category === 'ImgPricing' && !rows.some((row) => row.group === 'Sizes')) {
      const call = rows.find((row) => row.key === 'Call');
      if (call) rows.push({ key: 'Image', value: call.value, rates: call.rates });
    }
    // Sizes and resolutions lead, smallest first; context tiers trail.
    const rank = (row) => (row.tier || 0) * 100 +
      (row.group ? (parseFloat(row.key) || 0) / 1e5 - 1 : order.indexOf(row.key) + 1 || 99);
    return rows.sort((a, b) => rank(a) - rank(b));
  }

  function unitOf(record, row) {
    if (row.group === 'Resolutions') return 'second';
    if (row.group === 'Sizes' || row.key.startsWith('Size') || row.key === 'Image') return 'image';
    if (record.category === 'VideoPricing' && row.key === 'InputImage') return 'image';
    if (record.unit === 'per_call' || ['Call', 'Find', 'Page', 'Query'].includes(row.key)) return 'call';
    if (record.unit === 'per_image') return 'image';
    if (record.unit === 'per_minute') return 'minute';
    return 'm';
  }

  function money(value, rates) {
    const symbol = rates === 7 ? '$' : '¥';
    const digits = value >= 100 ? 2 : value >= 1 ? 4 : 6;
    return `${symbol}${Number(value.toFixed(digits))}`;
  }

  function priceText(row) {
    return row.key === 'FastTokenMultiplier' ? `×${row.value}` : money(row.value, row.rates);
  }

  function tokens(n) {
    return n >= 1e6 ? `${n / 1e6}M` : `${n / 1e3}K`;
  }

  function labelOf(row) {
    const name = row.group ? row.key : t.field[row.key] || row.key;
    return row.tier ? `${t.tier(tokens(row.tier))} · ${name}` : name;
  }

  // Card pills: input/output for token models, else the first two prices.
  function pills(model) {
    const rows = priceRows(model.record).filter((row) => !row.tier && row.key !== 'FastTokenMultiplier');
    const find = (...keys) => keys.map((k) => rows.find((row) => row.key === k && !row.group)).find(Boolean);
    const input = find('InputText', 'Input');
    if (!rows.length) return { head: `<span class="price-in">${t.free}</span>`, cache: '' };
    if (model.record.unit === 'per_1m_tokens' && input) {
      const output = find('OutputText', 'Output');
      const hit = find('CachedText');
      const write = find('CacheWrite');
      return {
        head: [`<span class="price-in">${priceText(input)} ${t.in}</span>`,
          output ? `<span class="price-out">${priceText(output)} ${t.out}</span>` : ''].join(''),
        cache: [write ? `<span class="price-cache-write">${priceText(write)} ${t.cacheWrite}</span>` : '',
          hit ? `<span class="price-cache-hit">${priceText(hit)} ${t.cacheHit}</span>` : ''].join(''),
      };
    }
    return {
      head: rows.slice(0, 2).map((row) => `<span class="price-in">${row.group ? `${escapeHTML(row.key)} ` : ''}${priceText(row)}${t.short[unitOf(model.record, row)]}</span>`).join(''),
      cache: '',
    };
  }

  function priceTable(record) {
    const rows = priceRows(record);
    if (!rows.length) return `<p class="model-sheet__muted">${t.free}</p>`;
    return rows.map((row) => `
      <div class="pricing-chip">
        <span class="chip-label">${escapeHTML(labelOf(row))}</span>
        <span class="chip-value">${priceText(row)} <small>${row.key === 'FastTokenMultiplier' ? '' : t.unit[unitOf(record, row)]}</small></span>
      </div>`).join('');
  }

  function requestBody(api, id) {
    switch (api) {
      case 'responses': return { model: id, input: 'Hello' };
      case 'chat': return { model: id, messages: [{ role: 'user', content: 'Hello' }] };
      case 'messages': return { model: id, max_tokens: 4096, messages: [{ role: 'user', content: 'Hello' }] };
      case 'images': return { model: id, prompt: 'A lighthouse at dawn' };
      case 'videos': return { model: id, prompt: 'A lighthouse at dawn, slow pan' };
      case 'rerank': return { model: id, query: 'What is XSI?', documents: ['XSI is an AI API gateway.', 'Lighthouses guide ships.'] };
      default: return { model: id, input: 'Hello' };
    }
  }

  const liveStart = (id) => ({ type: 'session.start', session: { model: id } });

  function curl(api, id) {
    if (api === 'live') {
      return `npx wscat -c "${wsBase}${apis.live.path}" \\
  -H "Authorization: Bearer YOUR_API_KEY"

# After connecting, send the first frame:
${JSON.stringify(liveStart(id))}`;
    }
    if (api === 'realtime') {
      return `npx wscat -c "${wsBase}/realtime?model=${id}" \\
  -H "Authorization: Bearer YOUR_API_KEY"`;
    }
    const auth = api === 'messages'
      ? `-H "x-api-key: YOUR_API_KEY" \\
  -H "anthropic-version: 2023-06-01"`
      : '-H "Authorization: Bearer YOUR_API_KEY"';
    const fields = Object.entries(requestBody(api, id)).map(([key, value]) => `"${key}": ${JSON.stringify(value)}`);
    const call = `curl ${base}${apis[api].path} \\
  ${auth} \\
  -H "Content-Type: application/json" \\
  -d '{
    ${fields.join(',\n    ')}
  }'`;
    return api === 'videos' ? `${call}

# Poll the job with the returned request_id
curl ${base}/videos/REQUEST_ID -H "Authorization: Bearer YOUR_API_KEY"` : call;
  }

  // [python create, python print, node create, node print] per OpenAI SDK call.
  function openaiCall(api, id) {
    return {
      responses: [`resp = client.responses.create(model="${id}", input="Hello")`, 'print(resp.output_text)',
        `const resp = await client.responses.create({ model: "${id}", input: "Hello" });`, 'console.log(resp.output_text);'],
      chat: [`resp = client.chat.completions.create(
    model="${id}",
    messages=[{"role": "user", "content": "Hello"}],
)`, 'print(resp.choices[0].message.content)',
      `const resp = await client.chat.completions.create({
  model: "${id}",
  messages: [{ role: "user", content: "Hello" }],
});`, 'console.log(resp.choices[0].message.content);'],
      images: [`resp = client.images.generate(model="${id}", prompt="A lighthouse at dawn")`, 'print(resp.data[0].url or resp.data[0].b64_json[:64])',
        `const resp = await client.images.generate({ model: "${id}", prompt: "A lighthouse at dawn" });`, 'console.log(resp.data[0].url ?? resp.data[0].b64_json.slice(0, 64));'],
      embeddings: [`resp = client.embeddings.create(model="${id}", input="Hello")`, 'print(len(resp.data[0].embedding))',
        `const resp = await client.embeddings.create({ model: "${id}", input: "Hello" });`, 'console.log(resp.data[0].embedding.length);'],
      moderations: [`resp = client.moderations.create(model="${id}", input="Hello")`, 'print(resp.results[0].flagged)',
        `const resp = await client.moderations.create({ model: "${id}", input: "Hello" });`, 'console.log(resp.results[0].flagged);'],
    }[api];
  }

  function python(api, id) {
    if (api === 'messages') {
      return `import anthropic

client = anthropic.Anthropic(base_url="${base}", api_key="YOUR_API_KEY")

message = client.messages.create(
    model="${id}",
    max_tokens=4096,
    messages=[{"role": "user", "content": "Hello"}],
)
for block in message.content:
    if block.type == "text":
        print(block.text)`;
    }
    if (api === 'live') {
      return `import asyncio, json, websockets

async def main():
    async with websockets.connect(
        "${wsBase}${apis.live.path}",
        additional_headers={"Authorization": "Bearer YOUR_API_KEY"},
    ) as ws:
        await ws.send(json.dumps(${JSON.stringify(liveStart(id))}))
        print(await ws.recv())

asyncio.run(main())`;
    }
    if (api === 'realtime') {
      return `import asyncio, websockets

async def main():
    async with websockets.connect(
        "${wsBase}/realtime?model=${id}",
        additional_headers={"Authorization": "Bearer YOUR_API_KEY"},
    ) as ws:
        print(await ws.recv())

asyncio.run(main())`;
    }
    if (api === 'videos' || api === 'rerank') {
      return `import requests

headers = {"Authorization": "Bearer YOUR_API_KEY"}
resp = requests.post("${base}${apis[api].path}", headers=headers, json=${JSON.stringify(requestBody(api, id))})
print(resp.json())${api === 'videos' ? `
# Poll the job until it finishes
print(requests.get(f"${base}/videos/{resp.json()['request_id']}", headers=headers).json())` : ''}`;
    }
    const [create, print] = openaiCall(api, id);
    return `from openai import OpenAI

client = OpenAI(base_url="${base}", api_key="YOUR_API_KEY")

${create}
${print}`;
  }

  function node(api, id) {
    if (api === 'messages') {
      return `import Anthropic from "@anthropic-ai/sdk";

const client = new Anthropic({ baseURL: "${base}", apiKey: "YOUR_API_KEY" });

const message = await client.messages.create({
  model: "${id}",
  max_tokens: 4096,
  messages: [{ role: "user", content: "Hello" }],
});
for (const block of message.content) {
  if (block.type === "text") console.log(block.text);
}`;
    }
    if (api === 'live') {
      return `import WebSocket from "ws";

const ws = new WebSocket("${wsBase}${apis.live.path}", {
  headers: { Authorization: "Bearer YOUR_API_KEY" },
});
ws.on("open", () => ws.send(JSON.stringify(${JSON.stringify(liveStart(id))})));
ws.on("message", (data) => console.log(data.toString()));`;
    }
    if (api === 'realtime') {
      return `import WebSocket from "ws";

const ws = new WebSocket("${wsBase}/realtime?model=${id}", {
  headers: { Authorization: "Bearer YOUR_API_KEY" },
});
ws.on("message", (data) => console.log(data.toString()));`;
    }
    if (api === 'videos' || api === 'rerank') {
      return `const headers = { Authorization: "Bearer YOUR_API_KEY", "Content-Type": "application/json" };
const resp = await fetch("${base}${apis[api].path}", {
  method: "POST",
  headers,
  body: JSON.stringify(${JSON.stringify(requestBody(api, id))}),
}).then((r) => r.json());
console.log(resp);${api === 'videos' ? `
// Poll the job until it finishes
console.log(await fetch(\`${base}/videos/\${resp.request_id}\`, { headers }).then((r) => r.json()));` : ''}`;
    }
    const [, , create, print] = openaiCall(api, id);
    return `import OpenAI from "openai";

const client = new OpenAI({ baseURL: "${base}", apiKey: "YOUR_API_KEY" });

${create}
${print}`;
  }

  const snippets = { curl, python, node };

  const ownCodes = (tab) => Object.keys(tab || {}).filter((key) => key !== 'label' && key !== 'endpoint');
  const apiLabel = (model, api) => model.examples?.[api]?.label || apis[api]?.label || api;

  // Keeps the protocols the site can generate and the tabs the page writes itself.
  function listedApis(page) {
    return (page?.apis || []).filter((api) => apis[api] || ownCodes(page.examples?.[api]).length);
  }

  // The call block of one model: protocol tabs when it has several, the
  // endpoint, language tabs and copyable code.
  function renderUsage(el, model, api = model.apis[0], code = 'curl') {
    const own = model.examples?.[api] || {};
    const codes = [...new Set([...(apis[api] ? ['curl', 'python', 'node'] : []), ...ownCodes(own)])]
      .sort((a, b) => codeRank(a) - codeRank(b));
    if (!codes.includes(code)) code = codes[0];
    const text = own[code] ?? snippets[code](api, model.id);
    const socket = api === 'realtime' || api === 'live';
    const endpoint = own.endpoint ?? (!apis[api] ? '' : socket ? `WebSocket ${wsBase}${apis[api].path}` : `POST ${base}${apis[api].path}`);
    const tabs = (items, attr, current) => `<div class="model-usage__tabs" role="tablist">${items.map(([key, name]) =>
      `<button type="button" role="tab" ${attr}="${escapeHTML(key)}" aria-selected="${key === current}">${escapeHTML(name)}</button>`).join('')}</div>`;
    el.innerHTML = `
      ${model.apis.length > 1 ? tabs(model.apis.map((a) => [a, apiLabel(model, a)]), 'data-protocol', api) : ''}
      ${model.documented ? '' : `<p class="model-sheet__muted">${t.undocumented}</p>`}
      ${endpoint ? `<code class="model-sheet__endpoint">${escapeHTML(endpoint)}</code>` : ''}
      ${tabs(codes.map((c) => [c, codeLabels[c] || c]), 'data-code', code)}
      <div class="model-sheet__code code-block-wrapper">
        <button type="button" class="model-copy" data-copy="${escapeHTML(text)}">${t.copy}</button>
        <pre><code>${escapeHTML(text)}</code></pre>
      </div>`;
    el.querySelectorAll('[data-protocol]').forEach((tab) => {
      tab.addEventListener('click', () => renderUsage(el, model, tab.dataset.protocol, code));
    });
    el.querySelectorAll('[data-code]').forEach((tab) => {
      tab.addEventListener('click', () => renderUsage(el, model, api, tab.dataset.code));
    });
  }

  async function copy(button, text) {
    await navigator.clipboard.writeText(text);
    button.dataset.label ??= button.textContent;
    button.textContent = t.copied;
    clearTimeout(button.copyTimer);
    button.copyTimer = setTimeout(() => { button.textContent = button.dataset.label; }, 1500);
  }

  document.addEventListener('click', (event) => {
    const button = event.target.closest('[data-copy]');
    if (button) copy(button, button.dataset.copy).catch(console.error);
  });

  async function loadPricing() {
    const response = await fetch(`${base}/x-pricing`, { cache: 'no-store' });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const payload = await response.json();
    return (payload.data || []).filter((record) => record.category !== 'FineTuningPricing');
  }

  if (!square) {
    if (usage) {
      const page = JSON.parse(document.getElementById('model-usage-data').textContent);
      const listed = listedApis(page);
      renderUsage(usage, { id: page.id, examples: page.examples, apis: listed.length ? listed : textApis, documented: listed.length > 0 });
    }
    pricing.innerHTML = `<p class="model-sheet__muted">${t.loading}</p>`;
    loadPricing().then((records) => {
      const record = records.find((r) => r.id === pricing.dataset.model);
      pricing.innerHTML = record ? priceTable(record) : `<p class="model-sheet__muted">${t.noPrice}</p>`;
    }).catch((error) => {
      pricing.innerHTML = `<p class="model-sheet__muted">${t.failed}</p>`;
      console.error(error);
    });
    return;
  }

  const pages = JSON.parse(document.getElementById('model-pages')?.textContent || '{}');
  const list = document.getElementById('models-list');
  const filters = document.getElementById('model-filters');
  const empty = document.getElementById('models-empty');
  const search = document.getElementById('model-search');
  const state = { models: [], type: 'all' };

  const sheet = document.createElement('dialog');
  sheet.className = 'model-sheet';
  document.body.appendChild(sheet);
  sheet.addEventListener('click', (event) => {
    if (event.target === sheet) sheet.close();
  });
  sheet.addEventListener('close', () => history.replaceState(null, '', location.pathname + location.search));

  function openSheet(model) {
    sheet.innerHTML = `<div class="model-sheet__body">
      <div class="model-sheet__head">
        <div>
          <div class="model-provider">${escapeHTML(model.provider)}</div>
          <h2>${escapeHTML(model.id)}</h2>
        </div>
        <button type="button" class="model-sheet__close" aria-label="${t.close}">×</button>
      </div>
      <div class="model-sheet__actions">
        <button type="button" class="model-copy" data-copy="${escapeHTML(model.id)}">${t.copyId}</button>
        ${model.page ? `<a class="model-copy" href="${escapeHTML(model.page.url)}">${t.details}</a>` : ''}
      </div>
      <h3>${t.prices}</h3>
      <div class="model-sheet__prices">${priceTable(model.record)}</div>
      <h3>${t.usage}</h3>
      <div class="model-usage"></div>
    </div>`;
    sheet.querySelector('.model-sheet__close').addEventListener('click', () => sheet.close());
    renderUsage(sheet.querySelector('.model-usage'), model);
    if (!sheet.open) sheet.showModal();
    history.replaceState(null, '', `#${encodeURIComponent(model.id)}`);
  }

  // Opens the model the URL hash names, or closes the sheet when it names none.
  function syncSheetWithHash() {
    let id;
    try {
      id = decodeURIComponent(location.hash.slice(1));
    } catch {
      return;
    }
    const model = state.models.find((m) => m.id === id);
    if (model) openSheet(model);
    else if (sheet.open) sheet.close();
  }

  function renderFilters() {
    const counts = state.models.reduce((acc, m) => ({ ...acc, [m.type]: (acc[m.type] || 0) + 1 }), {});
    const types = ['all', ...Object.keys(t.types).filter((type) => counts[type])];
    filters.innerHTML = types.map((type) => `
      <button type="button" class="filter-pill${type === state.type ? ' active' : ''}" data-type="${type}">
        ${t.types[type]} <span>${type === 'all' ? state.models.length : counts[type]}</span>
      </button>`).join('');
  }

  function renderList() {
    const query = search.value.trim().toLowerCase();
    const compact = query.replace(/[^a-z0-9]+/g, '');
    const shown = state.models.filter((m) => {
      if (state.type !== 'all' && m.type !== state.type) return false;
      return !query || m.text.includes(query) || (compact && m.compact.includes(compact));
    });
    empty.hidden = shown.length > 0;
    list.innerHTML = shown.map((m) => {
      const price = pills(m);
      return `
        <article class="model-grid-item">
          <button type="button" class="model-card-link" data-model="${escapeHTML(m.id)}">
            <div class="model-card" data-category="${m.type}">
              <div class="model-card-header">
                <span class="model-tag ${m.type}">${t.types[m.type]}</span>
                <div class="model-pricing">${price.head}</div>
              </div>
              <div class="model-card-body">
                <div class="model-info">
                  <div class="model-provider">${escapeHTML(m.provider)}</div>
                  <h3 class="model-id">${escapeHTML(m.id)}</h3>
                </div>
                ${price.cache ? `<div class="model-cache-pricing">${price.cache}</div>` : ''}
                ${m.page ? `<p class="model-description">${escapeHTML(m.page.description)}</p>` : ''}
                ${m.documented ? `<div class="model-specs">${m.apis.map((a) => `<span class="spec-item">${escapeHTML(apiLabel(m, a))}</span>`).join('')}</div>` : ''}
              </div>
            </div>
          </button>
        </article>`;
    }).join('');
  }

  filters.addEventListener('click', (event) => {
    const pill = event.target.closest('[data-type]');
    if (!pill) return;
    state.type = pill.dataset.type;
    renderFilters();
    renderList();
  });
  search.addEventListener('input', renderList);
  list.addEventListener('click', (event) => {
    const card = event.target.closest('[data-model]');
    const model = card && state.models.find((m) => m.id === card.dataset.model);
    if (model) openSheet(model);
  });

  list.innerHTML = `<div class="models-empty-state">${t.loading}</div>`;
  empty.textContent = t.empty;
  loadPricing().then((records) => {
    state.models = records.map((record) => {
      const [type, implied] = classify(record);
      const page = pages[record.id];
      const listed = listedApis(page);
      const provider = page?.provider || vendors.find(([pattern]) => pattern.test(record.id.toLowerCase()))?.[1] || '';
      const text = `${record.id} ${provider} ${page?.description || ''}`.toLowerCase();
      return {
        id: record.id, type, record, page, provider, text, examples: page?.examples,
        apis: listed.length ? listed : implied,
        // Protocols are known when the page lists them or the kind has only one.
        documented: listed.length > 0 || implied.length === 1,
        compact: record.id.toLowerCase().replace(/[^a-z0-9]+/g, ''),
      };
    });
    renderFilters();
    renderList();
    syncSheetWithHash();
    window.addEventListener('hashchange', syncSheetWithHash);
  }).catch((error) => {
    list.innerHTML = `<div class="models-empty-state">${t.failed}</div>`;
    console.error(error);
  });
})();
