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
// Lazily loaded static URL map for the curated Top 82 LobeHub icons.
// Importing only explicit mono/color SVGs prevents bundling hundreds of unused
// icons and -text/-brand variants into the build output.
import icon_Ai21 from '@lobehub/icons-static-svg/icons/ai21.svg'
import icon_Ai360 from '@lobehub/icons-static-svg/icons/ai360.svg'
import icon_Ai360_color from '@lobehub/icons-static-svg/icons/ai360-color.svg'
import icon_Alibaba from '@lobehub/icons-static-svg/icons/alibaba.svg'
import icon_Alibaba_color from '@lobehub/icons-static-svg/icons/alibaba-color.svg'
import icon_AlibabaCloud from '@lobehub/icons-static-svg/icons/alibabacloud.svg'
import icon_AlibabaCloud_color from '@lobehub/icons-static-svg/icons/alibabacloud-color.svg'
import icon_Anthropic from '@lobehub/icons-static-svg/icons/anthropic.svg'
import icon_AssemblyAI from '@lobehub/icons-static-svg/icons/assemblyai.svg'
import icon_AssemblyAI_color from '@lobehub/icons-static-svg/icons/assemblyai-color.svg'
import icon_Aws from '@lobehub/icons-static-svg/icons/aws.svg'
import icon_Aws_color from '@lobehub/icons-static-svg/icons/aws-color.svg'
import icon_Azure from '@lobehub/icons-static-svg/icons/azure.svg'
import icon_Azure_color from '@lobehub/icons-static-svg/icons/azure-color.svg'
import icon_BAAI from '@lobehub/icons-static-svg/icons/baai.svg'
import icon_Baichuan from '@lobehub/icons-static-svg/icons/baichuan.svg'
import icon_Baichuan_color from '@lobehub/icons-static-svg/icons/baichuan-color.svg'
import icon_Baidu from '@lobehub/icons-static-svg/icons/baidu.svg'
import icon_Baidu_color from '@lobehub/icons-static-svg/icons/baidu-color.svg'
import icon_Bailian from '@lobehub/icons-static-svg/icons/bailian.svg'
import icon_Bailian_color from '@lobehub/icons-static-svg/icons/bailian-color.svg'
import icon_Bedrock from '@lobehub/icons-static-svg/icons/bedrock.svg'
import icon_Bedrock_color from '@lobehub/icons-static-svg/icons/bedrock-color.svg'
import icon_Bfl from '@lobehub/icons-static-svg/icons/bfl.svg'
import icon_ByteDance from '@lobehub/icons-static-svg/icons/bytedance.svg'
import icon_ByteDance_color from '@lobehub/icons-static-svg/icons/bytedance-color.svg'
import icon_Cerebras from '@lobehub/icons-static-svg/icons/cerebras.svg'
import icon_Cerebras_color from '@lobehub/icons-static-svg/icons/cerebras-color.svg'
import icon_Claude from '@lobehub/icons-static-svg/icons/claude.svg'
import icon_Claude_color from '@lobehub/icons-static-svg/icons/claude-color.svg'
import icon_Cline from '@lobehub/icons-static-svg/icons/cline.svg'
import icon_Cloudflare from '@lobehub/icons-static-svg/icons/cloudflare.svg'
import icon_Cloudflare_color from '@lobehub/icons-static-svg/icons/cloudflare-color.svg'
import icon_Cohere from '@lobehub/icons-static-svg/icons/cohere.svg'
import icon_Cohere_color from '@lobehub/icons-static-svg/icons/cohere-color.svg'
import icon_Coze from '@lobehub/icons-static-svg/icons/coze.svg'
import icon_Cursor from '@lobehub/icons-static-svg/icons/cursor.svg'
import icon_DeepSeek from '@lobehub/icons-static-svg/icons/deepseek.svg'
import icon_DeepSeek_color from '@lobehub/icons-static-svg/icons/deepseek-color.svg'
import icon_Dify from '@lobehub/icons-static-svg/icons/dify.svg'
import icon_Dify_color from '@lobehub/icons-static-svg/icons/dify-color.svg'
import icon_Doubao from '@lobehub/icons-static-svg/icons/doubao.svg'
import icon_Doubao_color from '@lobehub/icons-static-svg/icons/doubao-color.svg'
import icon_ElevenLabs from '@lobehub/icons-static-svg/icons/elevenlabs.svg'
import icon_FastGPT from '@lobehub/icons-static-svg/icons/fastgpt.svg'
import icon_FastGPT_color from '@lobehub/icons-static-svg/icons/fastgpt-color.svg'
import icon_Fireworks from '@lobehub/icons-static-svg/icons/fireworks.svg'
import icon_Fireworks_color from '@lobehub/icons-static-svg/icons/fireworks-color.svg'
import icon_Flux from '@lobehub/icons-static-svg/icons/flux.svg'
import icon_Gemini from '@lobehub/icons-static-svg/icons/gemini.svg'
import icon_Gemini_color from '@lobehub/icons-static-svg/icons/gemini-color.svg'
import icon_Google from '@lobehub/icons-static-svg/icons/google.svg'
import icon_Google_color from '@lobehub/icons-static-svg/icons/google-color.svg'
import icon_Grok from '@lobehub/icons-static-svg/icons/grok.svg'
import icon_Groq from '@lobehub/icons-static-svg/icons/groq.svg'
import icon_Hailuo from '@lobehub/icons-static-svg/icons/hailuo.svg'
import icon_Hailuo_color from '@lobehub/icons-static-svg/icons/hailuo-color.svg'
import icon_HuggingFace from '@lobehub/icons-static-svg/icons/huggingface.svg'
import icon_HuggingFace_color from '@lobehub/icons-static-svg/icons/huggingface-color.svg'
import icon_Hunyuan from '@lobehub/icons-static-svg/icons/hunyuan.svg'
import icon_Hunyuan_color from '@lobehub/icons-static-svg/icons/hunyuan-color.svg'
import icon_Ideogram from '@lobehub/icons-static-svg/icons/ideogram.svg'
import icon_InternLM from '@lobehub/icons-static-svg/icons/internlm.svg'
import icon_InternLM_color from '@lobehub/icons-static-svg/icons/internlm-color.svg'
import icon_Jimeng from '@lobehub/icons-static-svg/icons/jimeng.svg'
import icon_Jimeng_color from '@lobehub/icons-static-svg/icons/jimeng-color.svg'
import icon_Jina from '@lobehub/icons-static-svg/icons/jina.svg'
import icon_Kimi from '@lobehub/icons-static-svg/icons/kimi.svg'
import icon_Kimi_color from '@lobehub/icons-static-svg/icons/kimi-color.svg'
import icon_Kling from '@lobehub/icons-static-svg/icons/kling.svg'
import icon_Kling_color from '@lobehub/icons-static-svg/icons/kling-color.svg'
import icon_Luma from '@lobehub/icons-static-svg/icons/luma.svg'
import icon_Luma_color from '@lobehub/icons-static-svg/icons/luma-color.svg'
import icon_MCP from '@lobehub/icons-static-svg/icons/mcp.svg'
import icon_Meta from '@lobehub/icons-static-svg/icons/meta.svg'
import icon_Meta_color from '@lobehub/icons-static-svg/icons/meta-color.svg'
import icon_Microsoft from '@lobehub/icons-static-svg/icons/microsoft.svg'
import icon_Microsoft_color from '@lobehub/icons-static-svg/icons/microsoft-color.svg'
import icon_Midjourney from '@lobehub/icons-static-svg/icons/midjourney.svg'
import icon_Minimax from '@lobehub/icons-static-svg/icons/minimax.svg'
import icon_Minimax_color from '@lobehub/icons-static-svg/icons/minimax-color.svg'
import icon_Mistral from '@lobehub/icons-static-svg/icons/mistral.svg'
import icon_Mistral_color from '@lobehub/icons-static-svg/icons/mistral-color.svg'
import icon_Moonshot from '@lobehub/icons-static-svg/icons/moonshot.svg'
import icon_NewAPI from '@lobehub/icons-static-svg/icons/newapi.svg'
import icon_NewAPI_color from '@lobehub/icons-static-svg/icons/newapi-color.svg'
import icon_NousResearch from '@lobehub/icons-static-svg/icons/nousresearch.svg'
import icon_Nvidia from '@lobehub/icons-static-svg/icons/nvidia.svg'
import icon_Nvidia_color from '@lobehub/icons-static-svg/icons/nvidia-color.svg'
import icon_Ollama from '@lobehub/icons-static-svg/icons/ollama.svg'
import icon_OpenAI from '@lobehub/icons-static-svg/icons/openai.svg'
import icon_OpenRouter from '@lobehub/icons-static-svg/icons/openrouter.svg'
import icon_OpenRouter_color from '@lobehub/icons-static-svg/icons/openrouter-color.svg'
import icon_Perplexity from '@lobehub/icons-static-svg/icons/perplexity.svg'
import icon_Perplexity_color from '@lobehub/icons-static-svg/icons/perplexity-color.svg'
import icon_Pika from '@lobehub/icons-static-svg/icons/pika.svg'
import icon_Qwen from '@lobehub/icons-static-svg/icons/qwen.svg'
import icon_Qwen_color from '@lobehub/icons-static-svg/icons/qwen-color.svg'
import icon_Replicate from '@lobehub/icons-static-svg/icons/replicate.svg'
import icon_Runway from '@lobehub/icons-static-svg/icons/runway.svg'
import icon_SambaNova from '@lobehub/icons-static-svg/icons/sambanova.svg'
import icon_SambaNova_color from '@lobehub/icons-static-svg/icons/sambanova-color.svg'
import icon_SenseNova from '@lobehub/icons-static-svg/icons/sensenova.svg'
import icon_SenseNova_color from '@lobehub/icons-static-svg/icons/sensenova-color.svg'
import icon_SiliconCloud from '@lobehub/icons-static-svg/icons/siliconcloud.svg'
import icon_SiliconCloud_color from '@lobehub/icons-static-svg/icons/siliconcloud-color.svg'
import icon_Sora from '@lobehub/icons-static-svg/icons/sora.svg'
import icon_Sora_color from '@lobehub/icons-static-svg/icons/sora-color.svg'
import icon_Spark from '@lobehub/icons-static-svg/icons/spark.svg'
import icon_Spark_color from '@lobehub/icons-static-svg/icons/spark-color.svg'
import icon_Stability from '@lobehub/icons-static-svg/icons/stability.svg'
import icon_Stability_color from '@lobehub/icons-static-svg/icons/stability-color.svg'
import icon_Stepfun from '@lobehub/icons-static-svg/icons/stepfun.svg'
import icon_Stepfun_color from '@lobehub/icons-static-svg/icons/stepfun-color.svg'
import icon_Suno from '@lobehub/icons-static-svg/icons/suno.svg'
import icon_Tencent from '@lobehub/icons-static-svg/icons/tencent.svg'
import icon_Tencent_color from '@lobehub/icons-static-svg/icons/tencent-color.svg'
import icon_Together from '@lobehub/icons-static-svg/icons/together.svg'
import icon_Together_color from '@lobehub/icons-static-svg/icons/together-color.svg'
import icon_VertexAI from '@lobehub/icons-static-svg/icons/vertexai.svg'
import icon_VertexAI_color from '@lobehub/icons-static-svg/icons/vertexai-color.svg'
import icon_Vidu from '@lobehub/icons-static-svg/icons/vidu.svg'
import icon_Vidu_color from '@lobehub/icons-static-svg/icons/vidu-color.svg'
import icon_Vllm from '@lobehub/icons-static-svg/icons/vllm.svg'
import icon_Vllm_color from '@lobehub/icons-static-svg/icons/vllm-color.svg'
import icon_Volcengine from '@lobehub/icons-static-svg/icons/volcengine.svg'
import icon_Volcengine_color from '@lobehub/icons-static-svg/icons/volcengine-color.svg'
import icon_Wenxin from '@lobehub/icons-static-svg/icons/wenxin.svg'
import icon_Wenxin_color from '@lobehub/icons-static-svg/icons/wenxin-color.svg'
import icon_Windsurf from '@lobehub/icons-static-svg/icons/windsurf.svg'
import icon_XAI from '@lobehub/icons-static-svg/icons/xai.svg'
import icon_XiaomiMiMo from '@lobehub/icons-static-svg/icons/xiaomimimo.svg'
import icon_Xinference from '@lobehub/icons-static-svg/icons/xinference.svg'
import icon_Xinference_color from '@lobehub/icons-static-svg/icons/xinference-color.svg'
import icon_Yi from '@lobehub/icons-static-svg/icons/yi.svg'
import icon_Yi_color from '@lobehub/icons-static-svg/icons/yi-color.svg'
import icon_Zhipu from '@lobehub/icons-static-svg/icons/zhipu.svg'
import icon_Zhipu_color from '@lobehub/icons-static-svg/icons/zhipu-color.svg'

export const LOBE_ICON_URLS: Record<string, string> = {
  'ai21': icon_Ai21,
  'ai360': icon_Ai360,
  'ai360-color': icon_Ai360_color,
  'alibaba': icon_Alibaba,
  'alibaba-color': icon_Alibaba_color,
  'alibabacloud': icon_AlibabaCloud,
  'alibabacloud-color': icon_AlibabaCloud_color,
  'anthropic': icon_Anthropic,
  'assemblyai': icon_AssemblyAI,
  'assemblyai-color': icon_AssemblyAI_color,
  'aws': icon_Aws,
  'aws-color': icon_Aws_color,
  'azure': icon_Azure,
  'azure-color': icon_Azure_color,
  'baai': icon_BAAI,
  'baichuan': icon_Baichuan,
  'baichuan-color': icon_Baichuan_color,
  'baidu': icon_Baidu,
  'baidu-color': icon_Baidu_color,
  'bailian': icon_Bailian,
  'bailian-color': icon_Bailian_color,
  'bedrock': icon_Bedrock,
  'bedrock-color': icon_Bedrock_color,
  'bfl': icon_Bfl,
  'bytedance': icon_ByteDance,
  'bytedance-color': icon_ByteDance_color,
  'cerebras': icon_Cerebras,
  'cerebras-color': icon_Cerebras_color,
  'claude': icon_Claude,
  'claude-color': icon_Claude_color,
  'cline': icon_Cline,
  'cloudflare': icon_Cloudflare,
  'cloudflare-color': icon_Cloudflare_color,
  'cohere': icon_Cohere,
  'cohere-color': icon_Cohere_color,
  'coze': icon_Coze,
  'cursor': icon_Cursor,
  'deepseek': icon_DeepSeek,
  'deepseek-color': icon_DeepSeek_color,
  'dify': icon_Dify,
  'dify-color': icon_Dify_color,
  'doubao': icon_Doubao,
  'doubao-color': icon_Doubao_color,
  'elevenlabs': icon_ElevenLabs,
  'fastgpt': icon_FastGPT,
  'fastgpt-color': icon_FastGPT_color,
  'fireworks': icon_Fireworks,
  'fireworks-color': icon_Fireworks_color,
  'flux': icon_Flux,
  'gemini': icon_Gemini,
  'gemini-color': icon_Gemini_color,
  'google': icon_Google,
  'google-color': icon_Google_color,
  'grok': icon_Grok,
  'groq': icon_Groq,
  'hailuo': icon_Hailuo,
  'hailuo-color': icon_Hailuo_color,
  'huggingface': icon_HuggingFace,
  'huggingface-color': icon_HuggingFace_color,
  'hunyuan': icon_Hunyuan,
  'hunyuan-color': icon_Hunyuan_color,
  'ideogram': icon_Ideogram,
  'internlm': icon_InternLM,
  'internlm-color': icon_InternLM_color,
  'jimeng': icon_Jimeng,
  'jimeng-color': icon_Jimeng_color,
  'jina': icon_Jina,
  'kimi': icon_Kimi,
  'kimi-color': icon_Kimi_color,
  'kling': icon_Kling,
  'kling-color': icon_Kling_color,
  'luma': icon_Luma,
  'luma-color': icon_Luma_color,
  'mcp': icon_MCP,
  'meta': icon_Meta,
  'meta-color': icon_Meta_color,
  'microsoft': icon_Microsoft,
  'microsoft-color': icon_Microsoft_color,
  'midjourney': icon_Midjourney,
  'minimax': icon_Minimax,
  'minimax-color': icon_Minimax_color,
  'mistral': icon_Mistral,
  'mistral-color': icon_Mistral_color,
  'moonshot': icon_Moonshot,
  'newapi': icon_NewAPI,
  'newapi-color': icon_NewAPI_color,
  'nousresearch': icon_NousResearch,
  'nvidia': icon_Nvidia,
  'nvidia-color': icon_Nvidia_color,
  'ollama': icon_Ollama,
  'openai': icon_OpenAI,
  'openrouter': icon_OpenRouter,
  'openrouter-color': icon_OpenRouter_color,
  'perplexity': icon_Perplexity,
  'perplexity-color': icon_Perplexity_color,
  'pika': icon_Pika,
  'qwen': icon_Qwen,
  'qwen-color': icon_Qwen_color,
  'replicate': icon_Replicate,
  'runway': icon_Runway,
  'sambanova': icon_SambaNova,
  'sambanova-color': icon_SambaNova_color,
  'sensenova': icon_SenseNova,
  'sensenova-color': icon_SenseNova_color,
  'siliconcloud': icon_SiliconCloud,
  'siliconcloud-color': icon_SiliconCloud_color,
  'sora': icon_Sora,
  'sora-color': icon_Sora_color,
  'spark': icon_Spark,
  'spark-color': icon_Spark_color,
  'stability': icon_Stability,
  'stability-color': icon_Stability_color,
  'stepfun': icon_Stepfun,
  'stepfun-color': icon_Stepfun_color,
  'suno': icon_Suno,
  'tencent': icon_Tencent,
  'tencent-color': icon_Tencent_color,
  'together': icon_Together,
  'together-color': icon_Together_color,
  'vertexai': icon_VertexAI,
  'vertexai-color': icon_VertexAI_color,
  'vidu': icon_Vidu,
  'vidu-color': icon_Vidu_color,
  'vllm': icon_Vllm,
  'vllm-color': icon_Vllm_color,
  'volcengine': icon_Volcengine,
  'volcengine-color': icon_Volcengine_color,
  'wenxin': icon_Wenxin,
  'wenxin-color': icon_Wenxin_color,
  'windsurf': icon_Windsurf,
  'xai': icon_XAI,
  'xiaomimimo': icon_XiaomiMiMo,
  'xinference': icon_Xinference,
  'xinference-color': icon_Xinference_color,
  'yi': icon_Yi,
  'yi-color': icon_Yi_color,
  'zhipu': icon_Zhipu,
  'zhipu-color': icon_Zhipu_color,
}
