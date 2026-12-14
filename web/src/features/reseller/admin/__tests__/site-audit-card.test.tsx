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
import { render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import { SiteAuditCard } from '../components/site-detail-operations-cards'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))

it('keeps chat settings and reasons mentioning refunds visible without exposing retired financial descriptions', () => {
  const row = {
    site_id: 7,
    operator_id: 2,
    old_value: '{"chat_provider":"tawk","notice":"退款请提交工单"}',
    new_value: '{"chat_provider":"off","home_page_content":"Refund policy"}',
    reason: 'Update refund instructions',
    created_at: 1700000000,
  }
  render(
    <SiteAuditCard
      audits={[
        { ...row, id: 1, action: 'adjust' },
        { ...row, id: 2, action: 'brand_update' },
        {
          ...row,
          id: 3,
          action: 'manual_refund',
          old_value: 'refund 10',
          new_value: 'refund 12',
          reason: '退款记录',
        },
      ]}
    />
  )
  expect(
    screen.getAllByText(`${row.old_value} → ${row.new_value}`)
  ).toHaveLength(2)
  expect(screen.getAllByText(row.reason)).toHaveLength(2)
  expect(
    screen.queryByText(/manual_refund|refund 10|refund 12|退款记录/)
  ).toBeNull()
})
