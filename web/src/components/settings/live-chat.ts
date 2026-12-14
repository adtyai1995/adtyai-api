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
import {
  isSalesmartlyProject,
  isTawkId,
  resolveChatProvider,
} from '@/lib/chat/config'
import type { ChatSettings } from '@/lib/site-types'

/** Keep the original provider (even an empty string) for optimistic concurrency. */
export function chatSnapshot(config: Partial<ChatSettings>): ChatSettings {
  return {
    chat_provider: config.chat_provider ?? '',
    salesmartly_project: config.salesmartly_project ?? '',
    tawk_property_id: config.tawk_property_id ?? '',
    tawk_widget_id: config.tawk_widget_id ?? '',
  }
}

export function chatDraft(config: Partial<ChatSettings>): ChatSettings {
  return {
    ...chatSnapshot(config),
    chat_provider: resolveChatProvider(config),
  }
}

/** Only the Tawk IDs are trimmed by the combined settings endpoint. */
export function normalizeChatForSave(chat: ChatSettings): ChatSettings {
  return {
    ...chat,
    tawk_property_id: chat.tawk_property_id.trim(),
    tawk_widget_id: chat.tawk_widget_id.trim(),
  }
}

export function validateChat(chat: ChatSettings) {
  const tawk = chat.chat_provider === 'tawk'
  const project = chat.salesmartly_project
  const { tawk_property_id: property, tawk_widget_id: widget } =
    normalizeChatForSave(chat)
  const invalidProject =
    (chat.chat_provider === 'salesmartly' || project !== '') &&
    !isSalesmartlyProject(project)
  const invalidProperty = (tawk || property !== '') && !isTawkId(property)
  const invalidWidget = (tawk || widget !== '') && !isTawkId(widget)
  return {
    invalidProject,
    invalidProperty,
    invalidWidget,
    invalid: invalidProject || invalidProperty || invalidWidget,
  }
}
