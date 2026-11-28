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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'

import { TEMPLATE_PRESET_OPTIONS } from './param-override-presets'

type ParamOverrideToolbarProps = {
  editMode: 'visual' | 'json'
  templatePresetKey: string
  onSwitchToVisualMode: () => void
  onSwitchToJsonMode: () => void
  onTemplatePresetChange: (value: string) => void
  onFillTemplate: (mode: 'fill' | 'append') => void
  onReset: () => void
}

export function ParamOverrideToolbar(props: ParamOverrideToolbarProps) {
  const { t } = useTranslation()

  return (
    <div className='bg-muted/30 border-b px-4 py-3'>
      <div className='flex flex-wrap items-center gap-2'>
        <span className='text-muted-foreground text-xs font-medium'>
          {t('Mode')}
        </span>
        <Button
          type='button'
          variant={props.editMode === 'visual' ? 'default' : 'outline'}
          size='sm'
          onClick={props.onSwitchToVisualMode}
        >
          {t('Visual')}
        </Button>
        <Button
          type='button'
          variant={props.editMode === 'json' ? 'default' : 'outline'}
          size='sm'
          onClick={props.onSwitchToJsonMode}
        >
          {t('JSON Text')}
        </Button>

        <div className='bg-border mx-1 h-5 w-px' />

        <span className='text-muted-foreground text-xs font-medium'>
          {t('Template')}
        </span>
        <Combobox
          options={TEMPLATE_PRESET_OPTIONS.map((o) => ({
            value: o.value,
            label: t(o.label),
          }))}
          value={props.templatePresetKey}
          onValueChange={(v) =>
            props.onTemplatePresetChange(v || 'operations_default')
          }
          className='h-8 w-[220px]'
        />
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() => props.onFillTemplate('fill')}
        >
          {t('Fill Template')}
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          onClick={() => props.onFillTemplate('append')}
        >
          {t('Append Template')}
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          onClick={props.onReset}
        >
          {t('Reset')}
        </Button>
      </div>
    </div>
  )
}
