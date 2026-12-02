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
import {
  ArrowRightLeft,
  Info,
  Pencil,
  Plus,
  Search,
  Trash2,
  X,
} from 'lucide-react'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from '@/components/ui/input-group'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  adminGroupsQueryKey,
  createAdminGroup,
  deleteAdminGroup,
  getAdminGroups,
  groupDisplayQueryKey,
  type AdminGroup,
  type GroupRefs,
} from '@/features/groups/api'
import { GroupMigrateDialog } from '@/features/groups/components/group-migrate-dialog'
import { GroupTextDialog } from '@/features/groups/components/group-text-dialog'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  buildGroupPricingRows,
  groupPricingSignature,
  serializeGroupPricingRows,
  type GroupPricingRow,
} from './group-pricing-rows'

type GroupPricingTableProps = {
  groupRatio: string
  userUsableGroups: string
  onChange: (field: string, value: string) => void
  onShowDetail: (name: string) => void
}

type DeletingGroupTarget = {
  id: string
  refs?: GroupRefs
}

export function GroupPricingTable(props: GroupPricingTableProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const display = useGroupDisplay()
  const queryClient = useQueryClient()
  const [search, setSearch] = useState('')
  const [editing, setEditing] = useState<AdminGroup | null>(null)
  const [migrating, setMigrating] = useState<AdminGroup | null>(null)
  const [deleting, setDeleting] = useState<DeletingGroupTarget | null>(null)

  const adminQuery = useAuthQuery({
    queryKey: adminGroupsQueryKey,
    queryFn: getAdminGroups,
  })
  const adminGroups = useMemo(() => adminQuery.data ?? [], [adminQuery.data])
  const adminById = useMemo(() => {
    const map = new Map<string, AdminGroup>()
    for (const group of adminGroups) map.set(group.id, group)
    return map
  }, [adminGroups])
  const adminIds = useMemo(() => adminGroups.map((g) => g.id), [adminGroups])

  const [rows, setRows] = useState<GroupPricingRow[]>(() =>
    buildGroupPricingRows(props.groupRatio, props.userUsableGroups, adminIds)
  )

  // Rebuild when the saved settings or the group list change, but keep rows
  // that already match them so unsaved edits are not thrown away.
  useEffect(() => {
    const target = buildGroupPricingRows(
      props.groupRatio,
      props.userUsableGroups,
      adminIds
    )
    setRows((current) => {
      const same =
        groupPricingSignature(current, props.userUsableGroups) ===
          groupPricingSignature(target, props.userUsableGroups) &&
        current.length === target.length
      return same ? current : target
    })
  }, [props.groupRatio, props.userUsableGroups, adminIds])

  const { onChange, userUsableGroups } = props
  const emitRows = useCallback(
    (nextRows: GroupPricingRow[]) => {
      setRows(nextRows)
      const serialized = serializeGroupPricingRows(nextRows, userUsableGroups)
      onChange('GroupRatio', serialized.GroupRatio)
      onChange('UserUsableGroups', serialized.UserUsableGroups)
    },
    [onChange, userUsableGroups]
  )

  const updateRow = useCallback(
    (
      id: string,
      field: Exclude<keyof GroupPricingRow, 'id'>,
      value: string
    ) => {
      emitRows(
        rows.map((row) => (row.id === id ? { ...row, [field]: value } : row))
      )
    },
    [emitRows, rows]
  )

  const verification = useSecureVerification()

  const createMutation = useMutation({
    mutationFn: async () => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.pricing_policy',
        context: { action: 'group_create' },
        title: t('Confirm it is you'),
        description: t('Creating a group requires a fresh verification.'),
      })
      if (!proof?.proof_token) return null
      return createAdminGroup(
        { name: t('New group'), desc: '' },
        proof.proof_token
      )
    },
    onSuccess: async (created) => {
      if (!created) return
      setSearch('')
      emitRows([
        { id: created.id, ratio: '1', description: '' },
        ...rows.filter((row) => row.id !== created.id),
      ])
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: adminGroupsQueryKey }),
        queryClient.invalidateQueries({ queryKey: groupDisplayQueryKey }),
        queryClient.invalidateQueries({ queryKey: ['system-options'] }),
        queryClient.invalidateQueries({ queryKey: ['groups'] }),
        queryClient.invalidateQueries({ queryKey: ['user-groups'] }),
      ])
      setEditing(created)
      toast.success(t('Group created with default ratio 1.'))
    },
    onError: (error) => handleServerError(error),
  })

  const deleteMutation = useMutation({
    mutationFn: async (id: string) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.pricing_policy',
        context: { action: 'group_delete' },
        title: t('Confirm it is you'),
        description: t('Deleting a group requires a fresh verification.'),
      })
      if (!proof?.proof_token) return false
      await deleteAdminGroup(id, proof.proof_token)
      return true
    },
    onSuccess: async (deleted) => {
      if (!deleted) return
      setDeleting(null)
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: adminGroupsQueryKey }),
        queryClient.invalidateQueries({ queryKey: groupDisplayQueryKey }),
        queryClient.invalidateQueries({ queryKey: ['system-options'] }),
        queryClient.invalidateQueries({ queryKey: ['groups'] }),
        queryClient.invalidateQueries({ queryKey: ['user-groups'] }),
        queryClient.invalidateQueries({ queryKey: ['pricing'] }),
        queryClient.invalidateQueries({ queryKey: ['channels'] }),
      ])
      toast.success(t('Group deleted'))
    },
    onError: (error) => handleServerError(error),
  })

  const query = search.trim().toLowerCase()
  const visibleRows = rows.filter(
    (row) =>
      !query ||
      row.id.toLowerCase().includes(query) ||
      display.name(row.id).toLowerCase().includes(query) ||
      row.description.toLowerCase().includes(query)
  )

  const refsText = (id: string) => {
    const refs = adminById.get(id)?.refs
    if (!refs) return '-'
    return t(
      '{{users}} users · {{tokens}} keys · {{channels}} channels · {{sites}} sites',
      {
        users: formatNumber(refs.users, locale),
        tokens: formatNumber(refs.tokens, locale),
        channels: formatNumber(refs.channels, locale),
        sites: formatNumber(refs.sites ?? 0, locale),
      }
    )
  }

  const isLastGroup = rows.length <= 1
  const deletingRefs = deleting?.refs
  const deletingTotalRefs = deletingRefs
    ? deletingRefs.users +
      deletingRefs.tokens +
      deletingRefs.channels +
      (deletingRefs.sites ?? 0)
    : 0

  return (
    <ContentSection
      title={t('Pricing groups')}
      description={t(
        'Each group has a fixed ID. Rename it in any language without affecting users or keys. Any group can be migrated or deleted as long as at least one active group remains.'
      )}
      actions={
        <Button
          variant='brand'
          onClick={() => createMutation.mutate()}
          size='sm'
          disabled={createMutation.isPending || adminQuery.isError}
        >
          <Plus className='mr-2 h-4 w-4' />
          {t('Add group')}
        </Button>
      }
    >
      {adminQuery.isError ? (
        <ErrorState onRetry={() => void adminQuery.refetch()} />
      ) : (
        <div className='flex min-w-0 flex-col gap-4'>
          <InputGroup className='max-w-sm'>
            <InputGroupAddon>
              <Search aria-hidden='true' />
            </InputGroupAddon>
            <InputGroupInput
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              aria-label={t('Search groups by name or description')}
              placeholder={t('Search groups by name or description')}
            />
            {search && (
              <InputGroupAddon align='inline-end'>
                <InputGroupButton
                  size='icon-xs'
                  aria-label={t('Clear search')}
                  onClick={() => setSearch('')}
                >
                  <X aria-hidden='true' />
                </InputGroupButton>
              </InputGroupAddon>
            )}
          </InputGroup>
          <StaticDataTable
            tableClassName='min-w-[860px]'
            tableProps={{ 'aria-label': t('Pricing groups') }}
            data={visibleRows}
            getRowKey={(row) => row.id}
            emptyClassName='text-muted-foreground h-20 text-sm'
            emptyContent={
              <EmptyState
                className='min-h-40'
                title={
                  query
                    ? t('No results found')
                    : t('No groups yet. Add a group to get started.')
                }
                action={
                  query ? (
                    <Button
                      variant='outline'
                      size='sm'
                      onClick={() => setSearch('')}
                    >
                      {t('Clear search')}
                    </Button>
                  ) : undefined
                }
              />
            }
            columns={[
              {
                id: 'group',
                header: t('Group name'),
                className: 'min-w-40',
                cell: (row) => {
                  const admin = adminById.get(row.id)
                  return (
                    <Button
                      variant='ghost'
                      size='sm'
                      className='h-auto justify-start gap-2 px-2 font-normal'
                      disabled={!admin}
                      aria-label={t('Edit names of {{group}}', {
                        group: display.name(row.id),
                      })}
                      onClick={() => admin && setEditing(admin)}
                    >
                      <span className='truncate'>{display.name(row.id)}</span>
                      <Pencil className='h-3 w-3 shrink-0' aria-hidden='true' />
                    </Button>
                  )
                },
              },
              {
                id: 'ratio',
                header: t('Ratio'),
                className: 'w-28 min-w-28',
                cell: (row) => (
                  <Input
                    type='number'
                    min={0}
                    step={0.0001}
                    className='w-24 min-w-24 tabular-nums'
                    value={row.ratio}
                    aria-label={t('Ratio')}
                    onChange={(event) =>
                      updateRow(row.id, 'ratio', event.target.value)
                    }
                  />
                ),
              },
              {
                id: 'description',
                header: t('Description'),
                className: 'min-w-48',
                cell: (row) => (
                  <Input
                    className='min-w-44'
                    value={row.description}
                    aria-label={t('Group description')}
                    placeholder={t('Group description')}
                    onChange={(event) =>
                      updateRow(row.id, 'description', event.target.value)
                    }
                  />
                ),
              },
              {
                id: 'refs',
                header: t('In use'),
                className: 'min-w-44',
                cell: (row) => (
                  <span
                    className='text-muted-foreground text-xs'
                    data-testid='group-refs'
                  >
                    {refsText(row.id)}
                  </span>
                ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right',
                cell: (row) => {
                  const admin = adminById.get(row.id)
                  return (
                    <div className='flex justify-end gap-1'>
                      <Button
                        variant='ghost'
                        size='sm'
                        onClick={() => props.onShowDetail(row.id)}
                        aria-label={t('Details')}
                      >
                        <Info className='h-4 w-4' />
                      </Button>
                      <Button
                        variant='ghost'
                        size='sm'
                        disabled={!admin}
                        onClick={() => admin && setMigrating(admin)}
                        aria-label={t('Migrate group')}
                      >
                        <ArrowRightLeft className='h-4 w-4' />
                      </Button>
                      <Button
                        variant='ghost'
                        size='sm'
                        disabled={isLastGroup}
                        onClick={() =>
                          setDeleting({ id: row.id, refs: admin?.refs })
                        }
                        aria-label={t('Delete group')}
                        title={
                          isLastGroup
                            ? t('At least one active group must remain')
                            : undefined
                        }
                      >
                        <Trash2 className='h-4 w-4' />
                      </Button>
                    </div>
                  )
                },
              },
            ]}
          />
        </div>
      )}
      <GroupTextDialog
        group={editing}
        onOpenChange={(open) => {
          if (!open) {
            setEditing(null)
            void Promise.all([
              queryClient.invalidateQueries({ queryKey: ['groups'] }),
              queryClient.invalidateQueries({ queryKey: ['user-groups'] }),
            ])
          }
        }}
      />
      <GroupMigrateDialog
        group={migrating}
        groups={adminGroups}
        onOpenChange={(open) => {
          if (!open) {
            setMigrating(null)
            void Promise.all([
              queryClient.invalidateQueries({ queryKey: ['groups'] }),
              queryClient.invalidateQueries({ queryKey: ['user-groups'] }),
            ])
          }
        }}
      />
      <ConfirmDialog
        open={deleting !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !deleteMutation.isPending && !verification.isActive) {
            setDeleting(null)
          }
        }}
        title={t('Delete group')}
        desc={t(
          'Delete {{group}}? Legacy user group bindings will be cleared, associated channels and subsite authorizations will be cleaned up, and existing API keys will keep their original group name without being silently rebound. Historical logs will still show its name.',
          { group: deleting ? display.name(deleting.id) : '' }
        )}
        confirmText={t('Delete')}
        destructive
        isLoading={deleteMutation.isPending || verification.isActive}
        handleConfirm={() => deleting && deleteMutation.mutate(deleting.id)}
      >
        {deletingRefs && deletingTotalRefs > 0 && (
          <div className='border-destructive/30 bg-destructive/5 space-y-1.5 rounded-lg border p-3 text-xs'>
            <p className='text-destructive font-medium'>
              {t('Impact of deleting this group:')}
            </p>
            <ul className='text-muted-foreground list-disc space-y-1 pl-4'>
              {deletingRefs.channels > 0 && (
                <li>
                  {t(
                    '{{count}} channels will have this group detached; channels with no remaining groups will be automatically disabled.',
                    { count: formatNumber(deletingRefs.channels, locale) }
                  )}
                </li>
              )}
              {deletingRefs.users > 0 && (
                <li>
                  {t(
                    '{{count}} legacy users currently bound to this group will have their group binding cleared.',
                    { count: formatNumber(deletingRefs.users, locale) }
                  )}
                </li>
              )}
              {deletingRefs.tokens > 0 && (
                <li>
                  {t(
                    '{{count}} existing API keys will keep their original group name without being silently rebound.',
                    { count: formatNumber(deletingRefs.tokens, locale) }
                  )}
                </li>
              )}
              {(deletingRefs.sites ?? 0) > 0 && (
                <li>
                  {t(
                    '{{count}} subsites will have this group removed from their authorized groups.',
                    { count: formatNumber(deletingRefs.sites ?? 0, locale) }
                  )}
                </li>
              )}
            </ul>
          </div>
        )}
      </ConfirmDialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </ContentSection>
  )
}
