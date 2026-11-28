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
import { ExternalLink } from 'lucide-react'
import { type ReactNode, useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  isSafeExternalImageLink,
  toSafeImagePreviewUrl,
} from '@/lib/safe-image-url'
import { cn } from '@/lib/utils'

export interface ImagePreviewDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  src: string | null | undefined
  title?: ReactNode
  description?: ReactNode
  alt?: string
  showFooter?: boolean
  size?: 'compact' | 'wide'
}

export function ImagePreviewDialog(props: ImagePreviewDialogProps) {
  const { t } = useTranslation()
  const safeSrc = toSafeImagePreviewUrl(props.src)
  const isOpen = props.open && safeSrc !== null
  const { open, onOpenChange } = props

  useEffect(() => {
    if (open && safeSrc === null) {
      onOpenChange(false)
    }
  }, [open, safeSrc, onOpenChange])
  const isWide = props.size === 'wide'
  const showFooter = props.showFooter ?? true
  const canOpenExternally = safeSrc !== null && isSafeExternalImageLink(safeSrc)
  const altText =
    props.alt ?? (typeof props.title === 'string' ? props.title : '')

  return (
    <Dialog open={isOpen} onOpenChange={props.onOpenChange}>
      <DialogContent
        showCloseButton={!showFooter}
        className={cn(
          isWide
            ? 'max-h-[90vh] w-[min(92vw,72rem)] max-w-[min(92vw,72rem)] p-4 sm:max-w-[min(92vw,72rem)]'
            : 'sm:max-w-md'
        )}
      >
        <DialogHeader>
          <DialogTitle className={cn(isWide && 'pr-8 break-all')}>
            {props.title ?? ''}
          </DialogTitle>
          {props.description ? (
            <DialogDescription>{props.description}</DialogDescription>
          ) : null}
        </DialogHeader>
        {safeSrc ? (
          <div
            className={cn(
              isWide
                ? 'flex max-h-[78vh] items-center justify-center overflow-auto'
                : 'flex flex-col items-center gap-3'
            )}
          >
            <img
              src={safeSrc}
              alt={altText}
              className={cn(
                isWide
                  ? 'max-h-[75vh] max-w-full rounded object-contain'
                  : 'max-h-[70vh] w-full max-w-sm rounded-lg border object-contain'
              )}
            />
          </div>
        ) : null}
        {showFooter && safeSrc ? (
          <DialogFooter className='flex w-full items-center justify-between gap-2 sm:justify-between'>
            {canOpenExternally ? (
              <a
                href={safeSrc}
                target='_blank'
                rel='noopener noreferrer'
                className='text-primary inline-flex items-center gap-1 text-sm underline'
              >
                <ExternalLink className='size-3.5' aria-hidden='true' />
                {t('Open in new tab')}
              </a>
            ) : (
              <span />
            )}
            <Button
              type='button'
              variant='outline'
              onClick={() => props.onOpenChange(false)}
            >
              {t('Close')}
            </Button>
          </DialogFooter>
        ) : null}
      </DialogContent>
    </Dialog>
  )
}
