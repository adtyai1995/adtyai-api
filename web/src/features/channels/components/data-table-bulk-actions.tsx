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
import type { Table } from '@tanstack/react-table'
import { Network, Power, PowerOff, Tag, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableBulkActions as BulkActionsToolbar } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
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
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { useChannelPermissions } from '../hooks/use-channel-permissions'
import {
  channelRequiresTaskPluginBind,
  handleBatchDelete,
  handleBatchDisable,
  handleBatchEnable,
  handleBatchSetTag,
} from '../lib'
import type { Channel } from '../types'
import { BatchSourceDialog } from './dialogs/batch-source-dialog'

export function DataTableBulkActions({ table }: { table: Table<Channel> }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [sourceIds, setSourceIds] = useState<number[]>([])
  const [showTagDialog, setShowTagDialog] = useState(false)
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false)
  const [tagValue, setTagValue] = useState('')
  const { canWrite, canOperate, canDelete, canBindTaskPlugin } =
    useChannelPermissions()

  // Tag parents cannot be selected. Present selected children as rows to
  // the shared toolbar, which counts only the top level of the row model.
  const selection = table.getFilteredSelectedRowModel()
  const toolbarTable =
    selection.rows.length === selection.flatRows.length
      ? table
      : {
          ...table,
          getFilteredSelectedRowModel: () => ({
            ...selection,
            rows: selection.flatRows,
          }),
        }
  const selected = selection.flatRows
    .map((row) => row.original)
    .filter((channel) => typeof channel.id === 'number')
  const selectedIds = selected.map((channel) => channel.id)
  const missingSourceChannels = selected.filter(
    (channel) => !channel.channel_source
  )
  const missingSourceIds = missingSourceChannels.map((channel) => channel.id)
  const canWriteMissingSources =
    canWrite &&
    (!missingSourceChannels.some((channel) =>
      channelRequiresTaskPluginBind(channel)
    ) ||
      Boolean(canBindTaskPlugin))
  const canWriteSelectedTags =
    canWrite &&
    (!selected.some((channel) => channelRequiresTaskPluginBind(channel)) ||
      Boolean(canBindTaskPlugin))
  let sourceAction = t('Fill missing channel sources')
  if (!canWriteMissingSources) {
    sourceAction = t('No permission to perform this action')
  } else if (!missingSourceIds.length) {
    sourceAction = t('All selected channels already have a source.')
  } else if (missingSourceIds.length > 500) {
    sourceAction = t('Select up to 500 channels at a time.')
  }
  const canFillSources =
    canWriteMissingSources &&
    missingSourceIds.length > 0 &&
    missingSourceIds.length <= 500

  const handleClearSelection = () => {
    table.resetRowSelection(true)
  }

  const handleEnableAll = () => {
    if (!canOperate) return
    handleBatchEnable(selectedIds, queryClient, handleClearSelection)
  }

  const handleDisableAll = () => {
    if (!canOperate) return
    handleBatchDisable(selectedIds, queryClient, handleClearSelection)
  }

  const handleDeleteAll = () => {
    if (
      !canAdmin(useAuthStore.getState().auth.user, {
        resource: ADMIN_PERMISSION_RESOURCES.CHANNEL,
        action: ADMIN_PERMISSION_ACTIONS.DELETE,
      })
    ) {
      return
    }
    handleBatchDelete(selectedIds, queryClient, () => {
      setShowDeleteConfirm(false)
      handleClearSelection()
    })
  }

  const handleSetTag = () => {
    if (!canWriteSelectedTags) return
    handleBatchSetTag(selectedIds, tagValue || null, queryClient, () => {
      setShowTagDialog(false)
      setTagValue('')
      handleClearSelection()
    })
  }

  return (
    <>
      <BulkActionsToolbar table={toolbarTable} entityName='channel'>
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='outline'
                size='icon'
                onClick={handleEnableAll}
                aria-disabled={!canOperate}
                className={cn(
                  'size-8',
                  !canOperate && 'cursor-not-allowed opacity-50'
                )}
                aria-label={t('Enable selected channels')}
                title={
                  canOperate
                    ? t('Enable selected channels')
                    : t('No permission to perform this action')
                }
              />
            }
          >
            <Power />
            <span className='sr-only'>{t('Enable selected channels')}</span>
          </TooltipTrigger>
          <TooltipContent>
            <p>
              {canOperate
                ? t('Enable selected channels')
                : t('No permission to perform this action')}
            </p>
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='outline'
                size='icon'
                onClick={handleDisableAll}
                aria-disabled={!canOperate}
                className={cn(
                  'size-8',
                  !canOperate && 'cursor-not-allowed opacity-50'
                )}
                aria-label={t('Disable selected channels')}
                title={
                  canOperate
                    ? t('Disable selected channels')
                    : t('No permission to perform this action')
                }
              />
            }
          >
            <PowerOff />
            <span className='sr-only'>{t('Disable selected channels')}</span>
          </TooltipTrigger>
          <TooltipContent>
            <p>
              {canOperate
                ? t('Disable selected channels')
                : t('No permission to perform this action')}
            </p>
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='outline'
                size='icon'
                onClick={() => {
                  if (canFillSources) setSourceIds(missingSourceIds)
                }}
                aria-disabled={!canFillSources}
                className={cn(
                  'size-8',
                  !canFillSources && 'cursor-not-allowed opacity-50'
                )}
                aria-label={t('Fill missing channel sources')}
                title={sourceAction}
              />
            }
          >
            <Network aria-hidden />
          </TooltipTrigger>
          <TooltipContent>{sourceAction}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='outline'
                size='icon'
                onClick={() => {
                  if (!canWriteSelectedTags) return
                  setShowTagDialog(true)
                }}
                aria-disabled={!canWriteSelectedTags}
                className={cn(
                  'size-8',
                  !canWriteSelectedTags && 'cursor-not-allowed opacity-50'
                )}
                aria-label={t('Set tag for selected channels')}
                title={
                  canWriteSelectedTags
                    ? t('Set tag for selected channels')
                    : t('No permission to perform this action')
                }
              />
            }
          >
            <Tag />
            <span className='sr-only'>
              {t('Set tag for selected channels')}
            </span>
          </TooltipTrigger>
          <TooltipContent>
            <p>
              {canWriteSelectedTags
                ? t('Set tag for selected channels')
                : t('No permission to perform this action')}
            </p>
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='destructive'
                size='icon'
                onClick={() => {
                  if (!canDelete) return
                  setShowDeleteConfirm(true)
                }}
                aria-disabled={!canDelete}
                className={cn(
                  'size-8',
                  !canDelete && 'cursor-not-allowed opacity-50'
                )}
                aria-label={t('Delete selected channels')}
                title={
                  canDelete
                    ? t('Delete selected channels')
                    : t('No permission to perform this action')
                }
              />
            }
          >
            <Trash2 />
            <span className='sr-only'>{t('Delete selected channels')}</span>
          </TooltipTrigger>
          <TooltipContent>
            <p>
              {canDelete
                ? t('Delete selected channels')
                : t('No permission to perform this action')}
            </p>
          </TooltipContent>
        </Tooltip>
      </BulkActionsToolbar>

      {sourceIds.length > 0 && canWriteMissingSources && (
        <BatchSourceDialog
          ids={sourceIds}
          onClose={() => setSourceIds([])}
          onSaved={handleClearSelection}
        />
      )}

      {/* Set Tag Dialog */}
      <Dialog
        open={showTagDialog}
        onOpenChange={setShowTagDialog}
        title={t('Set Tag')}
        description={
          <>
            {t('Set a tag for')}
            {selectedIds.length}{' '}
            {t('selected channel(s). Leave empty to remove tag.')}
          </>
        }
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              variant='outline'
              onClick={() => {
                setShowTagDialog(false)
                setTagValue('')
              }}
            >
              {t('Cancel')}
            </Button>
            <Button onClick={handleSetTag} disabled={!canWrite}>
              {t('Set Tag')}
            </Button>
          </>
        }
      >
        <div className='grid gap-4 py-4'>
          <div className='grid gap-2'>
            <Label htmlFor='tag'>{t('Tag')}</Label>
            <Input
              id='tag'
              placeholder={t('Enter tag name (optional)')}
              value={tagValue}
              onChange={(e) => setTagValue(e.target.value)}
            />
          </div>
        </div>
      </Dialog>

      {/* Delete Confirmation Dialog */}
      <ConfirmDialog
        open={showDeleteConfirm}
        onOpenChange={setShowDeleteConfirm}
        title={t('Delete Channels?')}
        desc={
          <>
            {t('Are you sure you want to delete')}
            {selectedIds.length}{' '}
            {t('channel(s)? This action cannot be undone.')}
          </>
        }
        cancelBtnText={t('Cancel')}
        confirmText={t('Delete')}
        destructive
        disabled={!canDelete}
        handleConfirm={handleDeleteAll}
      />
    </>
  )
}
