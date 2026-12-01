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
import { Loader2 } from 'lucide-react'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { JsonCodeEditor } from '@/components/json-code-editor'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Separator } from '@/components/ui/separator'
import { AdminGroupBadge } from '@/features/groups/components/admin-group-badge'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  editTagChannels,
  getTagModels,
  getAllModels,
  getGroups,
} from '../../api'
import { channelsQueryKeys } from '../../lib'
import type { TagOperationParams } from '../../types'
import { useChannels } from '../channels-provider'

type EditTagDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function EditTagDialog({ open, onOpenChange }: EditTagDialogProps) {
  const { t } = useTranslation()
  const { compare } = useGroupDisplay()
  const { currentTag } = useChannels()
  const queryClient = useQueryClient()

  // Form state
  const [newTag, setNewTag] = useState('')
  const [selectedModels, setSelectedModels] = useState<string[]>([])
  const [initialModels, setInitialModels] = useState<string[]>([])
  const [modelsDirty, setModelsDirty] = useState(false)
  const modelsDirtyRef = useRef(false)
  const [customModel, setCustomModel] = useState('')
  const [modelMapping, setModelMapping] = useState('')
  const [selectedGroups, setSelectedGroups] = useState<string[]>([])
  const [isSubmitting, setIsSubmitting] = useState(false)

  // Fetch tag models
  const tagModelsQuery = useAuthQuery({
    queryKey: ['tag-models', currentTag],
    queryFn: async () =>
      requireServerSuccess(
        await (currentTag ? getTagModels(currentTag) : null)
      ),
    enabled: open && !!currentTag,
  })

  // Fetch all available models
  const allModelsQuery = useAuthQuery({
    queryKey: ['all-models'],
    queryFn: async () => requireServerSuccess(await getAllModels()),
    enabled: open,
  })

  // Fetch groups
  const groupsQuery = useAuthQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
    enabled: open,
  })

  const tagModelsData = tagModelsQuery.data
  const availableModels =
    allModelsQuery.data?.data?.map((m) => m.id).filter(Boolean) || []
  const availableGroups = [...(groupsQuery.data?.data ?? [])].sort(compare)

  // Reset form when dialog opens or tag changes
  useEffect(() => {
    if (open && currentTag) {
      setNewTag(currentTag)
      setModelMapping('')
      setSelectedGroups([])
      setCustomModel('')
      setSelectedModels([])
      setInitialModels([])
      setModelsDirty(false)
      modelsDirtyRef.current = false
    }
  }, [open, currentTag])

  // Load tag models once fetched unless already edited by user
  useEffect(() => {
    if (!open || !currentTag || !tagModelsData || modelsDirtyRef.current) return
    const models = tagModelsData.data
      ? tagModelsData.data
          .split(',')
          .map((m) => m.trim())
          .filter(Boolean)
      : []
    setInitialModels(models)
    setSelectedModels(models)
  }, [open, currentTag, tagModelsData])

  const updateSelectedModels = (next: string[]) => {
    setSelectedModels(next)
    setModelsDirty(true)
    modelsDirtyRef.current = true
  }

  const handleAddCustomModel = () => {
    if (!customModel.trim()) return

    const modelsToAdd = customModel
      .split(',')
      .map((m) => m.trim())
      .filter(Boolean)
      .filter((m) => !selectedModels.includes(m))

    if (modelsToAdd.length > 0) {
      updateSelectedModels([...selectedModels, ...modelsToAdd])
      toast.success(
        t('Added {{count}} model(s)', { count: modelsToAdd.length })
      )
      setCustomModel('')
    } else {
      toast.info(t('No new models to add'))
    }
  }

  const handleRemoveModel = (model: string) => {
    updateSelectedModels(selectedModels.filter((m) => m !== model))
  }

  const handleToggleGroup = (group: string) => {
    setSelectedGroups((prev) =>
      prev.includes(group) ? prev.filter((g) => g !== group) : [...prev, group]
    )
  }

  const validateForm = () => {
    // Validate model mapping if provided
    if (modelMapping.trim()) {
      try {
        JSON.parse(modelMapping)
      } catch {
        toast.error(t('Model mapping must be valid JSON'))
        return false
      }
    }
    return true
  }

  const handleSubmit = async () => {
    if (!currentTag) return
    if (!validateForm()) return

    const trimmedNewTag = newTag.trim()
    const hasTagChange = trimmedNewTag !== currentTag
    const hasModelChanges =
      modelsDirty &&
      selectedModels.length > 0 &&
      selectedModels.join(',') !== initialModels.join(',')

    // Check if anything changed
    const hasChanges =
      hasTagChange ||
      Boolean(modelMapping.trim()) ||
      hasModelChanges ||
      selectedGroups.length > 0

    if (!hasChanges) {
      toast.warning(t('No changes to save'))
      return
    }

    setIsSubmitting(true)
    try {
      const params: TagOperationParams = { tag: currentTag }

      if (hasTagChange) {
        params.new_tag = trimmedNewTag
      }

      if (modelMapping.trim()) {
        params.model_mapping = modelMapping
      }

      if (hasModelChanges) {
        params.models = selectedModels.join(',')
      }

      if (selectedGroups.length > 0) {
        params.groups = selectedGroups.join(',')
      }

      const response = await editTagChannels(params)

      if (response.success) {
        toast.success(t('Tag updated successfully'))
        queryClient.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
        onOpenChange(false)
      } else {
        handleServerError(response, t('Failed to update tag'))
      }
    } catch (error: unknown) {
      handleServerError(error, t('Failed to update tag'))
    } finally {
      setIsSubmitting(false)
    }
  }

  const handleClose = () => {
    onOpenChange(false)
  }

  if (!currentTag) return null

  let modelsSectionContent: ReactNode = (
    <>
      <div className='flex min-h-[60px] flex-wrap gap-2 rounded-md border p-3'>
        {selectedModels.length > 0 ? (
          selectedModels.map((model) => (
            <StatusBadge
              key={model}
              variant='neutral'
              className='cursor-pointer transition-opacity hover:opacity-70'
              copyable={false}
              onClick={() => handleRemoveModel(model)}
            >
              {model} ×
            </StatusBadge>
          ))
        ) : (
          <span className='text-muted-foreground text-sm'>
            {t('No models selected')}
          </span>
        )}
      </div>

      {allModelsQuery.isError ? (
        <ErrorState
          className='min-h-32'
          onRetry={() => void allModelsQuery.refetch()}
        />
      ) : (
        <div className='flex gap-2'>
          <Combobox
            options={availableModels.map((model) => ({
              value: model,
              label: model,
            }))}
            onValueChange={(value: string | null) => {
              if (value !== null && !selectedModels.includes(value)) {
                updateSelectedModels([...selectedModels, value])
              }
            }}
            className='flex-1'
            placeholder={t('Add from available models...')}
            aria-label={t('Add from available models...')}
          />
        </div>
      )}

      <div className='flex gap-2'>
        <Input
          placeholder={t('Custom model (comma-separated)')}
          value={customModel}
          onChange={(e) => setCustomModel(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              handleAddCustomModel()
            }
          }}
        />
        <Button
          type='button'
          variant='secondary'
          onClick={handleAddCustomModel}
        >
          {t('Add')}
        </Button>
      </div>
    </>
  )
  if (tagModelsQuery.isLoading) {
    modelsSectionContent = (
      <div className='flex items-center gap-2 py-4'>
        <Loader2 className='h-4 w-4 animate-spin' />
        <span className='text-muted-foreground text-sm'>
          {t('Loading current models...')}
        </span>
      </div>
    )
  } else if (tagModelsQuery.isError) {
    modelsSectionContent = (
      <ErrorState
        className='min-h-36'
        onRetry={() => {
          void tagModelsQuery.refetch()
          if (allModelsQuery.isError) {
            void allModelsQuery.refetch()
          }
        }}
      />
    )
  }

  return (
    <Dialog
      open={open}
      onOpenChange={handleClose}
      title={
        <>
          {t('Edit Tag:')}
          {currentTag}
        </>
      }
      description={t(
        'Batch edit all channels with this tag. Leave fields empty to keep current values.'
      )}
      contentClassName='max-h-[min(90dvh,var(--dialog-available-height))] max-w-2xl'
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button variant='outline' onClick={handleClose}>
            {t('Cancel')}
          </Button>
          <Button
            variant='brand'
            onClick={handleSubmit}
            disabled={isSubmitting}
          >
            {isSubmitting && <Loader2 className='mr-2 h-4 w-4 animate-spin' />}
            {t('Save Changes')}
          </Button>
        </>
      }
    >
      <ScrollArea className='max-h-[60vh] pr-4'>
        <div className='space-y-6'>
          {/* Tag Name */}
          <div className='space-y-2'>
            <Label htmlFor='new-tag'>
              {t('Tag Name')}
              <span className='text-muted-foreground ml-2 text-xs'>
                {t('(Leave empty to dissolve tag)')}
              </span>
            </Label>
            <Input
              id='new-tag'
              value={newTag}
              onChange={(e) => setNewTag(e.target.value)}
              placeholder={t('Enter new tag name or leave empty')}
            />
          </div>

          <Separator />

          {/* Models */}
          <div className='space-y-2'>
            <Label>
              {t('Models')}
              <span className='text-muted-foreground ml-2 text-xs'>
                {t("(Override all channels' models)")}
              </span>
            </Label>

            {modelsSectionContent}
          </div>

          <Separator />

          {/* Model Mapping */}
          <div className='space-y-2'>
            <Label htmlFor='model-mapping'>
              {t('Model Mapping (JSON)')}
              <span className='text-muted-foreground ml-2 text-xs'>
                {t('(Optional: redirect model names)')}
              </span>
            </Label>
            <JsonCodeEditor
              id='model-mapping'
              value={modelMapping}
              onChange={setModelMapping}
              placeholder={'{\n  "gpt-3.5-turbo": "gpt-3.5-turbo-0125"\n}'}
              heightClassName='h-40 min-h-40 max-h-40'
            />
            <div className='flex gap-2'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() =>
                  setModelMapping(
                    JSON.stringify(
                      { 'gpt-3.5-turbo': 'gpt-3.5-turbo-0125' },
                      null,
                      2
                    )
                  )
                }
              >
                {t('Example')}
              </Button>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => setModelMapping(JSON.stringify({}, null, 2))}
              >
                {t('Clear Mapping')}
              </Button>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => setModelMapping('')}
              >
                {t('No Change')}
              </Button>
            </div>
          </div>

          <Separator />

          {/* Groups */}
          <div className='space-y-2'>
            <Label>
              {t('Groups')}
              <span className='text-muted-foreground ml-2 text-xs'>
                {t("(Override all channels' groups)")}
              </span>
            </Label>
            {groupsQuery.isError ? (
              <ErrorState
                className='min-h-32'
                onRetry={() => void groupsQuery.refetch()}
              />
            ) : (
              <div className='flex min-h-[60px] flex-wrap gap-2 rounded-md border p-3'>
                {availableGroups.map((group) => (
                  <AdminGroupBadge
                    key={group}
                    group={group}
                    className={`cursor-pointer rounded-sm transition-opacity hover:opacity-70 ${
                      selectedGroups.includes(group) ? 'bg-muted/70 px-1' : ''
                    }`}
                    onClick={() => handleToggleGroup(group)}
                  />
                ))}
              </div>
            )}
          </div>
        </div>
      </ScrollArea>
    </Dialog>
  )
}
