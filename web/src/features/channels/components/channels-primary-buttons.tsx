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
import { useQueryClient } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import {
  ArrowDown,
  ArrowUp,
  Plus,
  MoreHorizontal,
  Settings2,
  Trash2,
  Tags,
  TestTube,
  DollarSign,
  ListChecks,
  RefreshCw,
  ArrowUpFromLine,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { ButtonGroup } from '@/components/ui/button-group'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuCheckboxItem,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Separator } from '@/components/ui/separator'
import { Switch } from '@/components/ui/switch'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
} from '@/lib/admin-permissions'
import { canAdmin } from '@/lib/adty-permissions'
import { useAuthStore } from '@/stores/auth-store'

import { useChannelPermissions } from '../hooks/use-channel-permissions'
import {
  handleDeleteAllDisabled,
  handleFixAbilities,
  handleTestAllChannels,
  handleUpdateAllBalances,
} from '../lib'
import { writeChannelStorage } from '../lib/storage'
import type { ChannelSortBy } from '../types'
import { useChannels } from './channels-provider'

const route = getRouteApi('/_authenticated/channels/')

function ChannelSortControl(props: {
  field: ChannelSortBy
  desc: boolean
  disabled?: boolean
  onChange: (field: ChannelSortBy, desc: boolean) => void
}) {
  const { t } = useTranslation()
  const options = [
    { value: 'id', label: t('ID') },
    { value: 'name', label: t('Name') },
    { value: 'supply_cost_multiplier', label: t('Supply cost multiplier') },
    { value: 'balance', label: t('Balance') },
    { value: 'response_time', label: t('Response') },
    { value: 'test_time', label: t('Last Tested') },
  ]
  return (
    <ButtonGroup aria-label={t('Sort channels by')} className='shrink-0'>
      <Select
        value={props.field}
        disabled={props.disabled}
        onValueChange={(value) => {
          if (value) props.onChange(value as ChannelSortBy, props.desc)
        }}
        items={options}
      >
        <SelectTrigger
          aria-label={t('Sort channels by')}
          className='bg-background min-w-24'
        >
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <Button
        type='button'
        size='icon'
        variant='outline'
        disabled={props.disabled}
        aria-label={props.desc ? t('Descending') : t('Ascending')}
        title={props.desc ? t('Descending') : t('Ascending')}
        onClick={() => props.onChange(props.field, !props.desc)}
      >
        {props.desc ? (
          <ArrowDown aria-hidden className='size-4' />
        ) : (
          <ArrowUp aria-hidden className='size-4' />
        )}
      </Button>
    </ButtonGroup>
  )
}

export function ChannelsPrimaryButtons() {
  const { t } = useTranslation()
  const navigate = route.useNavigate()
  const {
    setOpen,
    setCurrentRow,
    enableTagMode,
    setEnableTagMode,
    sorting,
    setSorting,
    batchMode,
    setBatchMode,
    upstream,
  } = useChannels()
  const queryClient = useQueryClient()
  const [showDeleteDialog, setShowDeleteDialog] = useState(false)
  const [showConsistencyDialog, setShowConsistencyDialog] = useState(false)
  const [isRepairingConsistency, setIsRepairingConsistency] = useState(false)
  const { canCreate, canWrite, canOperate, canDelete } = useChannelPermissions()

  const handleTagModeToggle = (checked: boolean) => {
    writeChannelStorage('enable-tag-mode', String(checked))
    setEnableTagMode(checked)
    void navigate({
      search: (previous) => ({ ...previous, page: 1 }),
      replace: true,
    })
  }

  const handleBatchModeToggle = (checked: boolean) => {
    setBatchMode(checked)
  }

  return (
    <>
      <div className='flex flex-wrap items-center gap-2'>
        {/* Desktop: Toggle switches visible */}
        <div className='bg-muted/40 hidden h-8 shrink-0 items-center gap-2.5 rounded-lg border px-2.5 sm:flex'>
          <div className='text-muted-foreground has-data-checked:text-foreground flex items-center gap-2'>
            <Label
              htmlFor='channel-batch-mode'
              className='cursor-pointer gap-1.5 text-xs whitespace-nowrap'
            >
              <ListChecks className='size-3.5' aria-hidden />
              {t('Batch Operations')}
            </Label>
            <Switch
              id='channel-batch-mode'
              size='sm'
              checked={batchMode}
              onCheckedChange={handleBatchModeToggle}
            />
          </div>
          <Separator orientation='vertical' className='my-2' />
          <div className='text-muted-foreground has-data-checked:text-foreground flex items-center gap-2'>
            <Label
              htmlFor='tag-mode'
              className='cursor-pointer gap-1.5 text-xs whitespace-nowrap'
            >
              <Tags className='size-3.5' aria-hidden />
              {t('Tag Mode')}
            </Label>
            <Switch
              id='tag-mode'
              size='sm'
              checked={enableTagMode}
              onCheckedChange={handleTagModeToggle}
            />
          </div>
        </div>

        <ChannelSortControl
          field={(sorting[0]?.id ?? 'id') as ChannelSortBy}
          desc={sorting[0]?.desc ?? true}
          onChange={(field, desc) => {
            setSorting([{ id: field, desc }])
            void navigate({
              search: (previous) => ({ ...previous, page: 1 }),
              replace: true,
            })
          }}
        />

        {/* Create Channel */}
        <Tooltip>
          <TooltipTrigger render={<span className='inline-flex' />}>
            <Button
              variant='brand'
              onClick={() => {
                if (!canCreate) return
                setCurrentRow(null)
                setOpen('create-channel')
              }}
              disabled={!canCreate}
            >
              <Plus className='h-4 w-4' />
              <span className='max-sm:hidden'>{t('Create Channel')}</span>
              <span className='sm:hidden'>{t('Create')}</span>
            </Button>
          </TooltipTrigger>
          {!canCreate && (
            <TooltipContent>
              {t('No permission to perform this action')}
            </TooltipContent>
          )}
        </Tooltip>

        {/* More Actions */}
        <DropdownMenu>
          <DropdownMenuTrigger
            render={<Button variant='outline' size='icon' />}
            aria-label={t('More actions')}
          >
            <MoreHorizontal className='size-4' aria-hidden />
          </DropdownMenuTrigger>
          <DropdownMenuContent align='end' className='w-56'>
            {/* Mobile-only: toggle switches */}
            <DropdownMenuCheckboxItem
              className='sm:hidden'
              checked={batchMode}
              onCheckedChange={handleBatchModeToggle}
            >
              <ListChecks className='mr-2 h-4 w-4' />
              {t('Batch Operations')}
            </DropdownMenuCheckboxItem>

            <DropdownMenuCheckboxItem
              className='sm:hidden'
              checked={enableTagMode}
              onCheckedChange={handleTagModeToggle}
            >
              <Tags className='mr-2 h-4 w-4' />
              {t('Tag Mode')}
            </DropdownMenuCheckboxItem>

            <DropdownMenuSeparator className='sm:hidden' />

            <DropdownMenuItem
              disabled={!canOperate}
              onClick={() => {
                if (!canOperate) return
                handleTestAllChannels(queryClient)
              }}
            >
              {t('Test All Channels')}
              <DropdownMenuShortcut>
                <TestTube className='h-4 w-4' />
              </DropdownMenuShortcut>
            </DropdownMenuItem>

            <DropdownMenuItem
              disabled={!canOperate}
              onClick={() => {
                if (!canOperate) return
                handleUpdateAllBalances(queryClient)
              }}
            >
              {t('Update All Balances')}
              <DropdownMenuShortcut>
                <DollarSign className='h-4 w-4' />
              </DropdownMenuShortcut>
            </DropdownMenuItem>

            <DropdownMenuSeparator />

            <DropdownMenuItem
              onClick={() => {
                if (!canOperate) return
                upstream.detectAllUpdates()
              }}
              disabled={!canOperate || upstream.detectAllLoading}
            >
              {t('Detect All Upstream Updates')}
              <DropdownMenuShortcut>
                <RefreshCw className='h-4 w-4' />
              </DropdownMenuShortcut>
            </DropdownMenuItem>

            <DropdownMenuItem
              onClick={() => {
                if (!canWrite) return
                upstream.applyAllUpdates()
              }}
              disabled={!canWrite || upstream.applyAllLoading}
            >
              {t('Apply All Upstream Updates')}
              <DropdownMenuShortcut>
                <ArrowUpFromLine className='h-4 w-4' />
              </DropdownMenuShortcut>
            </DropdownMenuItem>

            <DropdownMenuSeparator />

            <DropdownMenuItem
              disabled={!canOperate}
              onSelect={(e) => {
                e.preventDefault()
                if (!canOperate) return
                setShowConsistencyDialog(true)
              }}
            >
              {t('Repair Channel Consistency')}
              <DropdownMenuShortcut>
                <Settings2 className='h-4 w-4' />
              </DropdownMenuShortcut>
            </DropdownMenuItem>

            <DropdownMenuSeparator />

            <DropdownMenuItem
              onSelect={(e) => {
                e.preventDefault()
                if (!canDelete) return
                setShowDeleteDialog(true)
              }}
              disabled={!canDelete}
              className='text-destructive focus:text-destructive'
            >
              {t('Delete All Disabled')}
              <DropdownMenuShortcut>
                <Trash2 className='h-4 w-4' />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <ConfirmDialog
        open={showDeleteDialog}
        onOpenChange={setShowDeleteDialog}
        title={t('Delete All Disabled Channels?')}
        desc={t(
          'This will permanently delete all manually and automatically disabled channels. This action cannot be undone.'
        )}
        destructive
        disabled={!canDelete}
        handleConfirm={() => {
          if (
            !canAdmin(useAuthStore.getState().auth.user, {
              resource: ADMIN_PERMISSION_RESOURCES.CHANNEL,
              action: ADMIN_PERMISSION_ACTIONS.DELETE,
            })
          ) {
            return
          }
          handleDeleteAllDisabled(queryClient)
          setShowDeleteDialog(false)
        }}
      />

      <ConfirmDialog
        open={showConsistencyDialog}
        onOpenChange={setShowConsistencyDialog}
        title={t('Repair channel consistency?')}
        desc={t(
          'This will rebuild the channel routing index from every channel configuration, including supported models, groups, source types, and supply cost multipliers. Routing may be briefly incomplete while the rebuild is running. Continue?'
        )}
        confirmText={t('Repair')}
        disabled={!canOperate}
        isLoading={isRepairingConsistency}
        handleConfirm={async () => {
          if (
            !canAdmin(useAuthStore.getState().auth.user, {
              resource: ADMIN_PERMISSION_RESOURCES.CHANNEL,
              action: ADMIN_PERMISSION_ACTIONS.OPERATE,
            })
          ) {
            return
          }
          setIsRepairingConsistency(true)
          try {
            await handleFixAbilities(queryClient)
            setShowConsistencyDialog(false)
          } finally {
            setIsRepairingConsistency(false)
          }
        }}
      />
    </>
  )
}
