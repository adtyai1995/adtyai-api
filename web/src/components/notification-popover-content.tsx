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
import { useQuery } from '@tanstack/react-query'
import type { TFunction } from 'i18next'
import { Bell, Megaphone } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SevereTodoList } from '@/components/notifications/todo-item-card'
import { RichContent } from '@/components/rich-content'
import { Button } from '@/components/ui/button'
import { PopoverHeader, PopoverTitle } from '@/components/ui/popover'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Separator } from '@/components/ui/separator'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useStatus } from '@/hooks/use-status'
import { toIntlLocale } from '@/i18n/languages'
import { getAnnouncementDetail } from '@/lib/api'
import { getAnnouncementColorClass } from '@/lib/colors'
import { resolveLocalizedAnnouncement } from '@/lib/dashboard-text'
import { formatTimestampRelative } from '@/lib/format'
import {
  formatNotificationRecipients,
  notificationKindLabels,
  type NotificationKind,
} from '@/lib/notification-format'
import {
  isHtmlNotificationContent,
  sanitizeNotificationHtml,
} from '@/lib/notification-rich-text'
import { ROLE } from '@/lib/roles'
import { subsiteDocument } from '@/lib/subsite-document'
import { formatDateTimeObject } from '@/lib/time'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

export interface AnnouncementItem {
  ticket_path?: string
  id?: number | string
  type?: string
  content?: string
  content_en?: string
  content_format?: string
  english?: string
  source?: string
  translation_status?: string
  translation_notice?: string
  human_edited?: boolean
  machine_translated?: boolean
  extra?: string
  publishDate?: string | Date
  title?: string
  title_en?: string
  title_translation_status?: string
  publisher_name?: string
  kind?: NotificationKind
  audience?: string
  target_audiences?: string[]
  target_site_ids?: number[]
  target_site_names?: string[]
  target_site_name?: string
  target_team_id?: number
  target_user_id?: number
  business?: string
  read_key?: string
}

export interface NotificationPopoverBodyProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  activeTab: 'notice' | 'announcements'
  onTabChange: (tab: 'notice' | 'announcements') => void
  notice: string
  announcements: AnnouncementItem[]
  loading: boolean
  error?: unknown
  onRetry?: () => void
  hasMore?: boolean
  loadingMore?: boolean
  onLoadMore?: () => void
  onHideAnnouncement?: (readKey: string) => void
  hidingAnnouncement?: string
}

function formatPublishRelativeTime(
  publishDate: Date,
  locale: string | undefined
): string {
  if (Number.isNaN(publishDate.getTime())) return ''
  const diffMs = Date.now() - publishDate.getTime()
  if (diffMs < 0) return formatDateTimeObject(publishDate)
  return formatTimestampRelative(
    Math.floor(publishDate.getTime() / 1000),
    'seconds',
    locale
  )
}

function AnnouncementDot(props: { type?: string }) {
  return (
    <span
      className={cn(
        'mt-1.5 inline-block size-2 shrink-0 rounded-full',
        getAnnouncementColorClass(props.type)
      )}
    />
  )
}

function readStringField(value: unknown): string | undefined {
  return typeof value === 'string' ? value : undefined
}

function readBooleanField(value: unknown): boolean | undefined {
  return typeof value === 'boolean' ? value : undefined
}

function readIdField(value: unknown): string | number | undefined {
  if (typeof value === 'string' || typeof value === 'number') {
    return value
  }
  return undefined
}

function NotificationHtmlBlock(props: { sanitizedHtml: string }) {
  return (
    <div
      className='prose prose-neutral dark:prose-invert max-w-none'
      // eslint-disable-next-line react/no-danger -- pre-sanitized by sanitizeNotificationHtml
      dangerouslySetInnerHTML={{ __html: props.sanitizedHtml }}
    />
  )
}

function AnnouncementDetailButton(props: { readKey: string }) {
  const { t, i18n } = useTranslation()
  const userId = useAuthStore((s) => s.auth.user?.id ?? 0)
  const currentLanguage = i18n.resolvedLanguage || i18n.language
  const [open, setOpen] = useState(false)
  const detail = useQuery({
    queryKey: ['adty-announcement', userId, props.readKey],
    queryFn: () => getAnnouncementDetail(props.readKey),
    enabled: open,
  })
  const detailData = detail.data
  const detailLocalizedInput = detailData
    ? {
        id: readIdField(detailData.id),
        title: readStringField(detailData.title),
        title_en: readStringField(detailData.title_en),
        title_translation_status: readStringField(
          detailData.title_translation_status
        ),
        content: readStringField(detailData.content),
        content_en: readStringField(detailData.content_en),
        english: readStringField(detailData.english),
        source: readStringField(detailData.source),
        translation_status: readStringField(detailData.translation_status),
        translation_notice: readStringField(detailData.translation_notice),
        content_format: readStringField(detailData.content_format),
        human_edited: readBooleanField(detailData.human_edited),
        machine_translated: readBooleanField(detailData.machine_translated),
      }
    : null
  const {
    title: resolvedDetailTitle,
    content,
    translationNotReady,
    machineTranslated,
  } = resolveLocalizedAnnouncement(detailLocalizedInput, currentLanguage)
  const detailTitle = resolvedDetailTitle || t('Details')
  const detailFormat =
    typeof detailData?.content_format === 'string'
      ? detailData.content_format
      : undefined
  const detailMode = isHtmlNotificationContent(content, detailFormat)
    ? 'html'
    : 'markdown'
  const safeContent =
    detailMode === 'html' ? sanitizeNotificationHtml(content) : content

  return (
    <>
      <Button
        type='button'
        size='sm'
        variant='outline'
        onClick={() => setOpen(true)}
      >
        {t('Details')}
      </Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title={detailTitle}
        contentHeight='auto'
      >
        {detail.isPending && <p className='text-sm'>{t('Loading...')}</p>}
        {detail.isError && <ErrorState onRetry={() => void detail.refetch()} />}
        {detail.isSuccess && (
          <div className='space-y-2'>
            {safeContent &&
              (detailMode === 'html' ? (
                <NotificationHtmlBlock sanitizedHtml={safeContent} />
              ) : (
                <RichContent mode='markdown' breaks content={safeContent} />
              ))}
            {translationNotReady && (
              <p className='text-muted-foreground text-xs'>
                {t('English is not ready')}
              </p>
            )}
            {machineTranslated && (
              <p className='text-muted-foreground/80 text-xs'>
                {t(
                  'AI machine translation for reference only; the Chinese original prevails.'
                )}
              </p>
            )}
          </div>
        )}
      </Dialog>
    </>
  )
}

function getAnnouncementRenderKey(announcement: AnnouncementItem): string {
  if (announcement.id !== undefined && announcement.id !== null) {
    return `id:${announcement.id}`
  }

  return JSON.stringify({
    content: announcement.content ?? '',
    extra: announcement.extra ?? '',
    publishDate: announcement.publishDate ?? '',
    type: announcement.type ?? '',
  })
}

function NoticeContent(props: {
  notice: string
  loading: boolean
  plainText?: boolean
  t: TFunction
}) {
  if (props.loading) {
    return (
      <EmptyState
        icon={Bell}
        className='min-h-48 p-4'
        title={props.t('Loading...')}
        description={props.t('Latest platform updates and notices')}
      />
    )
  }

  if (!props.notice) {
    return (
      <EmptyState
        icon={Bell}
        className='min-h-48 p-4'
        title={props.t('No announcements at this time')}
      />
    )
  }

  return (
    <ScrollArea className='h-[min(52vh,28rem)] pr-3'>
      {props.plainText ? (
        <div className='text-sm leading-relaxed break-words whitespace-pre-wrap'>
          {props.notice}
        </div>
      ) : (
        <RichContent breaks content={props.notice} />
      )}
    </ScrollArea>
  )
}

function AnnouncementsContent(props: {
  announcements: AnnouncementItem[]
  loading: boolean
  t: TFunction
  language?: string
  locale?: string
  onHide?: (readKey: string) => void
  hiding?: string
  recipientReaderMode: 'admin' | 'customer'
}) {
  if (props.loading) {
    return (
      <EmptyState
        icon={Megaphone}
        className='min-h-48 p-4'
        title={props.t('Loading...')}
        description={props.t('Latest platform updates and notices')}
      />
    )
  }

  if (props.announcements.length === 0) {
    return (
      <EmptyState
        icon={Megaphone}
        className='min-h-48 p-4'
        title={props.t('No system announcements')}
      />
    )
  }

  return (
    <ScrollArea className='h-[min(52vh,28rem)] pr-3'>
      <div className='flex flex-col'>
        {props.announcements.map((item, idx) => {
          const announcementKey = getAnnouncementRenderKey(item)
          const publishDate = item.publishDate
            ? new Date(item.publishDate)
            : null
          const relativeTime = publishDate
            ? formatPublishRelativeTime(publishDate, props.locale)
            : ''
          const absoluteTime = publishDate
            ? formatDateTimeObject(publishDate)
            : ''

          const {
            title: displayTitle,
            content: displayContent,
            extra: displayExtra,
            translationNotReady,
            machineTranslated,
          } = resolveLocalizedAnnouncement(item, props.language)
          const contentMode = isHtmlNotificationContent(
            displayContent,
            item.content_format
          )
            ? 'html'
            : 'markdown'
          const safeDisplayContent =
            contentMode === 'html'
              ? sanitizeNotificationHtml(displayContent)
              : displayContent
          const recipientSummary = formatNotificationRecipients(item, props.t, {
            readerMode: props.recipientReaderMode,
          })

          return (
            <div key={announcementKey}>
              <div className='py-3'>
                <div className='flex items-start gap-3'>
                  <AnnouncementDot type={item.type} />
                  <div className='flex min-w-0 flex-1 flex-col gap-2'>
                    {displayTitle && (
                      <div className='text-sm font-semibold break-words'>
                        {displayTitle}
                      </div>
                    )}
                    {item.kind && recipientSummary && (
                      <div className='text-muted-foreground text-xs break-words'>
                        {props.t(notificationKindLabels[item.kind])} ·{' '}
                        {props.t('Publisher')}: {item.publisher_name} ·{' '}
                        {props.t('Recipients')}: {recipientSummary}
                      </div>
                    )}
                    {safeDisplayContent && (
                      <div className='text-sm'>
                        {contentMode === 'html' ? (
                          <NotificationHtmlBlock
                            sanitizedHtml={safeDisplayContent}
                          />
                        ) : (
                          <RichContent
                            mode='markdown'
                            breaks
                            content={safeDisplayContent}
                          />
                        )}
                      </div>
                    )}
                    {translationNotReady && (
                      <p className='text-muted-foreground text-xs'>
                        {props.t('English is not ready')}
                      </p>
                    )}
                    {machineTranslated && (
                      <p className='text-muted-foreground/80 text-xs'>
                        {props.t(
                          'AI machine translation for reference only; the Chinese original prevails.'
                        )}
                      </p>
                    )}

                    {item.ticket_path &&
                      /^\/(profile|support|admin-tickets|site-admin\/tickets|site-owner\/tickets|site-staff)#case-\d+(?:-team)?$/.test(
                        item.ticket_path
                      ) && (
                        <a
                          href={item.ticket_path}
                          onClick={(event) => {
                            const { pathname, hash } = event.currentTarget
                            if (
                              pathname === location.pathname &&
                              hash === location.hash
                            ) {
                              window.dispatchEvent(
                                new HashChangeEvent('hashchange')
                              )
                            }
                          }}
                          className='text-primary text-sm underline'
                        >
                          {props.t('Open ticket')}
                        </a>
                      )}
                    {displayExtra ? (
                      <div className='text-muted-foreground text-xs'>
                        <RichContent breaks content={displayExtra} />
                      </div>
                    ) : null}
                    {item.business && (
                      <div className='text-muted-foreground text-xs break-words'>
                        {props.t('Related business')}: {item.business}
                      </div>
                    )}

                    {item.read_key && (
                      <div className='flex flex-wrap gap-2'>
                        <AnnouncementDetailButton readKey={item.read_key} />
                        {props.onHide && (
                          <Button
                            type='button'
                            size='sm'
                            variant='ghost'
                            disabled={props.hiding === item.read_key}
                            onClick={() =>
                              props.onHide?.(String(item.read_key))
                            }
                          >
                            {props.t('Hide')}
                          </Button>
                        )}
                      </div>
                    )}
                    {absoluteTime ? (
                      <div className='text-muted-foreground text-xs'>
                        {relativeTime ? `${relativeTime} • ` : null}
                        {absoluteTime}
                      </div>
                    ) : null}
                  </div>
                </div>
              </div>
              {idx < props.announcements.length - 1 ? <Separator /> : null}
            </div>
          )
        })}
      </div>
    </ScrollArea>
  )
}

export default function NotificationPopoverBody(
  props: NotificationPopoverBodyProps
) {
  const { t, i18n } = useTranslation()
  const { status } = useStatus()
  const plainTextNotice = Boolean(
    subsiteDocument() || !status || status.adty_site
  )
  const user = useAuthStore((state) => state.auth.user)
  const staffSiteId = user?.staff_site_id ?? 0
  const isAdminReader = Boolean(
    user &&
    (user.role >= ROLE.ADMIN ||
      user.adty_site_owner === true ||
      staffSiteId > 0)
  )
  const recipientReaderMode: 'admin' | 'customer' = isAdminReader
    ? 'admin'
    : 'customer'
  const currentLanguage = i18n.resolvedLanguage || i18n.language
  const locale = toIntlLocale(currentLanguage)

  return (
    <>
      <PopoverHeader className='gap-1 px-1'>
        <PopoverTitle>{t('System Announcements')}</PopoverTitle>
        <p className='text-muted-foreground text-xs'>
          {t('Latest platform updates and notices')}
        </p>
      </PopoverHeader>
      {props.open && props.onHideAnnouncement && staffSiteId <= 0 ? (
        <SevereTodoList />
      ) : null}

      {props.error ? (
        <ErrorState onRetry={props.onRetry} className='min-h-48' />
      ) : (
        <Tabs
          value={props.activeTab}
          onValueChange={props.onTabChange as (value: string) => void}
        >
          <TabsList className='grid w-full grid-cols-2'>
            <TabsTrigger value='notice' className='gap-1.5'>
              <Bell className='size-3.5' />
              {t('Notice')}
            </TabsTrigger>
            <TabsTrigger value='announcements' className='gap-1.5'>
              <Megaphone className='size-3.5' />
              {t('Timeline')}
            </TabsTrigger>
          </TabsList>

          <TabsContent value='notice' className='mt-2'>
            <NoticeContent
              notice={props.notice}
              loading={props.loading}
              plainText={plainTextNotice}
              t={t}
            />
          </TabsContent>

          <TabsContent value='announcements' className='mt-2'>
            <AnnouncementsContent
              announcements={props.announcements}
              loading={props.loading}
              t={t}
              language={currentLanguage}
              locale={locale}
              onHide={props.onHideAnnouncement}
              hiding={props.hidingAnnouncement}
              recipientReaderMode={recipientReaderMode}
            />
            {props.hasMore && (
              <Button
                className='mt-2 w-full'
                size='sm'
                variant='outline'
                disabled={props.loadingMore}
                onClick={props.onLoadMore}
              >
                {t(props.loadingMore ? 'Loading...' : 'Load more')}
              </Button>
            )}
          </TabsContent>
        </Tabs>
      )}

      <div className='flex justify-end'>
        <Button size='sm' onClick={() => props.onOpenChange(false)}>
          {t('Close')}
        </Button>
      </div>
    </>
  )
}
