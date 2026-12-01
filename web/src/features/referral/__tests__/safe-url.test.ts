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

import { isSafeAssetOrHttpUrl } from '@/lib/url-validation'

describe('isSafeAssetOrHttpUrl', () => {
  it('accepts referral asset paths and standard http(s) URLs', () => {
    expect(isSafeAssetOrHttpUrl('/api/referral-assets/qr-123.png')).toBe(true)
    expect(isSafeAssetOrHttpUrl('https://cdn.example.com/proof.webp')).toBe(
      true
    )
    expect(isSafeAssetOrHttpUrl('http://assets.example.com/a.jpg')).toBe(true)
  })

  it('rejects dangerous schemes, protocol-relative URLs, backslashes, and traversal', () => {
    expect(isSafeAssetOrHttpUrl('')).toBe(false)
    expect(isSafeAssetOrHttpUrl('   ')).toBe(false)
    expect(isSafeAssetOrHttpUrl('javascript:alert(1)')).toBe(false)
    expect(isSafeAssetOrHttpUrl('data:image/png;base64,AAAA')).toBe(false)
    expect(isSafeAssetOrHttpUrl('//evil.example/qr.png')).toBe(false)
    expect(isSafeAssetOrHttpUrl('/api/referral-assets/')).toBe(false)
    expect(isSafeAssetOrHttpUrl('/api/referral-assets/../secret')).toBe(false)
    expect(isSafeAssetOrHttpUrl('/api/referral-assets/%2e%2e/secret')).toBe(
      false
    )
    expect(isSafeAssetOrHttpUrl('/api/referral-assets/a\\b.png')).toBe(false)
    expect(isSafeAssetOrHttpUrl('https://example.com/a\\b.png')).toBe(false)
  })
})
