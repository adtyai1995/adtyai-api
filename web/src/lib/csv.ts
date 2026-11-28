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

const PURE_DECIMAL_RE = /^-?\d+(?:\.\d+)?$/
const CSV_FORMULA_LEAD_CHARS = new Set(['=', '+', '-', '@'])

function isLeadingCsvWhitespaceOrControl(char: string): boolean {
  const code = char.charCodeAt(0)
  return code <= 0x20 || (code >= 0x7f && code <= 0x9f) || /\s/.test(char)
}

/**
 * Returns true when a spreadsheet application could interpret `value` as a
 * formula or control-prefixed payload (leading `=`, `+`, `-`, `@`, `\t`, `\r`,
 * or other control/whitespace followed by a formula operator).
 */
export function needsCsvFormulaPrefix(value: string): boolean {
  if (value.length === 0) return false
  const firstCode = value.charCodeAt(0)
  if (firstCode < 0x20 || (firstCode >= 0x7f && firstCode <= 0x9f)) {
    return true
  }
  let index = 0
  while (
    index < value.length &&
    isLeadingCsvWhitespaceOrControl(value[index])
  ) {
    index += 1
  }
  if (index >= value.length) return false
  return CSV_FORMULA_LEAD_CHARS.has(value[index])
}

export interface EscapeCsvCellOptions {
  /** Preserve pure decimal strings (including negative numbers) without formula prefixing. */
  preserveNumeric?: boolean
  /** Always wrap the escaped value in double quotes (RFC 4180). */
  alwaysQuote?: boolean
}

/**
 * Escapes one CSV cell with RFC 4180 double-quote escaping and spreadsheet
 * formula-injection neutralization.
 */
export function escapeCsvCell(
  value: unknown,
  options?: EscapeCsvCellOptions
): string {
  const str = String(value ?? '')
  const preserveNumeric = options?.preserveNumeric ?? false
  const alwaysQuote = options?.alwaysQuote ?? false

  if (preserveNumeric) {
    const trimmed = str.trim()
    if (
      trimmed !== '' &&
      PURE_DECIMAL_RE.test(trimmed) &&
      Number.isFinite(Number(trimmed))
    ) {
      return alwaysQuote ? `"${trimmed}"` : trimmed
    }
  }

  const safe = needsCsvFormulaPrefix(str) ? `'${str}` : str
  if (
    alwaysQuote ||
    safe.includes('"') ||
    safe.includes(',') ||
    safe.includes('\n') ||
    safe.includes('\r')
  ) {
    return `"${safe.replaceAll('"', '""')}"`
  }
  return safe
}

export interface CsvCellSpec {
  value: unknown
  numeric?: boolean
}

/** Formats a single CSV row without a trailing newline. */
export function formatCsvRow(
  cells: ReadonlyArray<string | number | null | undefined | CsvCellSpec>,
  options?: EscapeCsvCellOptions
): string {
  return cells
    .map((cell) => {
      if (cell !== null && typeof cell === 'object' && 'value' in cell) {
        return escapeCsvCell(cell.value, {
          ...options,
          preserveNumeric: cell.numeric ?? options?.preserveNumeric,
        })
      }
      return escapeCsvCell(cell, options)
    })
    .join(',')
}

/** Builds a CRLF-terminated CSV line with every cell quoted and formula-safe. */
export function toQuotedCsvLine(
  cells: ReadonlyArray<string | number | null | undefined>
): string {
  const quoted = cells.map((cell) => {
    const str = String(cell ?? '')
    const text =
      needsCsvFormulaPrefix(str) && !PURE_DECIMAL_RE.test(str)
        ? `'${str}`
        : str
    return `"${text.replaceAll('"', '""')}"`
  })
  return `${quoted.join(',')}\r\n`
}

/** Prepends a UTF-8 BOM to CSV content if not already present. */
export function withUtf8Bom(content: string): string {
  return content.startsWith('\uFEFF') ? content : `\uFEFF${content}`
}

/** Triggers a browser download of UTF-8 CSV content (with BOM) and revokes the Blob URL. */
export function downloadCsvFile(
  filename: string,
  content: string | readonly string[]
): void {
  if (typeof document === 'undefined' || typeof URL === 'undefined') return
  let parts: BlobPart[]
  if (typeof content === 'string') {
    parts = [withUtf8Bom(content)]
  } else {
    const firstNonEmpty = content.find((chunk) => chunk.length > 0)
    parts = firstNonEmpty?.startsWith('\uFEFF')
      ? [...content]
      : ['\uFEFF', ...content]
  }
  const blob = new Blob(parts, { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = filename
  anchor.style.display = 'none'
  document.body.append(anchor)
  anchor.click()
  anchor.remove()
  if (typeof window !== 'undefined' && typeof window.setTimeout === 'function') {
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  } else {
    URL.revokeObjectURL(url)
  }
}
