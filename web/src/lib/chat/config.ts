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
export function isTawkId(value: string): boolean {
  return /^[A-Za-z0-9_-]{1,64}$/.test(value)
}

export function isSalesmartlyProject(value: string): boolean {
  return value.length <= 96 && /^project_[0-9]+_[0-9]+_[0-9]+$/.test(value)
}

/** Only sites saved before provider selection can infer Tawk from their IDs. */
export function resolveChatProvider(config: {
  chat_provider?: string
  tawk_property_id?: string
  tawk_widget_id?: string
}): 'off' | 'tawk' | 'salesmartly' {
  const provider = config.chat_provider
  if (provider === 'salesmartly' || provider === 'tawk') return provider
  if (provider) return 'off'
  return isTawkId(config.tawk_property_id?.trim() ?? '') &&
    isTawkId(config.tawk_widget_id?.trim() ?? '')
    ? 'tawk'
    : 'off'
}

export function isChatOrigin(value: string): boolean {
  if (!value.startsWith('https://') || value === window.location.origin) {
    return false
  }
  try {
    return new URL(value).origin === value
  } catch {
    return false
  }
}
