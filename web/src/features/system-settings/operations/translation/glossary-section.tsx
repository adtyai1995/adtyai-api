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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ContentSection } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import type { GlossaryDraft, GlossaryTerm } from './api'

export function GlossarySection(props: {
  terms: GlossaryTerm[]
  draft: GlossaryDraft
  pending: boolean
  onDraftChange: (updater: (current: GlossaryDraft) => GlossaryDraft) => void
  onSaveTerm: () => void
  onCancelEdit: () => void
  onDeleteTerm: (id: number) => void
}) {
  const { t } = useTranslation()
  const [confirmDelete, setConfirmDelete] = useState<GlossaryTerm | null>(null)
  const isEditing =
    props.draft.id > 0 ||
    props.draft.source.trim() !== '' ||
    props.draft.target.trim() !== ''

  return (
    <ContentSection title={t('Glossary')} aria-label={t('Glossary')}>
      <div className='flex flex-col gap-4'>
        <div className='flex flex-wrap items-end gap-3'>
          <div className='flex w-full flex-col gap-1.5 sm:w-56'>
            <Label
              htmlFor='glossary-source'
              className='text-[13.5px] leading-snug font-semibold'
            >
              {t('Source term')}
            </Label>
            <Input
              id='glossary-source'
              value={props.draft.source}
              onChange={(event) =>
                props.onDraftChange((cur) => ({
                  ...cur,
                  source: event.target.value,
                }))
              }
            />
          </div>
          <div className='flex w-full flex-col gap-1.5 sm:w-56'>
            <Label
              htmlFor='glossary-target'
              className='text-[13.5px] leading-snug font-semibold'
            >
              {t('Target term')}
            </Label>
            <Input
              id='glossary-target'
              value={props.draft.target}
              onChange={(event) =>
                props.onDraftChange((cur) => ({
                  ...cur,
                  target: event.target.value,
                }))
              }
            />
          </div>
          <div className='flex w-32 flex-col gap-1.5'>
            <Label
              htmlFor='glossary-locale'
              className='text-[13.5px] leading-snug font-semibold'
            >
              {t('Glossary locale')}
            </Label>
            <NativeSelect
              id='glossary-locale'
              value={props.draft.locale}
              onChange={(event) =>
                props.onDraftChange((cur) => ({
                  ...cur,
                  locale: event.target.value,
                }))
              }
            >
              <NativeSelectOption value='en'>en</NativeSelectOption>
              <NativeSelectOption value='zh-CN'>zh-CN</NativeSelectOption>
            </NativeSelect>
          </div>
          <Button
            variant='brand'
            type='button'
            size='sm'
            disabled={
              props.pending ||
              props.draft.source.trim() === '' ||
              props.draft.target.trim() === ''
            }
            onClick={props.onSaveTerm}
          >
            {t('Save term')}
          </Button>
          {isEditing && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.pending}
              onClick={props.onCancelEdit}
            >
              {t('Cancel')}
            </Button>
          )}
        </div>
        {props.terms.length > 0 && (
          <div className='border-border bg-card divide-border divide-y overflow-hidden rounded-[14px] border text-sm'>
            {props.terms.map((term) => (
              <div
                key={term.id}
                className='flex flex-wrap items-center justify-between gap-2 px-5 py-3'
              >
                <span>
                  {term.source} → {term.target} ({term.locale})
                </span>
                <div className='flex gap-2'>
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={props.pending}
                    onClick={() =>
                      props.onDraftChange(() => ({
                        id: term.id,
                        source: term.source,
                        locale: term.locale,
                        target: term.target,
                      }))
                    }
                  >
                    {t('Edit term')}
                  </Button>
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={props.pending}
                    onClick={() => setConfirmDelete(term)}
                  >
                    {t('Delete term')}
                  </Button>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
      <ConfirmDialog
        open={confirmDelete !== null}
        onOpenChange={(open) => {
          if (!open && !props.pending) setConfirmDelete(null)
        }}
        title={t('Delete term')}
        desc={t('Delete glossary term {{source}} → {{target}}?', {
          source: confirmDelete?.source ?? '',
          target: confirmDelete?.target ?? '',
        })}
        confirmText={t('Delete')}
        destructive
        isLoading={props.pending}
        handleConfirm={() => {
          if (!confirmDelete) return
          const id = confirmDelete.id
          setConfirmDelete(null)
          props.onDeleteTerm(id)
        }}
      />
    </ContentSection>
  )
}
