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
import { twJoin, twMerge, type ClassNameValue } from 'tailwind-merge'

type ClassDictionary = Record<string, unknown>
type ClassFunction = (...args: never[]) => unknown
export type ClassValue =
  | ClassNameValue
  | number
  | ClassDictionary
  | ClassFunction
  | readonly ClassValue[]

function flattenClassValue(input: ClassValue, out: ClassNameValue[]): void {
  if (!input) return
  if (typeof input === 'string') {
    out.push(input)
    return
  }
  if (typeof input === 'number') {
    out.push(String(input))
    return
  }
  if (Array.isArray(input)) {
    for (const item of input) {
      flattenClassValue(item, out)
    }
    return
  }
  if (typeof input === 'object') {
    for (const [key, value] of Object.entries(input)) {
      if (value) out.push(key)
    }
  }
}

export function cn(...inputs: ClassValue[]) {
  const flat: ClassNameValue[] = []
  for (const input of inputs) {
    flattenClassValue(input, flat)
  }
  return twMerge(twJoin(flat))
}

/**
 * Generates page numbers for pagination with ellipsis
 * @param currentPage - Current page number (1-based)
 * @param totalPages - Total number of pages
 * @returns Array of page numbers and ellipsis strings
 */
export function getPageNumbers(currentPage: number, totalPages: number) {
  const maxVisiblePages = 4
  const rangeWithDots = []

  if (totalPages <= maxVisiblePages) {
    for (let i = 1; i <= totalPages; i++) {
      rangeWithDots.push(i)
    }
  } else {
    rangeWithDots.push(1)

    if (currentPage <= 2) {
      rangeWithDots.push(2)
      rangeWithDots.push('...', totalPages)
    } else if (currentPage >= totalPages - 1) {
      rangeWithDots.push('...')
      rangeWithDots.push(totalPages - 1, totalPages)
    } else {
      rangeWithDots.push('...')
      rangeWithDots.push(currentPage)
      rangeWithDots.push('...', totalPages)
    }
  }

  return rangeWithDots
}

/**
 * Truncate text to a maximum length with ellipsis
 */
export function truncateText(text: string, maxLength: number): string {
  if (!text || text.length <= maxLength) return text
  return `${text.slice(0, maxLength)}...`
}
