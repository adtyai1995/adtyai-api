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
 * Built-in tool prices in USD per 1K calls. They must stay equal to
 * seedHardcodedToolPrices in setting/operation_setting/tools.go: the page
 * merges this table under the operator's saved prices and writes the whole
 * merged table back on save, so a wrong value here becomes a real override.
 *
 * Zhipu search engines (10/30/50/50 CNY per 1K) and Alibaba Model Studio
 * search strategies (3/4/4/4 CNY per 1K) are listed here already converted
 * to USD at 7.2 CNY/USD, never as raw CNY list prices.
 */
export const DEFAULT_TOOL_PRICES: Record<string, number> = {
  web_search: 10.0,
  web_search_preview: 10.0,
  'web_search_preview:gpt-4o*': 25.0,
  'web_search_preview:gpt-4.1*': 25.0,
  'web_search_preview:gpt-4o-mini*': 25.0,
  'web_search_preview:gpt-4.1-mini*': 25.0,
  file_search: 2.5,
  google_search: 14.0,
  'google_search:gemini-2.5*': 0.0,
  'google_search:gemini-2.0*': 0.0,
  'google_search:gemini-1.5*': 0.0,
  'google_search_grounded_prompt:gemini-2.5*': 35.0,
  'google_search_grounded_prompt:gemini-2.0*': 35.0,
  'google_search_grounded_prompt:gemini-1.5*': 35.0,
  image_generation: 150.0,
  search_std: 1.39,
  search_pro: 4.17,
  search_pro_sogou: 6.94,
  search_pro_quark: 6.94,
  search_strategy_turbo: 0.42,
  search_strategy_max: 0.56,
  search_strategy_agent: 0.56,
  search_strategy_agent_max: 0.56,
  bing_web_search: 14.0,
  'web_search:grok*': 5.0,
  x_search_posts: 5.0,
  x_search_profiles: 10.0,
  deepseek_search: 0.75,
  deepseek_fetch: 0.75,
}
