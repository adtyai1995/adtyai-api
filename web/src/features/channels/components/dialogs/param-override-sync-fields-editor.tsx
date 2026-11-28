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
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { buildSyncTargetSpec } from './param-override-draft-utils'
import {
  type ParamOverrideOperation,
  SYNC_FIELDS_PRESETS,
  SYNC_TARGET_TYPE_OPTIONS,
  type SyncTargetSpec,
} from './param-override-presets'

type ParamOverrideSyncFieldsEditorProps = {
  operationId: string
  syncFromTarget: SyncTargetSpec
  syncToTarget: SyncTargetSpec
  updateOperation: (
    operationId: string,
    patch: Partial<ParamOverrideOperation>
  ) => void
}

export function ParamOverrideSyncFieldsEditor(
  props: ParamOverrideSyncFieldsEditorProps
) {
  const { t } = useTranslation()

  return (
    <div className='space-y-3'>
      <label className='text-xs font-medium'>{t('Sync Endpoints')}</label>
      <div className='grid gap-3 sm:grid-cols-2'>
        <div className='space-y-1.5'>
          <label className='text-[10px] font-medium'>
            {t('Source Endpoint')}
          </label>
          <div className='flex gap-2'>
            <Select
              items={SYNC_TARGET_TYPE_OPTIONS.map((o) => ({
                value: o.value,
                label: t(o.label),
              }))}
              value={props.syncFromTarget.type || 'json'}
              onValueChange={(v) =>
                v !== null &&
                props.updateOperation(props.operationId, {
                  from: buildSyncTargetSpec(v, props.syncFromTarget.key),
                })
              }
            >
              <SelectTrigger className='h-8 w-[110px] text-xs'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent alignItemWithTrigger={false}>
                <SelectGroup>
                  {SYNC_TARGET_TYPE_OPTIONS.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {t(o.label)}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
            <Input
              value={props.syncFromTarget.key}
              onChange={(e) =>
                props.updateOperation(props.operationId, {
                  from: buildSyncTargetSpec(
                    props.syncFromTarget.type,
                    e.target.value
                  ),
                })
              }
              placeholder='session_id'
              className='h-8 text-xs'
            />
          </div>
        </div>
        <div className='space-y-1.5'>
          <label className='text-[10px] font-medium'>
            {t('Target Endpoint')}
          </label>
          <div className='flex gap-2'>
            <Select
              items={SYNC_TARGET_TYPE_OPTIONS.map((o) => ({
                value: o.value,
                label: t(o.label),
              }))}
              value={props.syncToTarget.type || 'json'}
              onValueChange={(v) =>
                v !== null &&
                props.updateOperation(props.operationId, {
                  to: buildSyncTargetSpec(v, props.syncToTarget.key),
                })
              }
            >
              <SelectTrigger className='h-8 w-[110px] text-xs'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent alignItemWithTrigger={false}>
                <SelectGroup>
                  {SYNC_TARGET_TYPE_OPTIONS.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {t(o.label)}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
            <Input
              value={props.syncToTarget.key}
              onChange={(e) =>
                props.updateOperation(props.operationId, {
                  to: buildSyncTargetSpec(
                    props.syncToTarget.type,
                    e.target.value
                  ),
                })
              }
              placeholder='prompt_cache_key'
              className='h-8 text-xs'
            />
          </div>
        </div>
      </div>
      <div className='flex flex-wrap gap-1'>
        {SYNC_FIELDS_PRESETS.map((preset) => (
          <Button
            key={preset.label}
            type='button'
            variant='outline'
            size='sm'
            className='h-6 text-[10px]'
            onClick={() =>
              props.updateOperation(props.operationId, {
                from: preset.from,
                to: preset.to,
              })
            }
          >
            {preset.label}
          </Button>
        ))}
      </div>
    </div>
  )
}
