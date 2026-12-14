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
import { toast } from 'sonner'
import { create } from 'zustand'

import { useAuthStore } from '@/stores/auth-store'

export const TICKET_UPLOAD_TOAST = 'ticket-upload-failure'

export type Audience = 'personal' | 'team'
export type PendingCreateFile = { id: string; file: File }

export type DraftFields = {
  type?: string
  title: string
  body: string
  priority: string
  createFiles: PendingCreateFile[]
}

type DraftContext = {
  type: string
  audience: Audience
  relatedKind: string
  related: string
  teamId?: number
}

export const personal: DraftContext = {
  type: 'other',
  audience: 'personal',
  relatedKind: '',
  related: '',
}

export type FailedUpload = {
  ticketId: number
  ticketNumber: string
  scope: Audience
  teamId?: number
  messageId: number
  files: PendingCreateFile[]
  reason: string
}

function ticketSession(epoch: number) {
  return {
    epoch,
    context: personal,
    drafts: {} as Record<string, DraftFields>,
    replies: {} as Record<string, { reply?: string; note?: string }>,
    creating: false,
    uploads: [] as FailedUpload[],
    attempts: new Map<string, { key: string; value: string }>(),
  }
}

// Files stay in this tab's memory. Observe logout even when no support route
// is mounted; a later login as the same user must start a new draft lifetime.
export const useTicketSession = create(() => ticketSession(0))
useAuthStore.subscribe(({ auth }, previous) => {
  const before = previous.auth
  if (
    auth.user?.id !== before.user?.id ||
    auth.session?.sid !== before.session?.sid ||
    auth.user?.site_id !== before.user?.site_id
  ) {
    if (useTicketSession.getState().uploads.length) {
      toast.dismiss(TICKET_UPLOAD_TOAST)
    }
    useTicketSession.setState(({ epoch }) => ticketSession(epoch + 1))
  }
})
