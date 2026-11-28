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
 * Generates a unique idempotency key for write/mutation requests.
 * Prefers `crypto.randomUUID()`, with a CSPRNG/timestamp fallback for
 * older or non-secure test environments.
 */
export function createIdempotencyKey(prefix?: string): string {
  let token: string
  if (
    typeof globalThis.crypto !== 'undefined' &&
    typeof globalThis.crypto.randomUUID === 'function'
  ) {
    token = globalThis.crypto.randomUUID()
  } else if (
    typeof globalThis.crypto !== 'undefined' &&
    typeof globalThis.crypto.getRandomValues === 'function'
  ) {
    const bytes = new Uint8Array(16)
    globalThis.crypto.getRandomValues(bytes)
    token = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
  } else {
    token = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`
  }
  return prefix ? `${prefix}-${token}` : token
}
