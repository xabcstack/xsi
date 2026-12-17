+++
title = "GPT Image 2.6 Sunburst"
description = "OpenAI GPT Image 2.6 Sunburst 图像生成与编辑模型，面向高精度编辑和复杂指令"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-image-2.6-sunburst"
category = "image"
apis = ["images"]

[extra.examples.images]
python = """from openai import OpenAI
import base64

client = OpenAI(
    base_url="https://api.xsirouter.com/v1",
    api_key="YOUR_API_KEY"
)

result = client.images.generate(
    model="gpt-image-2.6-sunburst",
    prompt="一张现代茶饮品牌的竖版海报，玻璃杯、柚子切片、清爽白绿色背景",
    size="1024x1536",
    quality="high",
    output_format="png",
)

image_base64 = result.data[0].b64_json
with open("poster.png", "wb") as f:
    f.write(base64.b64decode(image_base64))"""
curl = """curl -s https://api.xsirouter.com/v1/images/generations \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -d '{
    "model": "gpt-image-2.6-sunburst",
    "prompt": "一张现代茶饮品牌的竖版海报，玻璃杯、柚子切片、清爽白绿色背景",
    "size": "1024x1536",
    "quality": "high",
    "output_format": "png"
  }' | jq -r '.data[0].b64_json' | base64 --decode > poster.png"""

[[extra.specs]]
label = "模型类型"
value = "高精度图像生成与编辑"

[[extra.specs]]
label = "输入/输出"
value = "文本和图像输入，图像输出"

[[extra.specs]]
label = "API 端点"
value = "支持 Image API 的 generations 与 edits"

[[extra.specs]]
label = "尺寸"
value = "常用 1024x1024、1536x1024、1024x1536；自定义尺寸两边为 16 的倍数，长宽比在 1:3 到 3:1 之间"

[[extra.specs]]
label = "质量选项"
value = "low / medium / high / xhigh / max / auto"

[[extra.specs]]
label = "输出格式"
value = "PNG / JPEG / WebP；生成接口另支持 SVG / GIF，限制与计费说明见图片 API 指南"

[[extra.specs]]
label = "背景"
value = "支持 background=transparent 的透明 PNG/WebP 输出"

[[extra.specs]]
label = "模型说明"
value = "优先保证编辑精度，适合复杂指令、局部修改和参考图一致性"

[[extra.specs]]
label = "文档状态"
value = "根据 OpenAI 官方图片生成指南与价格页更新"

[[extra.specs]]
label = "复杂度"
value = "complexity: low / medium / high，默认 high，与 quality 分开设置"

[[extra.specs]]
label = "标注编辑"
value = "edits 支持 markup 透明 PNG 标注层，与第一张输入图尺寸一致"
+++

[图片 API 参数与计费说明](/docs/api-reference/proxy/) · [OpenAI 官方模型文档](https://developers.openai.com/api/docs/models/gpt-image-2.6-sunburst)
