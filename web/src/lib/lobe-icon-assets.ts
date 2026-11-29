/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
// Lazily loaded static URL map for active core AI vendor and model icons.
// Keeps one curated SVG per active brand (color when available, mono otherwise)
// to avoid bundling retired long-tail providers or duplicate variants.
import icon_AlibabaCloud_color from '@lobehub/icons-static-svg/icons/alibabacloud-color.svg'
import icon_Anthropic from '@lobehub/icons-static-svg/icons/anthropic.svg'
import icon_Aws_color from '@lobehub/icons-static-svg/icons/aws-color.svg'
import icon_Azure_color from '@lobehub/icons-static-svg/icons/azure-color.svg'
import icon_Baichuan_color from '@lobehub/icons-static-svg/icons/baichuan-color.svg'
import icon_Bedrock_color from '@lobehub/icons-static-svg/icons/bedrock-color.svg'
import icon_Bfl from '@lobehub/icons-static-svg/icons/bfl.svg'
import icon_ByteDance_color from '@lobehub/icons-static-svg/icons/bytedance-color.svg'
import icon_Claude_color from '@lobehub/icons-static-svg/icons/claude-color.svg'
import icon_Cloudflare_color from '@lobehub/icons-static-svg/icons/cloudflare-color.svg'
import icon_Cohere_color from '@lobehub/icons-static-svg/icons/cohere-color.svg'
import icon_DeepSeek_color from '@lobehub/icons-static-svg/icons/deepseek-color.svg'
import icon_Doubao_color from '@lobehub/icons-static-svg/icons/doubao-color.svg'
import icon_Flux from '@lobehub/icons-static-svg/icons/flux.svg'
import icon_Gemini_color from '@lobehub/icons-static-svg/icons/gemini-color.svg'
import icon_Google_color from '@lobehub/icons-static-svg/icons/google-color.svg'
import icon_Grok from '@lobehub/icons-static-svg/icons/grok.svg'
import icon_Hailuo_color from '@lobehub/icons-static-svg/icons/hailuo-color.svg'
import icon_Hunyuan_color from '@lobehub/icons-static-svg/icons/hunyuan-color.svg'
import icon_Jimeng_color from '@lobehub/icons-static-svg/icons/jimeng-color.svg'
import icon_Kimi from '@lobehub/icons-static-svg/icons/kimi.svg'
import icon_Kling_color from '@lobehub/icons-static-svg/icons/kling-color.svg'
import icon_Luma_color from '@lobehub/icons-static-svg/icons/luma-color.svg'
import icon_Meta_color from '@lobehub/icons-static-svg/icons/meta-color.svg'
import icon_Microsoft_color from '@lobehub/icons-static-svg/icons/microsoft-color.svg'
import icon_Midjourney from '@lobehub/icons-static-svg/icons/midjourney.svg'
import icon_Minimax_color from '@lobehub/icons-static-svg/icons/minimax-color.svg'
import icon_Mistral_color from '@lobehub/icons-static-svg/icons/mistral-color.svg'
import icon_Moonshot from '@lobehub/icons-static-svg/icons/moonshot.svg'
import icon_Nvidia_color from '@lobehub/icons-static-svg/icons/nvidia-color.svg'
import icon_OpenAI from '@lobehub/icons-static-svg/icons/openai.svg'
import icon_OpenRouter_color from '@lobehub/icons-static-svg/icons/openrouter-color.svg'
import icon_Perplexity_color from '@lobehub/icons-static-svg/icons/perplexity-color.svg'
import icon_Qwen_color from '@lobehub/icons-static-svg/icons/qwen-color.svg'
import icon_Runway from '@lobehub/icons-static-svg/icons/runway.svg'
import icon_Sora_color from '@lobehub/icons-static-svg/icons/sora-color.svg'
import icon_Spark_color from '@lobehub/icons-static-svg/icons/spark-color.svg'
import icon_Stability_color from '@lobehub/icons-static-svg/icons/stability-color.svg'
import icon_Stepfun from '@lobehub/icons-static-svg/icons/stepfun.svg'
import icon_Suno from '@lobehub/icons-static-svg/icons/suno.svg'
import icon_VertexAI_color from '@lobehub/icons-static-svg/icons/vertexai-color.svg'
import icon_Vidu_color from '@lobehub/icons-static-svg/icons/vidu-color.svg'
import icon_Vllm_color from '@lobehub/icons-static-svg/icons/vllm-color.svg'
import icon_Volcengine_color from '@lobehub/icons-static-svg/icons/volcengine-color.svg'
import icon_Wenxin_color from '@lobehub/icons-static-svg/icons/wenxin-color.svg'
import icon_XAI from '@lobehub/icons-static-svg/icons/xai.svg'
import icon_XiaomiMiMo from '@lobehub/icons-static-svg/icons/xiaomimimo.svg'
import icon_Yi_color from '@lobehub/icons-static-svg/icons/yi-color.svg'
import icon_Zhipu_color from '@lobehub/icons-static-svg/icons/zhipu-color.svg'

export const LOBE_ICON_URLS: Record<string, string> = {
  'alibabacloud-color': icon_AlibabaCloud_color,
  anthropic: icon_Anthropic,
  'aws-color': icon_Aws_color,
  'azure-color': icon_Azure_color,
  'baichuan-color': icon_Baichuan_color,
  'bedrock-color': icon_Bedrock_color,
  bfl: icon_Bfl,
  'bytedance-color': icon_ByteDance_color,
  'claude-color': icon_Claude_color,
  'cloudflare-color': icon_Cloudflare_color,
  'cohere-color': icon_Cohere_color,
  'deepseek-color': icon_DeepSeek_color,
  'doubao-color': icon_Doubao_color,
  flux: icon_Flux,
  'gemini-color': icon_Gemini_color,
  'google-color': icon_Google_color,
  grok: icon_Grok,
  'hailuo-color': icon_Hailuo_color,
  'hunyuan-color': icon_Hunyuan_color,
  'jimeng-color': icon_Jimeng_color,
  kimi: icon_Kimi,
  'kling-color': icon_Kling_color,
  'luma-color': icon_Luma_color,
  'meta-color': icon_Meta_color,
  'microsoft-color': icon_Microsoft_color,
  midjourney: icon_Midjourney,
  'minimax-color': icon_Minimax_color,
  'mistral-color': icon_Mistral_color,
  moonshot: icon_Moonshot,
  'nvidia-color': icon_Nvidia_color,
  openai: icon_OpenAI,
  'openrouter-color': icon_OpenRouter_color,
  'perplexity-color': icon_Perplexity_color,
  'qwen-color': icon_Qwen_color,
  runway: icon_Runway,
  'sora-color': icon_Sora_color,
  'spark-color': icon_Spark_color,
  'stability-color': icon_Stability_color,
  stepfun: icon_Stepfun,
  suno: icon_Suno,
  'vertexai-color': icon_VertexAI_color,
  'vidu-color': icon_Vidu_color,
  'vllm-color': icon_Vllm_color,
  'volcengine-color': icon_Volcengine_color,
  'wenxin-color': icon_Wenxin_color,
  xai: icon_XAI,
  xiaomimimo: icon_XiaomiMiMo,
  'yi-color': icon_Yi_color,
  'zhipu-color': icon_Zhipu_color,
}
