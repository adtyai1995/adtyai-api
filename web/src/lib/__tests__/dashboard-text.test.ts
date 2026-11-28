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

import { decodeHtmlEntities } from '../dashboard-text'

describe('decodeHtmlEntities', () => {
  it('decodes named, decimal, and hex entities without relying on DOM', () => {
    expect(typeof document).toBe('undefined')
    expect(
      decodeHtmlEntities(
        '&lt;b&gt;ADTY &amp; Co&lt;/b&gt; &euro;10 &rarr; &#65;&#x42; &Prime;&prime;'
      )
    ).toBe('<b>ADTY & Co</b> €10 → AB ″′')
  })

  it('preserves unknown entities and out-of-range code points verbatim', () => {
    expect(decodeHtmlEntities('&notARealEntity; &#x99999999;')).toBe(
      '&notARealEntity; &#x99999999;'
    )
  })
})
