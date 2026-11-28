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
import { Check, Copy } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { cn } from '@/lib/utils'

interface CopyButtonProps {
  value: string
  children?: ReactNode
  className?: string
  iconClassName?: string
  variant?:
    | 'ghost'
    | 'outline'
    | 'default'
    | 'secondary'
    | 'destructive'
    | 'brand'
  size?: 'default' | 'sm' | 'lg' | 'icon' | 'icon-xs' | 'icon-sm'
  title?: string
  tooltip?: string
  successTooltip?: string
  notify?: boolean
  successMessage?: string
  errorMessage?: string
  disabled?: boolean
  onCopied?: () => void
  'aria-label'?: string
}

export function CopyButton(props: CopyButtonProps) {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({
    notify: props.notify ?? false,
    successMessage: props.successMessage,
    errorMessage: props.errorMessage,
  })
  const isCopied = copiedText === props.value
  const resolvedTooltip = props.tooltip ?? t('Copy to clipboard')
  const resolvedSuccessTooltip = props.successTooltip ?? t('Copied!')
  const resolvedAriaLabel = props['aria-label'] ?? resolvedTooltip
  const copiedAriaLabel = t('Copied')

  const handleClick = async () => {
    const ok = await copyToClipboard(props.value)
    if (ok) {
      props.onCopied?.()
    }
  }

  const button = (
    <Button
      type='button'
      variant={props.variant ?? 'ghost'}
      size={props.size ?? 'icon'}
      disabled={props.disabled}
      title={props.title}
      className={cn('shrink-0', props.className)}
      onClick={() => void handleClick()}
      aria-label={isCopied ? copiedAriaLabel : resolvedAriaLabel}
    >
      {isCopied ? (
        <Check
          className={cn('text-success', props.iconClassName)}
          aria-hidden='true'
        />
      ) : (
        <Copy className={cn(props.iconClassName)} aria-hidden='true' />
      )}
      {props.children}
    </Button>
  )

  if (props.tooltip || props.successTooltip) {
    return (
      <Tooltip>
        <TooltipTrigger render={button} />
        <TooltipContent>
          <p>{isCopied ? resolvedSuccessTooltip : resolvedTooltip}</p>
        </TooltipContent>
      </Tooltip>
    )
  }

  return button
}
