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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { handleServerError } from '@/lib/handle-server-error'

import { batchSetChannelSource } from '../../api'
import { CHANNEL_SOURCE_OPTIONS, type ChannelSource } from '../../constants'
import { channelsQueryKeys } from '../../lib'

export function BatchSourceDialog(props: {
  ids: number[]
  onSaved: () => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [source, setSource] = useState<ChannelSource>()
  const mutation = useMutation({
    mutationFn: (value: ChannelSource) =>
      batchSetChannelSource(props.ids, value),
    onSuccess: (count) => {
      toast.success(t('Channel sources filled in: {{count}}', { count }))
      void client.invalidateQueries({ queryKey: channelsQueryKeys.all })
      props.onSaved()
      props.onClose()
    },
    onError: (error) => handleServerError(error, t('Failed to update channel')),
  })

  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Fill missing channel sources')}
      desc={t(
        'Channels without a source: {{count}}. Costs stay unchanged. Channels without a cost remain excluded from routing.',
        { count: props.ids.length }
      )}
      confirmText={t('Set channel source')}
      disabled={!source}
      isLoading={mutation.isPending}
      handleConfirm={() => {
        if (source) mutation.mutate(source)
      }}
    >
      <RadioGroup
        aria-label={t('Channel source')}
        value={source ?? ''}
        disabled={mutation.isPending}
        onValueChange={(value) => {
          setSource(
            CHANNEL_SOURCE_OPTIONS.find((option) => option.value === value)
              ?.value
          )
        }}
      >
        {CHANNEL_SOURCE_OPTIONS.map((option) => (
          <Label
            key={option.value}
            htmlFor={`channel-source-${option.value}`}
            className='hover:bg-muted/50 flex cursor-pointer items-center gap-3 rounded-lg border p-3'
          >
            <RadioGroupItem
              id={`channel-source-${option.value}`}
              value={option.value}
            />
            {t(option.label)}
          </Label>
        ))}
      </RadioGroup>
    </ConfirmDialog>
  )
}
