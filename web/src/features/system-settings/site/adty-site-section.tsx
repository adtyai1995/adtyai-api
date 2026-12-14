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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  chatSnapshot,
  normalizeChatForSave,
} from '@/components/settings/live-chat'
import { LiveChatFields } from '@/components/settings/live-chat-fields'
import { SettingsSection } from '@/components/settings/settings-section'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { useBrandChat } from '@/features/reseller/shared/use-brand-chat'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { getServerErrorStatus } from '@/lib/server-error-message'
import type { ChatSettings } from '@/lib/site-types'

import { SettingsPageFormActions } from '../components/settings-page-context'
import { getOptionValue, useSystemOptions } from '../hooks/use-system-options'
import { useBatchUpdateOptions } from '../hooks/use-update-option'
import type { UpdateOptionRequest } from '../types'
import {
  ADTY_CHAT_OPTION,
  ADTY_SITE_OPTION_DEFAULTS,
  toAdtySiteDefaults,
  type AdtySiteDefaults,
} from './adty-site-defaults'
import { SiteChatConflict } from './site-chat-conflict'

type TextField = Exclude<
  keyof AdtySiteDefaults,
  keyof ChatSettings | 'chatVersion'
>

const WALLET_NOTICE_MAX_LENGTH = 2000

const TEXT_FIELDS: Array<{
  field: TextField
  kind: 'url' | 'email' | 'text' | 'textarea'
  fullWidth?: boolean
}> = [
  { field: 'api_base_url', kind: 'url' },
  { field: 'support_email', kind: 'email' },
  { field: 'telegram_url', kind: 'url' },
  { field: 'support_hours', kind: 'text' },
  { field: 'voucher_purchase_url', kind: 'url', fullWidth: true },
  { field: 'wallet_notice', kind: 'textarea', fullWidth: true },
]

function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:'
  } catch {
    return false
  }
}

/** Public site settings (adty task 8.3): API address, support contacts, live chat, wallet notice, voucher link. */
export function AdtySiteSection(props: { defaultValues: AdtySiteDefaults }) {
  const { t } = useTranslation()
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const { refetch } = useSystemOptions()
  const savedRef = useRef(props.defaultValues)
  const [saved, setSaved] = useState(props.defaultValues)
  const [drafts, setDrafts] = useState(props.defaultValues)
  const [showErrors, setShowErrors] = useState(false)

  const chat = useBrandChat(saved)
  const [draftVersion, setDraftVersion] = useState(saved.chatVersion)
  const [refresh, setRefresh] = useState<'loading' | 'failed' | 'ready'>()
  const conflict =
    chat.dirty &&
    (refresh !== undefined ||
      draftVersion !== saved.chatVersion ||
      chat.conflicts.length > 0)
  const chatBlocked = conflict || chat.invalid

  // Text fields refresh independently. Chat is one versioned document.
  const savedKey = JSON.stringify(props.defaultValues)
  useEffect(() => {
    const next: AdtySiteDefaults = JSON.parse(savedKey)
    const prevSaved = savedRef.current
    savedRef.current = next
    setSaved(next)
    setDrafts((current) => {
      const updated = { ...current }
      for (const item of TEXT_FIELDS) {
        if (current[item.field].trim() === prevSaved[item.field].trim()) {
          updated[item.field] = next[item.field]
        }
      }
      return updated
    })
    setShowErrors(false)
  }, [savedKey])

  const labels: Record<TextField, string> = {
    api_base_url: t('API base URL'),
    support_email: t('Support email'),
    telegram_url: t('Telegram link'),
    support_hours: t('Support hours'),
    voucher_purchase_url: t('Voucher Purchase Link'),
    wallet_notice: t('Wallet Notice'),
  }
  const hints: Partial<Record<TextField, string>> = {
    api_base_url: t(
      'Dedicated API calling URL without /v1. Must use a different hostname from the main website domain (website domain rejects model API calls; API domain serves both model APIs and the web console).'
    ),
    support_hours: t(
      'Published in public site metadata for support hours (e.g. 09:00–22:00 UTC+8).'
    ),
    voucher_purchase_url: t(
      'External link where users can buy recharge vouchers (must start with http:// or https://).'
    ),
    wallet_notice: t(
      'Notice displayed on the user Wallet page (up to 2000 characters).'
    ),
  }

  const textUpdates: UpdateOptionRequest[] = []
  const errors: Partial<Record<TextField, string>> = {}
  for (const item of TEXT_FIELDS) {
    const value = drafts[item.field].trim()
    if (value === saved[item.field].trim()) continue
    textUpdates.push({ key: `adty_site_setting.${item.field}`, value })
    if (value === '') continue
    if (item.kind === 'url' && !isHttpUrl(value)) {
      errors[item.field] = t(
        'Enter a full URL starting with http:// or https://'
      )
    }
    if (item.kind === 'email' && !/^[^\s@]+@[^\s@]+$/.test(value)) {
      errors[item.field] = t('Enter a valid email address')
    }
    if (
      item.field === 'wallet_notice' &&
      [...value].length > WALLET_NOTICE_MAX_LENGTH
    ) {
      errors[item.field] = t('Must be 2000 characters or fewer')
    }
  }

  const isDirty = chat.dirty || textUpdates.length > 0
  useDraftNavigation(isDirty)

  async function refreshChat() {
    setRefresh('loading')
    const result = await refetch()
    if (!result.isSuccess) {
      setRefresh('failed')
      return
    }
    const latest = toAdtySiteDefaults(
      getOptionValue(result.data.data, ADTY_SITE_OPTION_DEFAULTS)
    )
    savedRef.current = {
      ...savedRef.current,
      ...chatSnapshot(latest),
      chatVersion: latest.chatVersion,
    }
    setSaved(savedRef.current)
    setRefresh('ready')
  }

  const save = async () => {
    if (isPending || chatBlocked) return
    if (Object.keys(errors).length > 0) {
      setShowErrors(true)
      return
    }
    const entries = [...textUpdates]
    const submittedChat = normalizeChatForSave(chat.value)
    if (chat.dirty) {
      entries.push({
        key: ADTY_CHAT_OPTION,
        value: JSON.stringify(submittedChat),
        expected_version: draftVersion,
      })
    }
    const result = await updateBatch(entries, {
      onItemSaved: (entry, response) => {
        if (entry.key === ADTY_CHAT_OPTION) {
          savedRef.current = {
            ...savedRef.current,
            ...submittedChat,
            chatVersion: response.version ?? '',
          }
          chat.reset()
        } else {
          const field = entry.key.replace('adty_site_setting.', '') as TextField
          savedRef.current = {
            ...savedRef.current,
            [field]: String(entry.value),
          }
        }
        setSaved(savedRef.current)
      },
    })
    if (
      result.failedKey === ADTY_CHAT_OPTION &&
      getServerErrorStatus(result.error) === 409
    ) {
      await refreshChat()
    }
  }

  return (
    <SettingsSection title={t('ADTY AI Site')}>
      <SettingsPageFormActions
        onSave={save}
        isSaving={isPending}
        isSaveDisabled={!isDirty || chatBlocked}
      />
      <div className='grid max-w-3xl gap-5 sm:grid-cols-2'>
        {TEXT_FIELDS.map((item) => {
          const error = showErrors ? errors[item.field] : undefined
          return (
            <div
              key={item.field}
              className={
                item.fullWidth ? 'space-y-2 sm:col-span-2' : 'space-y-2'
              }
            >
              <Label htmlFor={`adty-site-${item.field}`}>
                {labels[item.field]}
              </Label>
              {item.kind === 'textarea' ? (
                <Textarea
                  id={`adty-site-${item.field}`}
                  rows={4}
                  maxLength={WALLET_NOTICE_MAX_LENGTH}
                  value={drafts[item.field]}
                  aria-invalid={Boolean(error)}
                  onChange={(event) =>
                    setDrafts((prev) => ({
                      ...prev,
                      [item.field]: event.target.value,
                    }))
                  }
                />
              ) : (
                <Input
                  id={`adty-site-${item.field}`}
                  type={item.kind === 'text' ? 'text' : item.kind}
                  placeholder={
                    item.field === 'voucher_purchase_url'
                      ? 'https://example.com/vouchers'
                      : undefined
                  }
                  value={drafts[item.field]}
                  aria-invalid={Boolean(error)}
                  onChange={(event) =>
                    setDrafts((prev) => ({
                      ...prev,
                      [item.field]: event.target.value,
                    }))
                  }
                />
              )}
              {error && <p className='text-destructive text-xs'>{error}</p>}
              {!error && hints[item.field] && (
                <p className='text-dim text-[12.5px]'>{hints[item.field]}</p>
              )}
              {item.field === 'wallet_notice' && (
                <p className='text-muted-foreground text-xs'>
                  {t('{{count}} / {{max}} characters', {
                    count: [...drafts.wallet_notice].length,
                    max: WALLET_NOTICE_MAX_LENGTH,
                  })}
                </p>
              )}
            </div>
          )
        })}
        <div className='border-t pt-5 sm:col-span-2'>
          <LiveChatFields
            value={chat.value}
            validation={chat.validation}
            disabled={isPending || refresh === 'loading'}
            onChange={(patch) => {
              if (!chat.dirty) {
                setDraftVersion(saved.chatVersion)
                setRefresh(undefined)
              }
              chat.onChange(patch)
            }}
          />
          {conflict && !isPending && (
            <SiteChatConflict
              server={saved}
              fields={chat.conflicts}
              refresh={refresh}
              onRetry={refreshChat}
              onUseServer={chat.reset}
              onKeepChanges={() => {
                setDraftVersion(saved.chatVersion)
                setRefresh(undefined)
                chat.keepChanges()
              }}
            />
          )}
        </div>
      </div>
    </SettingsSection>
  )
}
