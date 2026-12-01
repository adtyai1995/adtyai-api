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
/**
 * One model vendor on the home page logo wall. Names are proper nouns and are
 * not translated; `zh` is the name Chinese readers know the product by.
 */
export type ModelVendor = {
  id: string
  en: string
  zh: string
  /** Key resolved by `@/lib/lobe-icon` against `@/lib/lobe-icon-assets`. */
  lobeIcon: string
}

/**
 * Model vendors shown on the home page logo wall (user decision, 2026-11-25:
 * list every major AI vendor). Which models a site actually offers, and at
 * what price, is the pricing page's job; the wall links there.
 */
export const MODEL_VENDORS: ModelVendor[] = [
  { id: 'openai', en: 'OpenAI', zh: 'OpenAI', lobeIcon: 'OpenAI' },
  { id: 'claude', en: 'Claude', zh: 'Claude', lobeIcon: 'Claude.Color' },
  { id: 'gemini', en: 'Gemini', zh: 'Gemini', lobeIcon: 'Gemini.Color' },
  {
    id: 'deepseek',
    en: 'DeepSeek',
    zh: 'DeepSeek',
    lobeIcon: 'DeepSeek.Color',
  },
  { id: 'grok', en: 'Grok', zh: 'Grok', lobeIcon: 'Grok' },
  { id: 'qwen', en: 'Qwen', zh: '通义千问', lobeIcon: 'Qwen.Color' },
  { id: 'doubao', en: 'Doubao', zh: '豆包', lobeIcon: 'Doubao.Color' },
  { id: 'kimi', en: 'Kimi', zh: 'Kimi', lobeIcon: 'Kimi' },
  { id: 'zhipu', en: 'Zhipu GLM', zh: '智谱 GLM', lobeIcon: 'Zhipu.Color' },
  { id: 'minimax', en: 'MiniMax', zh: 'MiniMax', lobeIcon: 'Minimax.Color' },
  { id: 'mistral', en: 'Mistral', zh: 'Mistral', lobeIcon: 'Mistral.Color' },
  { id: 'meta', en: 'Meta Llama', zh: 'Meta Llama', lobeIcon: 'Meta.Color' },
  { id: 'xiaomi', en: 'Xiaomi MiMo', zh: '小米 MiMo', lobeIcon: 'XiaomiMiMo' },
  { id: 'hunyuan', en: 'Hunyuan', zh: '腾讯混元', lobeIcon: 'Hunyuan.Color' },
  { id: 'wenxin', en: 'ERNIE', zh: '文心', lobeIcon: 'Wenxin.Color' },
  { id: 'spark', en: 'iFlytek Spark', zh: '讯飞星火', lobeIcon: 'Spark.Color' },
  { id: 'stepfun', en: 'StepFun', zh: '阶跃星辰', lobeIcon: 'Stepfun' },
  { id: 'baichuan', en: 'Baichuan', zh: '百川', lobeIcon: 'Baichuan.Color' },
  { id: 'yi', en: '01.AI Yi', zh: '零一万物', lobeIcon: 'Yi.Color' },
  { id: 'cohere', en: 'Cohere', zh: 'Cohere', lobeIcon: 'Cohere.Color' },
  {
    id: 'perplexity',
    en: 'Perplexity',
    zh: 'Perplexity',
    lobeIcon: 'Perplexity.Color',
  },
  { id: 'sora', en: 'Sora', zh: 'Sora', lobeIcon: 'Sora.Color' },
  { id: 'kling', en: 'Kling', zh: '可灵', lobeIcon: 'Kling.Color' },
  { id: 'jimeng', en: 'Jimeng', zh: '即梦', lobeIcon: 'Jimeng.Color' },
  { id: 'hailuo', en: 'Hailuo', zh: '海螺', lobeIcon: 'Hailuo.Color' },
  { id: 'vidu', en: 'Vidu', zh: 'Vidu', lobeIcon: 'Vidu.Color' },
  {
    id: 'midjourney',
    en: 'Midjourney',
    zh: 'Midjourney',
    lobeIcon: 'Midjourney',
  },
  { id: 'flux', en: 'FLUX', zh: 'FLUX', lobeIcon: 'Flux' },
  {
    id: 'stability',
    en: 'Stability AI',
    zh: 'Stability AI',
    lobeIcon: 'Stability.Color',
  },
  { id: 'runway', en: 'Runway', zh: 'Runway', lobeIcon: 'Runway' },
  { id: 'luma', en: 'Luma', zh: 'Luma', lobeIcon: 'Luma.Color' },
  { id: 'suno', en: 'Suno', zh: 'Suno', lobeIcon: 'Suno' },
]
