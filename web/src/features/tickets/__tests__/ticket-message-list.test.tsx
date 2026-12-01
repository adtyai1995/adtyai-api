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

import { ticketDraftLink, ticketRelations } from '../ticket-draft'
import { TicketMessageList } from '../ticket-message-list'
import type { TicketDetail } from '../ticket-types'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('../ticket-image', () => ({
  TicketImage: ({ imageID, label }: { imageID: number; label: string }) => (
    <div data-testid={`ticket-image-${imageID}`}>{label}</div>
  ),
}))

function buildTicketDetail(canNote: boolean): TicketDetail {
  return {
    actions: ['reply'],
    can_note: canNote,
    can_manage: canNote,
    ticket: {
      id: 42,
      type: 'billing',
      user_id: 7,
      site_id: 1,
      team_id: 0,
      title: 'Billing issue',
      status: 'in_progress',
    },
    messages: [
      {
        id: 101,
        author_id: 7,
        author_role: 'customer',
        author_username: 'alice',
        visibility: 'public',
        body: 'Public customer message',
        created_at: 1_700_000_000,
      },
      {
        id: 102,
        author_id: 1,
        author_role: 'platform',
        author_username: 'root',
        visibility: 'internal',
        body: 'Confidential internal ops note',
        created_at: 1_700_000_060,
      },
    ],
    images: [
      {
        id: 201,
        message_id: 101,
        visibility: 'public',
        mime: 'image/png',
        object_id: 'pub-img',
      },
      {
        id: 202,
        message_id: 102,
        visibility: 'internal',
        mime: 'image/png',
        object_id: 'secret-img',
      },
      {
        id: 203,
        visibility: 'internal',
        mime: 'image/png',
        object_id: 'unattached-secret-img',
      },
    ],
  }
}

describe('TicketMessageList defense-in-depth visibility filter', () => {
  afterEach(() => {
    cleanup()
  })

  it('keeps order support and customer wording available without a dedicated refund relation', () => {
    expect(Object.keys(ticketRelations)).not.toContain('refund')
    expect(ticketDraftLink('#ticket:team_refund:42')).toBeNull()
    expect(ticketDraftLink('#ticket:topup:ORD-42')).toEqual({
      kind: 'topup',
      ref: 'ORD-42',
    })
    const detail = buildTicketDetail(false)
    detail.messages[0].body = '我想和客服协商退款'
    render(
      <TicketMessageList
        detail={detail}
        scope='personal'
        userId={7}
        terminal={false}
        busy={false}
        onRequestDeleteImage={vi.fn()}
      />
    )
    expect(screen.getByText('我想和客服协商退款')).toBeTruthy()
  })

  it('hides internal notes and internal attachments when can_note is false', () => {
    render(
      <TicketMessageList
        detail={buildTicketDetail(false)}
        scope='personal'
        userId={7}
        terminal={false}
        busy={false}
        onRequestDeleteImage={vi.fn()}
      />
    )

    expect(screen.getByText('Public customer message')).toBeTruthy()
    expect(screen.queryByText('Confidential internal ops note')).toBeNull()
    expect(screen.queryByText('Internal note')).toBeNull()
    expect(screen.getByTestId('ticket-image-201')).toBeTruthy()
    expect(screen.queryByTestId('ticket-image-202')).toBeNull()
    expect(screen.queryByTestId('ticket-image-203')).toBeNull()
  })

  it('renders internal notes and internal attachments when can_note is true', () => {
    render(
      <TicketMessageList
        detail={buildTicketDetail(true)}
        scope='platform'
        userId={1}
        terminal={false}
        busy={false}
        onRequestDeleteImage={vi.fn()}
      />
    )

    expect(screen.getByText('Public customer message')).toBeTruthy()
    expect(screen.getByText('Confidential internal ops note')).toBeTruthy()
    expect(screen.getByText('Internal note')).toBeTruthy()
    expect(screen.getByTestId('ticket-image-201')).toBeTruthy()
    expect(screen.getByTestId('ticket-image-202')).toBeTruthy()
    expect(screen.getByTestId('ticket-image-203')).toBeTruthy()
  })
})
