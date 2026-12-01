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
// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'

import { downloadCsvFile, escapeCsvCell, needsCsvFormulaPrefix } from '../csv'
import { applyFaviconToDom, isSafeFaviconUrl } from '../dom-utils'
import { toSafeImagePreviewUrl } from '../safe-image-url'

describe('safe URL, favicon, and CSV utilities', () => {
  afterEach(() => {
    document
      .querySelectorAll('link[rel~="icon"]')
      .forEach((node) => node.remove())
    vi.restoreAllMocks()
  })

  it('allows safe favicon URLs and rejects dangerous schemes', () => {
    expect(isSafeFaviconUrl('/favicon.ico')).toBe(true)
    expect(isSafeFaviconUrl('https://cdn.example.com/icon.png')).toBe(true)
    expect(isSafeFaviconUrl('data:,')).toBe(true)
    expect(isSafeFaviconUrl('data:image/png;base64,iVBORw0KGgo=')).toBe(true)
    expect(isSafeFaviconUrl('javascript:alert(1)')).toBe(false)
    expect(isSafeFaviconUrl('data:text/html,<script>alert(1)</script>')).toBe(
      false
    )
    expect(isSafeFaviconUrl('data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=')).toBe(
      false
    )

    applyFaviconToDom('javascript:alert(1)')
    expect(document.querySelectorAll('link[rel~="icon"]')).toHaveLength(0)

    applyFaviconToDom('https://cdn.example.com/safe.png')
    const icons =
      document.querySelectorAll<HTMLLinkElement>('link[rel~="icon"]')
    expect(icons).toHaveLength(1)
    expect(icons[0].href).toBe('https://cdn.example.com/safe.png')
  })

  it('avoids double UTF-8 BOM when downloadCsvFile receives pre-BOM array chunks', async () => {
    let capturedBlob: Blob | null = null
    const createUrlSpy = vi
      .spyOn(URL, 'createObjectURL')
      .mockImplementation((blob) => {
        capturedBlob = blob as Blob
        return 'blob:csv-test'
      })
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(
      () => undefined
    )

    downloadCsvFile('report.csv', ['', '\uFEFFa,b\r\n', '1,2\r\n'])
    expect(createUrlSpy).toHaveBeenCalledTimes(1)
    if (!capturedBlob) throw new Error('expected captured CSV Blob')
    const bytes = new Uint8Array(await (capturedBlob as Blob).arrayBuffer())
    // Exactly one UTF-8 BOM (EF BB BF) at the start, never doubled.
    expect(bytes.slice(0, 6)).toEqual(
      new Uint8Array([0xef, 0xbb, 0xbf, 0x61, 0x2c, 0x62])
    )
  })

  it('neutralizes CSV formula cells and validates safe image preview URLs', () => {
    expect(needsCsvFormulaPrefix('=SUM(A1:A2)')).toBe(true)
    expect(needsCsvFormulaPrefix('  +cmd')).toBe(true)
    expect(escapeCsvCell('=1+1')).toBe("'=1+1")
    expect(escapeCsvCell('-42.5', { preserveNumeric: true })).toBe('-42.5')

    expect(toSafeImagePreviewUrl('https://img.example.com/a.png')).toBe(
      'https://img.example.com/a.png'
    )
    expect(toSafeImagePreviewUrl('javascript:alert(1)')).toBeNull()
    expect(toSafeImagePreviewUrl('/api/../secret')).toBeNull()
  })
})
