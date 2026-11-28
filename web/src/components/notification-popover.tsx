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
import { Bell } from 'lucide-react'
import { lazy, Suspense } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { Skeleton } from '@/components/ui/skeleton'
import { cn } from '@/lib/utils'

import type {
  AnnouncementItem,
  NotificationPopoverBodyProps,
} from './notification-popover-content'

const LazyNotificationPopoverBody = lazy(
  () => import('./notification-popover-content')
)

export interface NotificationPopoverProps extends NotificationPopoverBodyProps {
  unreadCount: number
  className?: string
}

export type { AnnouncementItem }

/**
 * Lightweight bell trigger shell; heavy inbox rendering (DOMPurify, Day.js, Markdown)
 * is lazily loaded only when the user actually opens the popover.
 */
export function NotificationPopover(props: NotificationPopoverProps) {
  const { t } = useTranslation()

  const handleOpenChange = (nextOpen: boolean) => {
    if (nextOpen) {
      void import('@/i18n/config')
        .then((module) => module.loadConsoleLanguagePack())
        .catch(() => {})
    }
    props.onOpenChange(nextOpen)
  }

  return (
    <Popover open={props.open} onOpenChange={handleOpenChange}>
      <PopoverTrigger
        render={
          <Button
            type='button'
            variant='ghost'
            size='icon'
            className={cn('relative size-9', props.className)}
            aria-label={t('Notifications')}
          />
        }
      >
        <Bell className='size-[1.2rem]' aria-hidden='true' />
        {props.unreadCount > 0 ? (
          <Badge
            variant='destructive'
            className='absolute -top-1 -right-1 flex h-5 min-w-5 items-center justify-center px-1 text-[10px] font-semibold tabular-nums'
          >
            {props.unreadCount > 99 ? '99+' : props.unreadCount}
          </Badge>
        ) : null}
      </PopoverTrigger>

      {props.open ? (
        <PopoverContent
          align='end'
          sideOffset={8}
          className='w-[min(26rem,calc(100vw-1rem))] gap-3 p-3'
        >
          <Suspense
            fallback={
              <div className='space-y-3 py-4'>
                <Skeleton className='h-5 w-40' />
                <Skeleton className='h-32 w-full' />
              </div>
            }
          >
            <LazyNotificationPopoverBody
              open={props.open}
              onOpenChange={props.onOpenChange}
              activeTab={props.activeTab}
              onTabChange={props.onTabChange}
              notice={props.notice}
              announcements={props.announcements}
              loading={props.loading}
              error={props.error}
              onRetry={props.onRetry}
              hasMore={props.hasMore}
              loadingMore={props.loadingMore}
              onLoadMore={props.onLoadMore}
              onHideAnnouncement={props.onHideAnnouncement}
              hidingAnnouncement={props.hidingAnnouncement}
            />
          </Suspense>
        </PopoverContent>
      ) : null}
    </Popover>
  )
}
