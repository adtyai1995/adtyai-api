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
import { useTranslation } from 'react-i18next'

import { ContentSection } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

import { translationTaskStatusLabel, type TranslationTask } from './api'

export function TranslationTasksSection(props: {
  tasks: TranslationTask[]
  pending: boolean
  editingTaskKey: string
  editingEnglish: string
  onRetryTask: (objectKey: string, version: number) => void
  onSelectEditTask: (task: TranslationTask) => void
  onEditingEnglishChange: (value: string) => void
  onSaveManualTranslation: () => void
  onCancelEdit: () => void
}) {
  const { t } = useTranslation()

  return (
    <ContentSection
      title={t('Translation tasks')}
      aria-label={t('Translation tasks')}
    >
      <div className='border-border bg-card divide-border divide-y overflow-hidden rounded-[14px] border text-sm'>
        {props.tasks.map((task) => (
          <div
            key={`${task.object_key}-${task.version}`}
            className='flex flex-col gap-2 px-5 py-4'
          >
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <span className='font-mono text-xs'>
                {task.object_key} (v{task.version}) ·{' '}
                {translationTaskStatusLabel(task.status, t)}
              </span>
              <div className='flex flex-wrap gap-2'>
                {task.status === 'failed' && (
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={props.pending}
                    onClick={() =>
                      props.onRetryTask(task.object_key, task.version)
                    }
                  >
                    {t('Retry task')}
                  </Button>
                )}
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={props.pending}
                  onClick={() => props.onSelectEditTask(task)}
                >
                  {t('Edit translation')}
                </Button>
              </div>
            </div>
            <p className='text-dim text-xs'>{task.source}</p>
            {task.english && <p className='text-xs'>{task.english}</p>}
          </div>
        ))}
        {props.editingTaskKey && (
          <div className='bg-muted/30 flex flex-col gap-3 px-5 py-4'>
            <Label
              htmlFor='translator-manual-english'
              className='text-[13.5px] leading-snug font-semibold'
            >
              {t('Manual English override')} ({props.editingTaskKey})
            </Label>
            <Textarea
              id='translator-manual-english'
              value={props.editingEnglish}
              onChange={(event) =>
                props.onEditingEnglishChange(event.target.value)
              }
            />
            <div className='flex flex-wrap items-center justify-start gap-2'>
              <Button
                variant='brand'
                type='button'
                size='sm'
                disabled={props.pending || props.editingEnglish.trim() === ''}
                onClick={props.onSaveManualTranslation}
              >
                {t('Save translation')}
              </Button>
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={props.pending}
                onClick={props.onCancelEdit}
              >
                {t('Cancel')}
              </Button>
            </div>
          </div>
        )}
      </div>
    </ContentSection>
  )
}
