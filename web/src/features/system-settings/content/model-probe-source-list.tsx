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
import { Plus, RefreshCw } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ContentSection } from '@/components/layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { healthLabel } from '@/features/model-status/lib/channel-labels'
import { resetMonitorStatus } from '@/features/model-status/lib/reset-status'
import { formatShanghaiUnix } from '@/lib/dayjs'

import { SourceDialog } from './model-probe-source-dialog'
import {
  sourcesKey,
  canBindSource,
  missingRegion,
  syncSource,
  type OfficialSource,
  type SourceData,
} from './model-probe-sources'

interface SourceListProps {
  data: SourceData
  conflict?: ReactNode
  referenced: Set<string>
  busy: boolean
  diagnosticsAvailable: boolean
  syncEnabled: boolean
  save: (sources: OfficialSource[]) => Promise<boolean>
}

export function SourceList(props: SourceListProps) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [editor, setEditor] = useState<{ source?: OfficialSource }>()
  const [remove, setRemove] = useState<OfficialSource>()
  const sync = useMutation({
    mutationKey: sourcesKey,
    mutationFn: syncSource,
    onSuccess: () => {
      toast.success(t('Source synchronized'))
    },
    onSettled: async () => {
      await Promise.all([
        resetMonitorStatus(client),
        client.invalidateQueries({ queryKey: sourcesKey }),
      ])
    },
  })
  const busy = props.busy || sync.isPending
  const sources = props.data.sources
  const deleteSource = async () => {
    if (!remove || props.referenced.has(remove.id)) return
    if (await props.save(sources.filter((s) => s.id !== remove.id))) {
      setRemove(undefined)
    }
  }
  return (
    <ContentSection
      title={t('Official status sources')}
      aria-label={t('Official status sources')}
      actions={
        <Button
          size='sm'
          variant='outline'
          disabled={busy || !props.diagnosticsAvailable}
          onClick={() => setEditor({})}
        >
          <Plus aria-hidden='true' />
          {t('Add official source')}
        </Button>
      }
    >
      <div className='bg-card divide-y rounded-[14px] border'>
        {sources.length === 0 && (
          <EmptyState
            title={t('No official sources configured')}
            description={t('Add a feed to use official or hybrid monitoring.')}
          />
        )}
        {sources.map((source) => {
          const referenced = props.referenced.has(source.id)
          return (
            <div
              key={source.id}
              className='flex min-w-0 flex-wrap items-center justify-between gap-3 px-4 py-3'
            >
              <div className='min-w-0 flex-1 basis-64 space-y-1'>
                <div className='flex flex-wrap items-center gap-2 text-sm font-semibold'>
                  <span className='truncate' title={source.name}>
                    {source.name}
                  </span>
                  <Badge variant='secondary'>{source.format}</Badge>
                  <Badge variant='outline'>
                    {source.enabled
                      ? healthLabel(source.status ?? 'unknown', t)
                      : t('Disabled')}
                  </Badge>
                </div>
                <p className='text-dim text-xs break-all'>
                  {source.platform} · {source.id} · {source.url}
                </p>
                <p className='text-dim text-xs'>
                  {source.lastCheckedAt
                    ? t('Last checked: {{time}}', {
                        time: formatShanghaiUnix(source.lastCheckedAt),
                      })
                    : t('Not checked yet')}
                </p>
                {missingRegion(source) && (
                  <p className='text-dim text-xs'>
                    {t('Set a region on this source before binding it.')}
                  </p>
                )}
                {source.lastError && (
                  <p className='text-destructive text-xs break-words'>
                    {source.lastError}
                  </p>
                )}
                {referenced && (
                  <p className='text-dim text-xs'>
                    {t(
                      'Remove group references and save before deleting this source.'
                    )}
                  </p>
                )}
              </div>
              <div className='flex flex-wrap items-center gap-2'>
                <Button
                  size='sm'
                  variant='outline'
                  disabled={
                    busy ||
                    !props.diagnosticsAvailable ||
                    !props.syncEnabled ||
                    !canBindSource(source)
                  }
                  onClick={() => sync.mutate(source.id)}
                >
                  <RefreshCw
                    className={
                      sync.isPending && sync.variables === source.id
                        ? 'animate-spin'
                        : ''
                    }
                    aria-hidden='true'
                  />
                  {t('Sync now')}
                </Button>
                <Button
                  size='sm'
                  variant='outline'
                  disabled={busy || !props.diagnosticsAvailable}
                  onClick={() => setEditor({ source })}
                >
                  {t('Edit')}
                </Button>
                <Button
                  size='sm'
                  variant='ghost'
                  className='text-destructive'
                  disabled={busy || referenced}
                  onClick={() => setRemove(source)}
                >
                  {t('Delete')}
                </Button>
              </div>
            </div>
          )
        })}
      </div>
      {editor && (
        <SourceDialog
          source={editor.source}
          conflict={props.conflict}
          data={props.data}
          busy={busy}
          onClose={() => setEditor(undefined)}
          onSave={(source) =>
            props.save(
              editor.source
                ? sources.map((item) => (item.id === source.id ? source : item))
                : [...sources, source]
            )
          }
        />
      )}
      <ConfirmDialog
        open={!!remove}
        title={t('Delete official source?')}
        desc={t('Delete {{name}} from the official sources?', {
          name: remove?.name,
        })}
        destructive
        confirmText={t('Delete')}
        isLoading={busy && !props.conflict}
        disabled={busy || (!!remove && props.referenced.has(remove.id))}
        onOpenChange={(open) => {
          if (!open) setRemove(undefined)
        }}
        handleConfirm={() => void deleteSource()}
      >
        {props.conflict}
      </ConfirmDialog>
    </ContentSection>
  )
}
