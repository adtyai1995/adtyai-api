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
import { useState } from 'react'

import {
  chatDraft,
  chatSnapshot,
  validateChat,
} from '@/components/settings/live-chat'
import { CHAT_FIELDS, type ChatSettings } from '@/lib/site-types'

/** All four chat values share a single baseline, frozen on the first edit. */
export function useBrandChat(brand: Partial<ChatSettings>, active = true) {
  const [chatEdit, setEdit] = useState<{
    original: ChatSettings
    patch: Partial<ChatSettings>
  } | null>(null)
  const edit = active ? chatEdit : null
  const current = chatSnapshot(brand)
  const original = edit?.original ?? current
  const value = { ...chatDraft(original), ...edit?.patch }
  const validation = validateChat(value)
  const conflicts = CHAT_FIELDS.filter((key) => current[key] !== original[key])

  function update(changes: Partial<ChatSettings>, baseline = original) {
    const saved = chatDraft(baseline)
    const patch: Partial<ChatSettings> = {}
    for (const key of CHAT_FIELDS) {
      const next = changes[key] ?? saved[key]
      if (next !== saved[key]) patch[key] = next
    }
    setEdit(Object.keys(patch).length ? { original: baseline, patch } : null)
  }

  return {
    value,
    validation,
    dirty: !!edit,
    invalid: !!edit && (validation.invalid || conflicts.length > 0),
    conflicts,
    // Migrate an inferred choice on the first chat write. Keep it out of
    // the user's edits so conflict recovery preserves a newer provider.
    patch:
      edit && !original.chat_provider
        ? { ...edit.patch, chat_provider: value.chat_provider }
        : edit?.patch,
    expected: edit?.original,
    onChange: (changes: Partial<ChatSettings>) =>
      update({ ...edit?.patch, ...changes }),
    keepChanges: () => update({ ...edit?.patch }, current),
    reset: () => setEdit(null),
  }
}

type SupportSettings = ChatSettings & { support_contact: string }

/** Subsites can edit the support contact independently of live chat. */
export function useBrandSupport(
  brand: Partial<SupportSettings>,
  active: boolean
) {
  const chat = useBrandChat(brand, active)
  const saved = brand.support_contact ?? ''
  const [edit, setEdit] = useState<{ original: string; value: string } | null>(
    null
  )
  const contact = active ? edit : null
  const conflicts: (keyof SupportSettings)[] = [...chat.conflicts]
  if (contact && contact.original !== saved && contact.value !== saved) {
    conflicts.push('support_contact')
  }

  const expected: Partial<SupportSettings> | undefined = contact
    ? { ...chat.expected, support_contact: contact.original }
    : chat.expected
  return {
    ...chat,
    contact: contact?.value ?? saved,
    dirty: chat.dirty || !!contact,
    invalid: chat.invalid || conflicts.length > 0,
    conflicts,
    patch: contact
      ? { ...chat.patch, support_contact: contact.value }
      : chat.patch,
    expected,
    onContactChange: (value: string) => {
      const original = contact?.original ?? saved
      setEdit(
        value === original || value === saved ? null : { original, value }
      )
    },
    keepChanges: () => {
      chat.keepChanges()
      if (contact) {
        setEdit(
          contact.value === saved
            ? null
            : { original: saved, value: contact.value }
        )
      }
    },
    reset: () => {
      chat.reset()
      setEdit(null)
    },
  }
}
