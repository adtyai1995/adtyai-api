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

import { describe, expect, it } from 'vitest'

import { DEFAULT_TOOL_PRICES } from '../billing/tool-price-defaults'

describe('built-in tool prices', () => {
  it('lists Zhipu and Alibaba search tiers in USD, not raw CNY list prices', () => {
    // Same values as seedHardcodedToolPrices in setting/operation_setting/tools.go
    // (CNY list price / 7.2, rounded to cents).
    const usdPerThousandCalls = {
      search_std: 1.39,
      search_pro: 4.17,
      search_pro_sogou: 6.94,
      search_pro_quark: 6.94,
      search_strategy_turbo: 0.42,
      search_strategy_max: 0.56,
      search_strategy_agent: 0.56,
      search_strategy_agent_max: 0.56,
    }

    for (const [tool, usd] of Object.entries(usdPerThousandCalls)) {
      expect(DEFAULT_TOOL_PRICES[tool], tool).toBe(usd)
    }
  })
})
