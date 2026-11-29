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
import { AlertCircle, CheckCircle2, RotateCcw } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { JsonCodeEditor } from '@/components/json-code-editor'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import {
  ADVANCED_CUSTOM_TEMPLATE_OPTIONS,
  getAdvancedCustomIncomingPathLabel,
  getAdvancedCustomTemplateConfig,
  parseAdvancedCustomConfig,
  stringifyAdvancedCustomConfig,
  validateAdvancedCustomConfig,
} from '../../lib/advanced-custom'

type AdvancedCustomEditorDialogProps = {
  open: boolean
  value: string
  onOpenChange: (open: boolean) => void
  onSave: (value: string) => void
}

function formatInitialAdvancedCustom(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) {
    return stringifyAdvancedCustomConfig(
      getAdvancedCustomTemplateConfig(ADVANCED_CUSTOM_TEMPLATE_OPTIONS[0].value)
    )
  }
  const parsed = parseAdvancedCustomConfig(trimmed)
  if (parsed) {
    return stringifyAdvancedCustomConfig(parsed)
  }
  return raw
}

export function AdvancedCustomEditorDialog({
  open,
  value,
  onOpenChange,
  onSave,
}: AdvancedCustomEditorDialogProps) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState(() => formatInitialAdvancedCustom(value))
  const [templateKey, setTemplateKey] = useState(
    ADVANCED_CUSTOM_TEMPLATE_OPTIONS[0].value
  )

  useEffect(() => {
    if (open) {
      setDraft(formatInitialAdvancedCustom(value))
    }
  }, [open, value])

  const parsedState = useMemo(() => {
    const trimmed = draft.trim()
    if (!trimmed) {
      return {
        config: null,
        error: t('At least one route is required'),
        routes: [],
      }
    }
    const config = parseAdvancedCustomConfig(trimmed)
    if (!config) {
      return {
        config: null,
        error: t('Invalid JSON format'),
        routes: [],
      }
    }
    const validation = validateAdvancedCustomConfig(config)
    const routes = config.advanced_routes || []
    if (validation) {
      const prefix =
        validation.routeIndex !== undefined
          ? `#${validation.routeIndex + 1}: `
          : ''
      return {
        config,
        error: `${prefix}${t(validation.message)}`,
        routes,
      }
    }
    return { config, error: null, routes }
  }, [draft, t])

  const handleApplyTemplate = () => {
    const template = getAdvancedCustomTemplateConfig(templateKey)
    setDraft(stringifyAdvancedCustomConfig(template))
  }

  const handleSave = () => {
    if (!parsedState.config || parsedState.error) {
      toast.error(parsedState.error || t('Invalid JSON format'))
      return
    }
    onSave(stringifyAdvancedCustomConfig(parsedState.config))
    onOpenChange(false)
  }

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Advanced Custom Routes')}
      description={t(
        'Choose a routing preset or edit advanced_routes JSON directly with real-time route validation.'
      )}
      contentClassName='flex max-h-[min(90dvh,var(--dialog-available-height))] flex-col gap-0 p-0 sm:max-w-4xl'
      headerClassName='border-b px-6 py-4'
      footerClassName='border-t px-6 py-4'
      bodyClassName='space-y-4 px-6 py-4'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            variant='brand'
            disabled={Boolean(parsedState.error)}
            onClick={handleSave}
          >
            {t('Save')}
          </Button>
        </>
      }
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex flex-wrap items-center gap-2'>
          <Select
            value={templateKey}
            onValueChange={(next) => {
              if (next) setTemplateKey(next)
            }}
            items={ADVANCED_CUSTOM_TEMPLATE_OPTIONS.map((option) => ({
              value: option.value,
              label: t(option.label),
            }))}
          >
            <SelectTrigger className='w-64'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {ADVANCED_CUSTOM_TEMPLATE_OPTIONS.map((option) => (
                <SelectItem key={option.value} value={option.value}>
                  {t(option.label)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={handleApplyTemplate}
          >
            {t('Fill Template')}
          </Button>
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={() => setDraft(formatInitialAdvancedCustom(value))}
          >
            <RotateCcw className='size-3.5' aria-hidden />
            {t('Reset')}
          </Button>
        </div>

        <div className='flex items-center gap-2'>
          {!parsedState.error && (
            <Badge variant='secondary' className='gap-1'>
              <CheckCircle2 className='size-3 text-emerald-600' aria-hidden />
              {t('{{count}} routes', { count: parsedState.routes.length })}
            </Badge>
          )}
        </div>
      </div>

      {parsedState.routes.length > 0 && (
        <div className='bg-muted/30 flex max-h-24 flex-wrap gap-1.5 overflow-y-auto rounded-md border p-2.5'>
          {parsedState.routes.map((route) => {
            const routeKey = `${route.incoming_path ?? ''}|${route.upstream_path ?? ''}|${route.converter ?? 'none'}|${(route.models ?? []).join(',')}`
            return (
              <Badge
                key={routeKey}
                variant='outline'
                className='font-mono text-[11px]'
              >
                {getAdvancedCustomIncomingPathLabel(route.incoming_path || '')}
                {' -> '}
                {route.upstream_path || '?'}
                {route.converter && route.converter !== 'none'
                  ? ` (${route.converter})`
                  : ''}
              </Badge>
            )
          })}
        </div>
      )}

      {parsedState.error && (
        <Alert variant='destructive'>
          <AlertCircle className='size-4' />
          <AlertDescription>{parsedState.error}</AlertDescription>
        </Alert>
      )}

      <JsonCodeEditor
        value={draft}
        onChange={setDraft}
        ariaLabel={t('Advanced Custom Routes')}
        heightClassName='h-[400px] min-h-[260px] max-h-[52vh]'
      />
    </Dialog>
  )
}
