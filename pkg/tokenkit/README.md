# TokenKit

TokenKit 是 [adtyai-api](https://github.com/adtyai1995/adtyai-api) 内置的 Go 包（导入路径 `github.com/QuantumNous/new-api/pkg/tokenkit`），用于在不调用上游 API 的情况下计算或估算大模型文本与图片请求的 token 数。

它只做计数，不负责解析请求、下载图片或计费。调用方传入文本，或者图片的尺寸和 detail 设置，TokenKit 返回 token 数。

## 能力

- GPT 和 o 系列模型用 tiktoken 精确计数，GPT-4 和 GPT-3.5（含 `openai/gpt-4-turbo` 等带厂商前缀名称）走 `cl100k_base`，其余走 `o200k_base`
- Claude、Gemini 和其他模型按字符类别加权估算，Claude Opus 4.7 前后的两套 tokenizer 分开处理；超长连续拉丁字母与数字按分段阈值线性累加，避免 Base64/Hex/超长无空格文本严重少计
- 按各家公开的尺寸规则计算图片 token，包括 OpenAI 的 detail 级别、极细长图安全缩放保护与 Gemini 3 的 media resolution
- `o1`/`o3`/`o4` 采用词边界匹配，避免误匹配 `veo3`、`doubao1`、`audio3` 等非 OpenAI 模型名
- 不依赖 Gin、数据库或全局设置

## 快速开始

```go
package main

import (
	"fmt"

	"github.com/QuantumNous/new-api/pkg/tokenkit"
)

func main() {
	prompt := "读取 main.go 并解释 init 函数"

	// GPT 用 tiktoken 精确计数，其他模型估算
	fmt.Println(tokenkit.Count("gpt-5.6-sol", prompt))
	fmt.Println(tokenkit.Count("claude-opus-5-5", prompt))

	// 只要估算，不跑 tokenizer，比如流式输出中途断开时补算 completion
	fmt.Println(tokenkit.Estimate("gpt-5.6-sol", prompt))

	// 一张 1920×1080 的截图
	shot := tokenkit.Image{Width: 1920, Height: 1080}
	fmt.Println(tokenkit.ImageTokens("claude-opus-5-5", shot))  // 2694
	fmt.Println(tokenkit.ImageTokens("claude-haiku-4-5", shot)) // 1564
	shot.Detail = "low"
	fmt.Println(tokenkit.ImageTokens("gpt-5.6-sol", shot)) // 173
}
```

## 模型分组

`ModelFamily` 按模型名分组，不区分大小写，允许带厂商前缀和日期后缀，例如 `us.anthropic.claude-opus-4-7-v1:0`、`claude-sonnet-4-5-20250929`、`openai/o3-mini`。

| 分组 | 匹配 | 文本 |
|---|---|---|
| `FamilyOpenAI` | 名称含 `gpt-`、`chatgpt`，或词边界匹配 `o1`、`o3`、`o4` | `Count` 精确，`Estimate` 估算 |
| `FamilyClaude` | Claude 4.7 之前，例如 Haiku 4.5、Sonnet 4.6 | 估算 |
| `FamilyClaude47` | Claude 4.7 及以后，以及读不出版本号的名称，例如 Opus 4.7、Sonnet 5 | 估算 |
| `FamilyGemini` | 名称含 `gemini` | 估算 |
| `FamilyUnknown` | 其他模型 | 估算 |

## 图片

`ImageTokens(model, Image)` 返回一张图片占用的 prompt token。`Image.Width` 和 `Image.Height` 是像素尺寸，为 0 时按 1024×1024 计算。`ImageNeedsSize` 判断某个模型和 detail 设置下是否需要尺寸；返回 false 时可以不读取图片。

| 模型 | 计算方式 |
|---|---|
| gpt-5.2 及以后、gpt-6 | 32px patch × 1.2，按模型和 detail 缩放；不传 detail 时 gpt-5.5 及以后按 `original` 计算 |
| gpt-5、gpt-5.1、gpt-4o、gpt-4.1、o1、o3 | 512px tile，加 base tokens |
| Claude 4.7 之前 | ⌈宽/28⌉ × ⌈高/28⌉，最长边 1568，最多 1568 个 patch，另加 4 |
| Claude 4.7 及以后 | 同上，最长边 2576，最多 4784 个 patch，另加 3 |
| Gemini 3 | 与尺寸无关，按 media resolution：280 / 560 / 1120 / 2240，默认 1120 |
| Gemini 2.x | 两边都不超过 384 时 258；更大的图切成方块，每块 258，最多 12 块，另加 1 块缩略图 |
| 其他模型 | 每张 520 |

## 测试

在仓库根目录运行：

```bash
go test ./pkg/tokenkit/...
```
