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
// Curated active core AI vendor and model icons from @lobehub/icons-static-svg.
export interface LobeIconEntry {
  slug: string
  mono?: boolean
  color?: boolean
}

export const LOBE_ICON_MANIFEST: Record<string, LobeIconEntry> = {
  AlibabaCloud: { slug: 'alibabacloud', color: true },
  Anthropic: { slug: 'anthropic', mono: true },
  Aws: { slug: 'aws', color: true },
  Azure: { slug: 'azure', color: true },
  Baichuan: { slug: 'baichuan', color: true },
  Bedrock: { slug: 'bedrock', color: true },
  Bfl: { slug: 'bfl', mono: true },
  ByteDance: { slug: 'bytedance', color: true },
  Claude: { slug: 'claude', color: true },
  Cloudflare: { slug: 'cloudflare', color: true },
  Cohere: { slug: 'cohere', color: true },
  DeepSeek: { slug: 'deepseek', color: true },
  Doubao: { slug: 'doubao', color: true },
  Flux: { slug: 'flux', mono: true },
  Gemini: { slug: 'gemini', color: true },
  Google: { slug: 'google', color: true },
  Grok: { slug: 'grok', mono: true },
  Hailuo: { slug: 'hailuo', color: true },
  Hunyuan: { slug: 'hunyuan', color: true },
  Jimeng: { slug: 'jimeng', color: true },
  Kimi: { slug: 'kimi', mono: true },
  Kling: { slug: 'kling', color: true },
  Luma: { slug: 'luma', color: true },
  Meta: { slug: 'meta', color: true },
  Microsoft: { slug: 'microsoft', color: true },
  Midjourney: { slug: 'midjourney', mono: true },
  Minimax: { slug: 'minimax', color: true },
  Mistral: { slug: 'mistral', color: true },
  Moonshot: { slug: 'moonshot', mono: true },
  Nvidia: { slug: 'nvidia', color: true },
  OpenAI: { slug: 'openai', mono: true },
  OpenRouter: { slug: 'openrouter', color: true },
  Perplexity: { slug: 'perplexity', color: true },
  Qwen: { slug: 'qwen', color: true },
  Runway: { slug: 'runway', mono: true },
  Sora: { slug: 'sora', color: true },
  Spark: { slug: 'spark', color: true },
  Stability: { slug: 'stability', color: true },
  Stepfun: { slug: 'stepfun', mono: true },
  Suno: { slug: 'suno', mono: true },
  VertexAI: { slug: 'vertexai', color: true },
  Vidu: { slug: 'vidu', color: true },
  Vllm: { slug: 'vllm', color: true },
  Volcengine: { slug: 'volcengine', color: true },
  Wenxin: { slug: 'wenxin', color: true },
  XAI: { slug: 'xai', mono: true },
  XiaomiMiMo: { slug: 'xiaomimimo', mono: true },
  Yi: { slug: 'yi', color: true },
  Zhipu: { slug: 'zhipu', color: true },
}
