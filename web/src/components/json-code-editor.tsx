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
import { AlertCircle, Braces, CheckCircle2, Code2 } from 'lucide-react'
import {
  useCallback,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type KeyboardEvent,
} from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import {
  applyJsonKeyEdit,
  formatJsonDraft,
  getCursorLocation,
  getJsonValidationState,
  type CursorLocation,
} from '@/components/json-code-editor/json-code-editor-utils'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

export type JsonCodeEditorProps = Omit<
  ComponentProps<'div'>,
  'name' | 'onBlur' | 'onChange'
> & {
  value: string
  onChange: (value: string) => void
  name?: string
  onBlur?: () => void
  textareaRef?: (element: HTMLTextAreaElement | null) => void
  disabled?: boolean
  heightClassName?: string
  placeholder?: string
  ariaLabel?: string
  'data-form-root'?: string
}

export function JsonCodeEditor({
  value,
  onChange,
  name,
  onBlur,
  textareaRef,
  disabled,
  heightClassName = 'h-56 min-h-56 max-h-56',
  placeholder,
  ariaLabel,
  className,
  id,
  'aria-describedby': ariaDescribedBy,
  'aria-invalid': ariaInvalid,
  'data-form-root': dataFormRoot,
  ...rootProps
}: JsonCodeEditorProps) {
  const { t } = useTranslation()
  const innerTextareaRef = useRef<HTMLTextAreaElement | null>(null)
  const gutterRef = useRef<HTMLPreElement | null>(null)
  const [cursorLocation, setCursorLocation] = useState<CursorLocation>({
    line: 1,
    column: 1,
  })
  const jsonStatus = useMemo(() => getJsonValidationState(value), [value])
  const lineNumbersText = useMemo(() => {
    const count = Math.max(1, value.split('\n').length)
    return Array.from({ length: count }, (_, idx) => String(idx + 1)).join('\n')
  }, [value])

  const bindTextareaRef = useCallback(
    (element: HTMLTextAreaElement | null) => {
      innerTextareaRef.current = element
      textareaRef?.(element)
    },
    [textareaRef]
  )

  const syncCursor = useCallback(() => {
    const el = innerTextareaRef.current
    if (!el) return
    setCursorLocation(getCursorLocation(el.value, el.selectionStart))
  }, [])

  const syncScroll = useCallback(() => {
    const el = innerTextareaRef.current
    const gutter = gutterRef.current
    if (!el || !gutter) return
    gutter.scrollTop = el.scrollTop
  }, [])

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (disabled || event.ctrlKey || event.metaKey || event.altKey) return
    const el = event.currentTarget
    const next = applyJsonKeyEdit(
      el.value,
      el.selectionStart,
      el.selectionEnd,
      event.key
    )
    if (!next) return
    event.preventDefault()
    onChange(next.value)
    window.requestAnimationFrame(() => {
      if (!innerTextareaRef.current) return
      innerTextareaRef.current.setSelectionRange(
        next.selectionStart,
        next.selectionEnd
      )
      setCursorLocation(getCursorLocation(next.value, next.selectionStart))
    })
  }

  const formatJson = () => {
    const result = formatJsonDraft(value)
    if (result.didFormat) {
      onChange(result.value)
    }
  }

  const statusMessage = t(jsonStatus.messageKey)
  const cursorText = `${cursorLocation.line}:${cursorLocation.column}`
  const resolvedAriaInvalid = ariaInvalid ?? !jsonStatus.isValid

  return (
    <div
      className={cn(
        'border-input bg-background focus-within:border-ring focus-within:ring-ring/50 overflow-hidden rounded-lg border transition-colors focus-within:ring-3',
        className
      )}
      data-form-root={dataFormRoot}
      {...rootProps}
    >
      <div className='bg-muted/30 flex h-8 items-center justify-between border-b px-2'>
        <div className='text-muted-foreground flex min-w-0 items-center gap-1.5 text-xs font-medium'>
          <Braces className='h-3.5 w-3.5' aria-hidden='true' />
          <span>{t('JSON')}</span>
          <span className='text-muted-foreground/70 font-mono'>
            {cursorText}
          </span>
        </div>
        <div className='flex items-center gap-2'>
          <span
            className={cn(
              'flex items-center gap-1 text-xs',
              jsonStatus.isValid ? 'text-emerald-600' : 'text-destructive'
            )}
          >
            {jsonStatus.isValid ? (
              <CheckCircle2 className='h-3.5 w-3.5' aria-hidden='true' />
            ) : (
              <AlertCircle className='h-3.5 w-3.5' aria-hidden='true' />
            )}
            {statusMessage}
          </span>
          <CopyButton
            value={value}
            variant='ghost'
            size='sm'
            notify
            className='h-6 px-2 text-xs'
            iconClassName='mr-1 h-3.5 w-3.5'
            disabled={disabled || !value}
            aria-label={t('Copy')}
          >
            {t('Copy')}
          </CopyButton>
          <Button
            type='button'
            variant='ghost'
            size='sm'
            className='h-6 px-2 text-xs'
            onClick={formatJson}
            disabled={disabled || !jsonStatus.isValid || !value.trim()}
          >
            <Code2 className='mr-1 h-3.5 w-3.5' aria-hidden='true' />
            {t('Format JSON')}
          </Button>
        </div>
      </div>
      <div
        className={cn(
          'bg-background relative flex overflow-hidden',
          'has-[textarea:disabled]:bg-input/30 has-[textarea:disabled]:opacity-70',
          heightClassName
        )}
      >
        <pre
          ref={gutterRef}
          aria-hidden='true'
          className='json-code-editor-lines text-muted-foreground/60 border-border/60 bg-muted/20 m-0 min-w-10 shrink-0 overflow-hidden border-r px-2 py-2 text-right font-mono text-xs leading-5 select-none'
        >
          {lineNumbersText}
        </pre>
        <textarea
          ref={bindTextareaRef}
          id={id}
          name={name}
          value={value}
          disabled={disabled}
          placeholder={placeholder}
          aria-label={ariaLabel}
          aria-invalid={resolvedAriaInvalid || undefined}
          aria-describedby={ariaDescribedBy}
          data-form-root={dataFormRoot}
          spellCheck={false}
          autoCapitalize='off'
          autoCorrect='off'
          onChange={(event) => {
            onChange(event.target.value)
            setCursorLocation(
              getCursorLocation(event.target.value, event.target.selectionStart)
            )
          }}
          onKeyDown={handleKeyDown}
          onClick={syncCursor}
          onKeyUp={syncCursor}
          onSelect={syncCursor}
          onScroll={syncScroll}
          onBlur={onBlur}
          className='json-code-editor-textarea text-foreground h-full min-w-0 flex-1 resize-none border-0 bg-transparent px-3 py-2 font-mono text-xs leading-5 outline-none'
        />
      </div>
    </div>
  )
}
