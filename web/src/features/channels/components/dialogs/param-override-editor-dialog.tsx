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
import type { TFunction } from 'i18next'
import { AlertCircle, RotateCcw } from 'lucide-react'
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
  localizeTemplatePayload,
  TEMPLATE_PRESET_CONFIG,
  TEMPLATE_PRESET_OPTIONS,
  type ParamOverrideEditorDialogProps,
} from './param-override-presets'

function formatInitialParamOverride(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2)
  } catch {
    return raw
  }
}

type ValidationSummary = {
  valid: boolean
  error: string | null
  mode: 'empty' | 'operations' | 'legacy'
  count: number
}

function validateParamOverrideJson(
  text: string,
  t: TFunction
): ValidationSummary {
  const trimmed = text.trim()
  if (!trimmed) {
    return { valid: true, error: null, mode: 'empty', count: 0 }
  }
  let parsed: unknown
  try {
    parsed = JSON.parse(trimmed)
  } catch (err) {
    return {
      valid: false,
      error: err instanceof Error ? err.message : t('Invalid JSON format'),
      mode: 'empty',
      count: 0,
    }
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    return {
      valid: false,
      error: t('Parameter override must be a JSON object'),
      mode: 'empty',
      count: 0,
    }
  }
  const obj = parsed as Record<string, unknown>
  if ('operations' in obj) {
    if (!Array.isArray(obj.operations)) {
      return {
        valid: false,
        error: t('operations must be an array'),
        mode: 'operations',
        count: 0,
      }
    }
    for (let i = 0; i < obj.operations.length; i += 1) {
      const op = obj.operations[i]
      if (typeof op !== 'object' || op === null || Array.isArray(op)) {
        return {
          valid: false,
          error: t('operations[{{index}}] must be an object', { index: i }),
          mode: 'operations',
          count: obj.operations.length,
        }
      }
    }
    return {
      valid: true,
      error: null,
      mode: 'operations',
      count: obj.operations.length,
    }
  }
  return {
    valid: true,
    error: null,
    mode: 'legacy',
    count: Object.keys(obj).length,
  }
}

export function ParamOverrideEditorDialog(
  props: ParamOverrideEditorDialogProps
) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState(() =>
    formatInitialParamOverride(props.value)
  )
  const [presetKey, setPresetKey] = useState('operations_default')

  useEffect(() => {
    if (props.open) {
      setDraft(formatInitialParamOverride(props.value))
    }
  }, [props.open, props.value])

  const summary = useMemo(() => validateParamOverrideJson(draft, t), [draft, t])

  const handleApplyPreset = () => {
    const preset = TEMPLATE_PRESET_CONFIG[presetKey]
    if (!preset) return
    setDraft(
      JSON.stringify(localizeTemplatePayload(preset.payload, t), null, 2)
    )
  }

  const handleSave = () => {
    const trimmed = draft.trim()
    if (!trimmed) {
      props.onSave('')
      props.onOpenChange(false)
      return
    }
    if (!summary.valid) {
      toast.error(summary.error || t('Invalid JSON format'))
      return
    }
    try {
      const normalized = JSON.stringify(JSON.parse(trimmed), null, 2)
      props.onSave(normalized)
      props.onOpenChange(false)
    } catch {
      toast.error(t('Invalid JSON format'))
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Parameter Override')}
      description={t(
        'Select a preset template or edit request parameter override rules directly in JSON.'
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
            onClick={() => props.onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button
            variant='brand'
            type='button'
            disabled={!summary.valid}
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
            value={presetKey}
            onValueChange={(value) => {
              if (value) setPresetKey(value)
            }}
            items={TEMPLATE_PRESET_OPTIONS.map((opt) => ({
              value: opt.value,
              label: t(opt.label),
            }))}
          >
            <SelectTrigger className='w-64'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {TEMPLATE_PRESET_OPTIONS.map((opt) => (
                <SelectItem key={opt.value} value={opt.value}>
                  {t(opt.label)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={handleApplyPreset}
          >
            {t('Fill Template')}
          </Button>
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={() => setDraft('')}
          >
            <RotateCcw className='size-3.5' aria-hidden />
            {t('Clear')}
          </Button>
        </div>

        <div className='flex items-center gap-2'>
          {summary.mode === 'operations' && summary.valid && (
            <Badge variant='secondary'>
              {t('{{count}} rules', { count: summary.count })}
            </Badge>
          )}
          {summary.mode === 'legacy' && summary.valid && (
            <Badge variant='outline'>
              {t('Legacy JSON')} ({summary.count})
            </Badge>
          )}
        </div>
      </div>

      {!summary.valid && summary.error && (
        <Alert variant='destructive'>
          <AlertCircle className='size-4' />
          <AlertDescription>{summary.error}</AlertDescription>
        </Alert>
      )}

      <JsonCodeEditor
        value={draft}
        onChange={setDraft}
        ariaLabel={t('Parameter Override')}
        heightClassName='h-[420px] min-h-[280px] max-h-[55vh]'
        placeholder={JSON.stringify(
          localizeTemplatePayload(
            TEMPLATE_PRESET_CONFIG.operations_default.payload,
            t
          ),
          null,
          2
        )}
      />
    </Dialog>
  )
}
