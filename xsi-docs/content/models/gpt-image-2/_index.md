+++
title = "GPT Image 2"
description = "OpenAI GPT Image 2 图像生成与编辑模型，支持文本和图像输入、灵活尺寸和高质量输出"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-image-2"
category = "image"
apis = ["images"]

[extra.examples.images]
python = """from openai import OpenAI
import base64

client = OpenAI(
    base_url="https://api.xsirouter.com",
    api_key="YOUR_API_KEY"
)

result = client.images.generate(
    model="gpt-image-2",
    prompt="一张现代茶饮品牌的竖版海报，玻璃杯、柚子切片、清爽白绿色背景",
    size="1024x1536",
    quality="high",
    output_format="png",
)

image_base64 = result.data[0].b64_json
with open("poster.png", "wb") as f:
    f.write(base64.b64decode(image_base64))"""
curl = """curl -s https://api.xsirouter.com/images/generations \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -d '{
    "model": "gpt-image-2",
    "prompt": "一张现代茶饮品牌的竖版海报，玻璃杯、柚子切片、清爽白绿色背景",
    "size": "1024x1536",
    "quality": "high",
    "output_format": "png"
  }' | jq -r '.data[0].b64_json' | base64 --decode > poster.png"""

[[extra.specs]]
label = "模型类型"
value = "通用图像生成与编辑"

[[extra.specs]]
label = "输入/输出"
value = "文本和图像输入，图像输出"

[[extra.specs]]
label = "API 端点"
value = "支持 Image API 的 generations 与 edits"

[[extra.specs]]
label = "尺寸"
value = "支持 1024x1024、1024x1536、2048x2048、3840x2160 等，最大边长 3840px，总像素不超过 8,294,400"

[[extra.specs]]
label = "质量选项"
value = "low / medium / high / xhigh / max / auto"

[[extra.specs]]
label = "输出格式"
value = "默认 PNG，可选 JPEG / WebP；Image API 返回 base64 图像"

[[extra.specs]]
label = "背景"
value = "支持 background=transparent 的透明 PNG/WebP 输出"

[[extra.specs]]
label = "模型说明"
value = "适合通用的图像生成、编辑和参考图工作流"

[[extra.specs]]
label = "文档状态"
value = "根据 OpenAI 官方图片生成指南与价格页更新"
+++
