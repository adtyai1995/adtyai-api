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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  draftOfTranslationView,
  isTranslationDraftReady,
  saveTranslationConfig,
  type TranslationView,
} from '../api'
import { TranslationConfigSection } from '../translation-config-section'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

const SAVED_VIEW: TranslationView = {
  mode: 'platform',
  protocol: '',
  base_url: '',
  model_name: 'gpt-4o-mini',
  backup_model: '',
  token_mask: '',
  timeout_sec: 30,
  concurrency: 2,
  max_chars: 2500,
  daily_quota: 500,
  retry_limit: 1,
  auto_translate_tickets: false,
  enabled: true,
  saved_at: 1_750_000_000,
  tested_at: 0,
  translated_at: 0,
}

describe('TranslationConfigSection and translation API contract', () => {
  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
  })

  it('keeps saved backend configs submittable without daily_budget_usd and preserves auto_translate_tickets', async () => {
    const draft = draftOfTranslationView(SAVED_VIEW)
    expect(isTranslationDraftReady(draft, SAVED_VIEW.token_mask)).toBe(true)

    const putSpy = vi.spyOn(api, 'put').mockResolvedValueOnce({
      data: { success: true, data: SAVED_VIEW },
    } as never)

    await saveTranslationConfig(
      { ...draft, auto_translate_tickets: true },
      'proof-translation',
      'Failed to save'
    )

    expect(putSpy).toHaveBeenCalledTimes(1)
    const sentPayload = putSpy.mock.calls[0]?.[1] as Record<string, unknown>
    expect(sentPayload).not.toHaveProperty('daily_budget_usd')
    expect(sentPayload.auto_translate_tickets).toBe(true)
  })

  it('renders Beijing time usage label, omits Daily budget input, and keeps the ticket auto-translation switch', () => {
    const draft = draftOfTranslationView(SAVED_VIEW)
    render(
      <TranslationConfigSection
        configPending={false}
        configError={false}
        configErrorObj={null}
        configData={SAVED_VIEW}
        usageData={{
          day: '2026-12-01',
          calls: 12,
          failures: 1,
          latency_ms: 2400,
          cost_usd: '0.03',
        }}
        usageIsError={false}
        draft={draft}
        ready={isTranslationDraftReady(draft, SAVED_VIEW.token_mask)}
        pending={false}
        error=''
        objectKey=''
        source=''
        result=''
        lastTask={null}
        onRetryLoad={vi.fn()}
        onDraftPatch={vi.fn()}
        onSave={vi.fn()}
        onTest={vi.fn()}
        onObjectKeyChange={vi.fn()}
        onSourceChange={vi.fn()}
        onTranslate={vi.fn()}
        onRetryTask={vi.fn()}
      />
    )

    expect(screen.getByText('Today (Beijing time)')).toBeTruthy()
    expect(screen.queryByText('Today (UTC)')).toBeNull()
    expect(screen.queryByLabelText('Daily budget (USD)')).toBeNull()
    expect(
      screen.getByRole('switch', { name: 'Auto-translate support tickets' })
    ).toBeTruthy()
    expect(
      (screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement)
        .disabled
    ).toBe(false)
  })
})
