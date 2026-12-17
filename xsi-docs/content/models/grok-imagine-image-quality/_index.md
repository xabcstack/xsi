+++
title = "Grok Imagine Image Quality"
description = "xAI 旗舰图像生成与编辑模型（Quality 模式），支持文生图、单图/多图参考编辑、可选比例与 1K/2K 分辨率"
template = "model-detail.html"

[extra]
icon = "/images/models/xai.svg"
provider = "xAI"
model_id = "grok-imagine-image-quality"
category = "image"
apis = ["images", "edits"]

[extra.examples.images]
python = """from openai import OpenAI
import base64

client = OpenAI(
    base_url="https://api.xsirouter.com",
    api_key="YOUR_API_KEY"
)

result = client.images.generate(
    model="grok-imagine-image-quality",
    prompt="一只戴宇航员头盔的橘猫，电影感光线",
    n=1,
    response_format="b64_json",
    extra_body={"aspect_ratio": "1:1", "resolution": "1k"},
)

with open("grok-image.jpg", "wb") as f:
    f.write(base64.b64decode(result.data[0].b64_json))"""
curl = """curl --fail-with-body -sS https://api.xsirouter.com/images/generations \\
  -H 'Authorization: Bearer YOUR_API_KEY' \\
  -H 'Content-Type: application/json' \\
  -d '{
    "model": "grok-imagine-image-quality",
    "prompt": "一只戴宇航员头盔的橘猫，电影感光线",
    "n": 1,
    "aspect_ratio": "1:1",
    "resolution": "1k",
    "response_format": "b64_json"
  }' > grok-image-response.json

jq -er '.data[0].b64_json' grok-image-response.json \\
  | base64 --decode > grok-image.jpg"""

[extra.examples.edits]
label = "图像编辑"
endpoint = "POST https://api.xsirouter.com/images/edits"
curl = """# 图生图编辑（单张参考图使用 image 对象）
REFERENCE_B64="$(base64 < reference.jpg | tr -d '\\r\\n')"

curl --fail-with-body -sS https://api.xsirouter.com/images/edits \\
  -H 'Authorization: Bearer YOUR_API_KEY' \\
  -H 'Content-Type: application/json' \\
  --data-binary @- <<JSON > grok-edit-response.json
{
  "model": "grok-imagine-image-quality",
  "prompt": "保留主体与构图，把背景改成雨夜霓虹街道",
  "n": 1,
  "resolution": "1k",
  "response_format": "b64_json",
  "image": {
    "url": "data:image/jpeg;base64,${REFERENCE_B64}"
  }
}
JSON

jq -er '.data[0].b64_json' grok-edit-response.json \\
  | base64 --decode > grok-edited.jpg"""

[[extra.specs]]
label = "模型类型"
value = "图像生成与编辑"

[[extra.specs]]
label = "输入/输出"
value = "文本和图像输入，图像输出"

[[extra.specs]]
label = "API 端点"
value = "支持 Image API 的 generations 与 edits"

[[extra.specs]]
label = "编辑能力"
value = "单张参考图使用 image 对象，多张参考图使用 images 数组，可融合多图主体与风格"

[[extra.specs]]
label = "分辨率"
value = "resolution 可选 1k / 2k"

[[extra.specs]]
label = "比例"
value = "aspect_ratio 可选 auto、1:1、16:9、9:16、3:2、2:3 等"

[[extra.specs]]
label = "输出格式"
value = "response_format 使用 b64_json，结果位于 data[].b64_json"

[[extra.specs]]
label = "发布信息"
value = "xAI 于 2026 年 1 月发布 Grok Imagine 图像生成 API；Quality 模式官方定位为其最先进的图像生成模型，主打更强细节与文本渲染"

[[extra.specs]]
label = "文档状态"
value = "根据 xAI 官方模型页与 XSI Router 图片端点文档更新"
+++
