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
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { CONTENT_LANG_LABELS, CONTENT_LANGS } from '@/lib/adty-lang'
import { handleServerError } from '@/lib/handle-server-error'

import {
  adminGroupsQueryKey,
  groupDisplayQueryKey,
  updateAdminGroup,
  type AdminGroup,
  type GroupTexts,
} from '../api'

type GroupTextDialogProps = {
  group: AdminGroup | null
  onOpenChange: (open: boolean) => void
}

function pickFormalGroupTexts(texts?: GroupTexts): GroupTexts {
  const next: GroupTexts = {}
  for (const lang of CONTENT_LANGS) {
    const value = texts?.[lang]
    if (value !== undefined) {
      next[lang] = value
    }
  }
  return next
}

/** Edits a group's display name and description in the formal content languages. */
export function GroupTextDialog(props: GroupTextDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [names, setNames] = useState<GroupTexts>({})
  const [descs, setDescs] = useState<GroupTexts>({})

  useEffect(() => {
    setNames(pickFormalGroupTexts(props.group?.names))
    setDescs(pickFormalGroupTexts(props.group?.descs))
  }, [props.group])

  const mutation = useMutation({
    mutationFn: async () => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.pricing_policy',
        context: { action: 'group_update' },
        title: t('Confirm it is you'),
        description: t(
          'Updating group settings requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return updateAdminGroup(
        props.group?.id ?? '',
        {
          names: pickFormalGroupTexts(names),
          descs: pickFormalGroupTexts(descs),
        },
        proof.proof_token
      )
    },
    onSuccess: async (updated) => {
      if (!updated) return
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: adminGroupsQueryKey }),
        queryClient.invalidateQueries({ queryKey: groupDisplayQueryKey }),
      ])
      toast.success(t('Group names saved'))
      props.onOpenChange(false)
    },
    onError: (error) => handleServerError(error),
  })

  const englishName = names.en?.trim() ?? ''

  return (
    <>
      <Dialog
        open={props.group !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (mutation.isPending || verification.isActive) return
          props.onOpenChange(open)
        }}
        title={t('Edit group names')}
        description={t(
          'Users see the group name in their language, or English when it is empty.'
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
                props.onOpenChange(false)
              }}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              variant='brand'
              onClick={() => mutation.mutate()}
              disabled={!englishName || mutation.isPending}
            >
              {mutation.isPending ? t('Saving...') : t('Save')}
            </Button>
          </>
        }
      >
        <Tabs defaultValue='en' className='gap-4'>
          <div className='overflow-x-auto pb-1'>
            <TabsList className='w-full min-w-max'>
              {CONTENT_LANGS.map((lang) => (
                <TabsTrigger key={lang} value={lang} className='px-2'>
                  {CONTENT_LANG_LABELS[lang]}
                </TabsTrigger>
              ))}
            </TabsList>
          </div>
          {CONTENT_LANGS.map((lang) => (
            <TabsContent key={lang} value={lang} className='space-y-4'>
              <div className='space-y-2'>
                <Label htmlFor={`group-name-${lang}`}>
                  {lang === 'en'
                    ? t('Display name (required)')
                    : t('Display name')}
                </Label>
                <Input
                  id={`group-name-${lang}`}
                  value={names[lang] ?? ''}
                  aria-invalid={lang === 'en' && !englishName}
                  onChange={(event) =>
                    setNames((prev) => ({
                      ...prev,
                      [lang]: event.target.value,
                    }))
                  }
                />
              </div>
              <div className='space-y-2'>
                <Label htmlFor={`group-desc-${lang}`}>{t('Description')}</Label>
                <Input
                  id={`group-desc-${lang}`}
                  value={descs[lang] ?? ''}
                  onChange={(event) =>
                    setDescs((prev) => ({
                      ...prev,
                      [lang]: event.target.value,
                    }))
                  }
                />
              </div>
            </TabsContent>
          ))}
        </Tabs>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
