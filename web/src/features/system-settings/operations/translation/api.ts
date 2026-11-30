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
import { api, securityProofConfig } from '@/lib/api'
import { isTranslationNotReadyMarker } from '@/lib/dashboard-text'
import { createServerError } from '@/lib/server-error-message'

/** GET /api/adty/admin/translation (service.AdtyTranslationView). */
export type TranslationView = {
  mode: string
  protocol: string
  base_url: string
  model_name: string
  backup_model: string
  token_mask: string
  timeout_sec: number
  concurrency: number
  max_chars: number
  daily_quota: number
  daily_budget_usd?: number | string
  retry_limit: number
  auto_translate_tickets?: boolean
  enabled: boolean
  saved_at: number
  tested_at: number
  translated_at: number
}

/** GET /api/adty/admin/translation/usage: today's calls (UTC day). */
export type TranslationUsage = {
  day: string
  calls: number
  failures: number
  latency_ms: number
  cost_usd: string
}

/** GET /api/adty/admin/translation/tasks (service.AdtyTranslationTaskView). */
export type TranslationTask = {
  id: number
  job_id?: number
  object_key: string
  version: number
  source: string
  english: string
  status: string
  human_edited?: boolean
  model_name?: string
  notice?: string
  updated_at?: number
}

/** GET /api/adty/admin/translation/glossary (model.AdtyGlossaryTerm). */
export type GlossaryTerm = {
  id: number
  source: string
  locale: string
  target: string
}

export type TranslationDraft = {
  mode: string
  protocol: string
  base_url: string
  token: string
  model_name: string
  backup_model: string
  timeout_sec: string
  concurrency: string
  max_chars: string
  daily_quota: string
  daily_budget_usd: string
  retry_limit: string
  auto_translate_tickets: boolean
  enabled: boolean
}

export type GlossaryDraft = {
  id: number
  source: string
  locale: string
  target: string
}

export type LastTranslationTask = {
  object_key: string
  version: number
  status: string
}

export type TranslationRunPayload = {
  object_key?: string
  english?: string
  notice?: string
  source?: string
  status?: string
  version?: number
}

export const TRANSLATION_MAX_CHARS_MIN = 1
export const TRANSLATION_MAX_CHARS_MAX = 2500
export const TRANSLATION_RETRY_LIMIT_MAX = 2
export const TRANSLATION_TIMEOUT_SEC_MAX = 300

export const TRANSLATION_NUMBER_FIELDS = [
  'timeout_sec',
  'concurrency',
  'max_chars',
  'daily_quota',
  'retry_limit',
] as const

export type TranslationNumberFieldKey =
  (typeof TRANSLATION_NUMBER_FIELDS)[number]

export type TranslationValidatedFieldKey =
  | TranslationNumberFieldKey
  | 'daily_budget_usd'

const DECIMAL_BUDGET_RE = /^\d+(?:\.\d{1,6})?$/

export function getTranslationFieldErrorKey(
  field: TranslationValidatedFieldKey,
  rawValue: string
): string | null {
  const trimmed = rawValue.trim()
  if (field === 'daily_budget_usd') {
    if (!DECIMAL_BUDGET_RE.test(trimmed)) {
      return 'Must be a number greater than 0'
    }
    const parsed = Number(trimmed)
    return Number.isFinite(parsed) && parsed > 0
      ? null
      : 'Must be a number greater than 0'
  }
  if (!/^\d+$/.test(trimmed)) {
    switch (field) {
      case 'timeout_sec':
        return 'Must be an integer between 0 and 300'
      case 'max_chars':
        return 'Must be an integer between 1 and 2500'
      case 'retry_limit':
        return 'Must be an integer between 0 and 2'
      case 'concurrency':
      case 'daily_quota':
        return 'Must be a positive integer'
    }
  }
  const value = Number(trimmed)
  switch (field) {
    case 'timeout_sec':
      return value >= 0 && value <= TRANSLATION_TIMEOUT_SEC_MAX
        ? null
        : 'Must be an integer between 0 and 300'
    case 'concurrency':
    case 'daily_quota':
      return value >= 1 ? null : 'Must be a positive integer'
    case 'max_chars':
      return value >= TRANSLATION_MAX_CHARS_MIN &&
        value <= TRANSLATION_MAX_CHARS_MAX
        ? null
        : 'Must be an integer between 1 and 2500'
    case 'retry_limit':
      return value >= 0 && value <= TRANSLATION_RETRY_LIMIT_MAX
        ? null
        : 'Must be an integer between 0 and 2'
  }
}

export const EMPTY_GLOSSARY_DRAFT: GlossaryDraft = {
  id: 0,
  source: '',
  locale: 'en',
  target: '',
}

export function translationTaskStatusLabel(
  status: string,
  t: (key: string) => string
): string {
  switch (status) {
    case 'ready':
      return t('Ready')
    case 'failed':
      return t('Failed')
    case 'pending':
      return t('Pending')
    default:
      return status
  }
}

export function draftOfTranslationView(
  view: TranslationView | undefined
): TranslationDraft {
  const rawBudget = view?.daily_budget_usd
  const dailyBudget =
    rawBudget !== undefined &&
    rawBudget !== null &&
    String(rawBudget).trim() !== ''
      ? String(rawBudget).trim()
      : ''
  return {
    mode: view?.mode || 'platform',
    protocol: view?.protocol || 'openai',
    base_url: view?.base_url ?? '',
    token: '',
    model_name: view?.model_name ?? '',
    backup_model: view?.backup_model ?? '',
    timeout_sec: String(view?.timeout_sec ?? 0),
    concurrency:
      view?.concurrency !== undefined ? String(view.concurrency) : '1',
    max_chars:
      view?.max_chars !== undefined
        ? String(view.max_chars)
        : String(TRANSLATION_MAX_CHARS_MAX),
    daily_quota:
      view?.daily_quota !== undefined ? String(view.daily_quota) : '100',
    daily_budget_usd: dailyBudget,
    retry_limit: String(view?.retry_limit ?? 0),
    auto_translate_tickets: Boolean(view?.auto_translate_tickets),
    enabled: view?.enabled ?? false,
  }
}

export function isTranslationDraftReady(
  draft: TranslationDraft,
  tokenMask: string | undefined
): boolean {
  const independent = draft.mode === 'independent'
  const numbersValid =
    TRANSLATION_NUMBER_FIELDS.every(
      (key) => getTranslationFieldErrorKey(key, draft[key]) === null
    ) &&
    getTranslationFieldErrorKey('daily_budget_usd', draft.daily_budget_usd) ===
      null
  const hasIndependentToken =
    Boolean(tokenMask?.trim()) || draft.token.trim() !== ''
  return (
    draft.model_name.trim() !== '' &&
    numbersValid &&
    (!independent || (draft.base_url.trim() !== '' && hasIndependentToken))
  )
}

export function formatTranslationRunOutput(
  data: TranslationRunPayload | undefined,
  fallbackSource: string,
  t: (key: string) => string
): string {
  const isUnreadyStatus = Boolean(data?.status && data.status !== 'ready')
  const noticeText =
    !data?.notice ||
    isTranslationNotReadyMarker(data.notice) ||
    (isUnreadyStatus && !data.english)
      ? t('English is not ready')
      : data.notice
  return data?.english || `${data?.source || fallbackSource}\n${noticeText}`
}

async function readData<T>(
  promise: Promise<{ data: unknown }>,
  fallback: string
): Promise<T> {
  const response = await promise
  const body = response.data as {
    success?: boolean
    data?: T
    message?: string
  }
  if (!body.success || body.data === undefined) {
    throw createServerError(body, fallback)
  }
  return body.data
}

function extractList<T>(raw: unknown, key: string): T[] {
  if (Array.isArray(raw)) return raw as T[]
  if (raw && typeof raw === 'object' && key in raw) {
    const nested = (raw as Record<string, unknown>)[key]
    if (Array.isArray(nested)) return nested as T[]
  }
  return []
}

export function fetchTranslationConfig(fallback: string) {
  return readData<TranslationView>(
    api.get('/api/adty/admin/translation'),
    fallback
  )
}

export function fetchTranslationUsage(fallback: string) {
  return readData<TranslationUsage>(
    api.get('/api/adty/admin/translation/usage'),
    fallback
  )
}

export async function fetchTranslationTasks(
  fallback: string
): Promise<TranslationTask[]> {
  const data = await readData<unknown>(
    api.get('/api/adty/admin/translation/tasks'),
    fallback
  )
  return extractList<TranslationTask>(data, 'tasks')
}

export async function fetchTranslationGlossary(
  fallback: string
): Promise<GlossaryTerm[]> {
  const data = await readData<unknown>(
    api.get('/api/adty/admin/translation/glossary'),
    fallback
  )
  return extractList<GlossaryTerm>(data, 'terms')
}

export function saveTranslationConfig(
  draft: TranslationDraft,
  proofToken: string,
  fallback: string
) {
  const independent = draft.mode === 'independent'
  return readData(
    api.put(
      '/api/adty/admin/translation',
      {
        mode: draft.mode,
        protocol: independent ? draft.protocol : '',
        base_url: independent ? draft.base_url.trim() : '',
        token: independent ? draft.token.trim() : '',
        model_name: draft.model_name.trim(),
        backup_model: draft.backup_model.trim(),
        timeout_sec: Number(draft.timeout_sec),
        concurrency: Number(draft.concurrency),
        max_chars: Number(draft.max_chars),
        daily_quota: Number(draft.daily_quota),
        daily_budget_usd: Number(draft.daily_budget_usd.trim()),
        retry_limit: Number(draft.retry_limit),
        auto_translate_tickets: draft.auto_translate_tickets,
        enabled: draft.enabled,
      },
      securityProofConfig(proofToken)
    ),
    fallback
  )
}

export function testTranslationConnection(
  proofToken: string,
  fallback: string
) {
  return readData(
    api.post(
      '/api/adty/admin/translation/test',
      undefined,
      securityProofConfig(proofToken)
    ),
    fallback
  )
}

export async function runTranslationRequest(
  objectKey: string,
  source: string,
  fallback: string
): Promise<TranslationRunPayload | undefined> {
  const response = await api.post('/api/adty/admin/translation/run', {
    object_key: objectKey,
    source,
  })
  const body = response.data as {
    success?: boolean
    message?: string
    data?: TranslationRunPayload
  }
  if (!body.success) {
    throw createServerError(body, fallback)
  }
  return body.data
}

export function retryTranslationTaskRequest(
  objectKey: string,
  version: number,
  fallback: string
) {
  return readData<TranslationRunPayload>(
    api.post('/api/adty/admin/translation/retry', {
      object_key: objectKey,
      version,
    }),
    fallback
  )
}

export function saveManualTranslationRequest(
  objectKey: string,
  english: string,
  fallback: string
) {
  return readData(
    api.put('/api/adty/admin/translation/edit', {
      object_key: objectKey,
      english,
    }),
    fallback
  )
}

export function saveGlossaryTermRequest(
  draft: GlossaryDraft,
  fallback: string
) {
  const payload = {
    source: draft.source.trim(),
    locale: draft.locale,
    target: draft.target.trim(),
  }
  if (draft.id > 0) {
    return readData(
      api.put(`/api/adty/admin/translation/glossary/${draft.id}`, payload),
      fallback
    )
  }
  return readData(
    api.post('/api/adty/admin/translation/glossary', payload),
    fallback
  )
}

export function deleteGlossaryTermRequest(id: number, fallback: string) {
  return readData(
    api.delete(`/api/adty/admin/translation/glossary/${id}`),
    fallback
  )
}
