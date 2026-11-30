const collator = new Intl.Collator('zh-CN', {
  numeric: true,
  sensitivity: 'base',
})

/** Alphabetic display order, with numeric suffixes in ascending order. */
export function compareGroupNames(a?: string, b?: string): number {
  if (!a || !b) return Number(Boolean(b)) - Number(Boolean(a))
  return collator.compare(a, b)
}
