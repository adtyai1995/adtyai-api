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
 * Zero-dependency route search parameter parsers used in `validateSearch`
 * hooks so TanStack Router route manifests never pull Zod into the initial
 * synchronous bundle.
 */

export type SearchValidator<T> = ((search: Record<string, unknown>) => T) & {
  parse: (input: unknown) => T
}

export function createSearchValidator<T>(
  validator: (search: Record<string, unknown>) => T
): SearchValidator<T> {
  const fn = (search: Record<string, unknown>) => validator(search)
  return Object.assign(fn, {
    parse: (input: unknown) =>
      validator(
        input && typeof input === 'object'
          ? (input as Record<string, unknown>)
          : {}
      ),
  })
}

export function asOptionalString(value: unknown): string | undefined {
  return typeof value === 'string' ? value : undefined
}

export function asOptionalStringCatch(
  value: unknown,
  fallback: string
): string | undefined {
  if (value === undefined) return undefined
  return typeof value === 'string' ? value : fallback
}

export function asOptionalNumber(value: unknown): number | undefined {
  if (typeof value === 'number' && Number.isFinite(value)) return value
  if (typeof value === 'string' && value.trim() !== '') {
    const parsed = Number(value)
    if (Number.isFinite(parsed)) return parsed
  }
  return undefined
}

export function asOptionalNumberCatch(
  value: unknown,
  fallback: number | undefined
): number | undefined {
  if (value === undefined) return undefined
  return asOptionalNumber(value) ?? fallback
}

export function asOptionalBoolean(value: unknown): boolean | undefined {
  if (typeof value === 'boolean') return value
  if (value === 'true') return true
  if (value === 'false') return false
  return undefined
}

export function asOptionalStringArrayCatch(
  value: unknown
): string[] | undefined {
  if (value === undefined) return undefined
  if (!Array.isArray(value)) return []
  return value.every((item) => typeof item === 'string') ? value : []
}

export function asEnumOrUndefined<T extends string>(
  value: unknown,
  allowed: readonly T[]
): T | undefined {
  return typeof value === 'string' &&
    (allowed as readonly string[]).includes(value)
    ? (value as T)
    : undefined
}

export function asOptionalEnumArrayCatch<T extends string>(
  value: unknown,
  allowed: readonly T[]
): T[] | undefined {
  if (value === undefined) return undefined
  if (!Array.isArray(value)) return []
  const allowedSet = new Set<string>(allowed)
  return value.every(
    (item): item is T => typeof item === 'string' && allowedSet.has(item)
  )
    ? (value as T[])
    : []
}
