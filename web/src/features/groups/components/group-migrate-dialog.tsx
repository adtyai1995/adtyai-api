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

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Label } from '@/components/ui/label'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { handleServerError } from '@/lib/handle-server-error'

import {
  adminGroupsQueryKey,
  groupDisplayQueryKey,
  migrateAdminGroup,
  type AdminGroup,
} from '../api'

type GroupMigrateDialogProps = {
  group: AdminGroup | null
  groups: AdminGroup[]
  onOpenChange: (open: boolean) => void
}

/** Moves every user, key and channel of one group to another group. */
export function GroupMigrateDialog(props: GroupMigrateDialogProps) {
  const { t } = useTranslation()
  const display = useGroupDisplay()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [target, setTarget] = useState<string | null>(null)
  const from = props.group

  const mutation = useMutation({
    mutationFn: async () => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.pricing_policy',
        context: { action: 'group_migrate' },
        title: t('Confirm it is you'),
        description: t('Migrating a group requires a fresh verification.'),
      })
      if (!proof?.proof_token) return null
      return migrateAdminGroup(from?.id ?? '', target ?? '', proof.proof_token)
    },
    onSuccess: async (refs) => {
      if (!refs) return
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: adminGroupsQueryKey }),
        queryClient.invalidateQueries({ queryKey: groupDisplayQueryKey }),
        queryClient.invalidateQueries({ queryKey: ['system-options'] }),
        queryClient.resetQueries({ queryKey: ['pricing'] }),
        queryClient.resetQueries({ queryKey: ['keys'] }),
        queryClient.resetQueries({ queryKey: ['api-key'] }),
        queryClient.invalidateQueries({ queryKey: ['channels'] }),
      ])
      toast.success(
        t(
          'Moved {{users}} users, {{tokens}} keys, {{channels}} channels and {{sites}} sites',
          {
            users: refs.users,
            tokens: refs.tokens,
            channels: refs.channels,
            sites: refs.sites ?? 0,
          }
        )
      )
      setTarget(null)
      props.onOpenChange(false)
    },
    onError: (error) => handleServerError(error),
  })

  const options = props.groups
    .filter((group) => group.id !== from?.id)
    .sort((a, b) => display.compare(a.id, b.id))
    .map((group) => ({ value: group.id, label: display.name(group.id) }))

  return (
    <>
      <Dialog
        open={from !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (mutation.isPending || verification.isActive) return
          if (!open) setTarget(null)
          props.onOpenChange(open)
        }}
        title={t('Migrate group')}
        description={t(
          'Move all users, keys, channels and sites of {{group}} to another group.',
          { group: from ? display.name(from.id) : '' }
        )}
        contentHeight='auto'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={mutation.isPending}
              onClick={() => {
                if (mutation.isPending) return
                setTarget(null)
                props.onOpenChange(false)
              }}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              onClick={() => mutation.mutate()}
              disabled={!target || mutation.isPending}
            >
              {t('Migrate')}
            </Button>
          </>
        }
      >
        <div className='space-y-2'>
          <Label>{t('Target group')}</Label>
          <Combobox
            className='w-full'
            options={options}
            value={target}
            onValueChange={setTarget}
            placeholder={t('Select a group')}
            aria-label={t('Target group')}
          />
        </div>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
