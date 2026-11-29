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
import { lazy, Suspense } from 'react'

import { useChannels } from './channels-provider'

const BalanceQueryDialog = lazy(() =>
  import('./dialogs/balance-query-dialog').then((m) => ({
    default: m.BalanceQueryDialog,
  }))
)
const ChannelTestDialog = lazy(() =>
  import('./dialogs/channel-test-dialog').then((m) => ({
    default: m.ChannelTestDialog,
  }))
)
const CopyChannelDialog = lazy(() =>
  import('./dialogs/copy-channel-dialog').then((m) => ({
    default: m.CopyChannelDialog,
  }))
)
const EditTagDialog = lazy(() =>
  import('./dialogs/edit-tag-dialog').then((m) => ({
    default: m.EditTagDialog,
  }))
)
const FetchModelsDialog = lazy(() =>
  import('./dialogs/fetch-models-dialog').then((m) => ({
    default: m.FetchModelsDialog,
  }))
)
const MultiKeyManageDialog = lazy(() =>
  import('./dialogs/multi-key-manage-dialog').then((m) => ({
    default: m.MultiKeyManageDialog,
  }))
)
const TagBatchEditDialog = lazy(() =>
  import('./dialogs/tag-batch-edit-dialog').then((m) => ({
    default: m.TagBatchEditDialog,
  }))
)
const UpstreamUpdateDialog = lazy(() =>
  import('./dialogs/upstream-update-dialog').then((m) => ({
    default: m.UpstreamUpdateDialog,
  }))
)
const ChannelMutateDrawer = lazy(() =>
  import('./drawers/channel-mutate-drawer').then((m) => ({
    default: m.ChannelMutateDrawer,
  }))
)

export function ChannelsDialogs() {
  const { open, setOpen, currentRow, upstream } = useChannels()
  const mutateOpen = open === 'create-channel' || open === 'update-channel'

  return (
    <Suspense fallback={null}>
      {mutateOpen && (
        <ChannelMutateDrawer
          open
          onOpenChange={(v) => !v && setOpen(null)}
          currentRow={open === 'update-channel' ? currentRow : null}
        />
      )}

      {open === 'test-channel' && (
        <ChannelTestDialog open onOpenChange={(v) => !v && setOpen(null)} />
      )}

      {open === 'balance-query' && (
        <BalanceQueryDialog open onOpenChange={(v) => !v && setOpen(null)} />
      )}

      {open === 'fetch-models' && (
        <FetchModelsDialog open onOpenChange={(v) => !v && setOpen(null)} />
      )}

      {open === 'copy-channel' && (
        <CopyChannelDialog open onOpenChange={(v) => !v && setOpen(null)} />
      )}

      {open === 'multi-key-manage' && (
        <MultiKeyManageDialog open onOpenChange={(v) => !v && setOpen(null)} />
      )}

      {open === 'tag-batch-edit' && (
        <TagBatchEditDialog open onOpenChange={(v) => !v && setOpen(null)} />
      )}

      {open === 'edit-tag' && (
        <EditTagDialog open onOpenChange={(v) => !v && setOpen(null)} />
      )}

      {upstream.showModal && upstream.channel && (
        <UpstreamUpdateDialog upstream={upstream} />
      )}
    </Suspense>
  )
}
