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
import { HelpCircle, Save } from 'lucide-react'
import { memo, useState } from 'react'
import { useWatch, type UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'

import { SettingsPageActionsPortal } from '../components/settings-page-context'
import { validGroupRatio, type GroupFormValues } from './group-pricing-rows'
import { GroupRatioVisualEditor } from './group-ratio-visual-editor'

type GroupRatioFormProps = {
  form: UseFormReturn<GroupFormValues>
  onSave: (values: GroupFormValues) => Promise<void>
  isSaving: boolean
  conflict: boolean
}

export const GroupRatioForm = memo(function GroupRatioForm({
  form,
  onSave,
  isSaving,
  conflict,
}: GroupRatioFormProps) {
  const { t } = useTranslation()
  const rows = useWatch({ control: form.control, name: 'rows' })
  const invalid = rows.some((row) => !validGroupRatio(row.ratio))
  const [guideOpen, setGuideOpen] = useState(false)

  return (
    <div className='flex flex-col gap-6'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <p className='text-dim max-w-[80ch] text-[13px] leading-relaxed'>
          {t('Manage pricing ratios and descriptions for your groups.')}
        </p>
        <div className='flex shrink-0 gap-2'>
          <Button
            variant='outline'
            size='sm'
            onClick={() => setGuideOpen(true)}
          >
            <HelpCircle className='mr-2 h-4 w-4' />
            {t('Usage guide')}
          </Button>
        </div>
      </div>

      <GroupPricingGuide open={guideOpen} onOpenChange={setGuideOpen} />

      <Form {...form}>
        <SettingsPageActionsPortal>
          <Button
            variant='brand'
            type='button'
            size='sm'
            onClick={form.handleSubmit(onSave)}
            disabled={isSaving || invalid || conflict}
          >
            <Save data-icon='inline-start' />
            {isSaving ? t('Saving...') : t('Save group settings')}
          </Button>
        </SettingsPageActionsPortal>
        {invalid && (
          <p role='alert' className='text-destructive text-sm'>
            {t(
              'Enter a valid multiplier for every group. Use 0 only for free pricing.'
            )}
          </p>
        )}
        <GroupRatioVisualEditor
          rows={rows}
          disabled={isSaving || conflict}
          onChange={(next) =>
            form.setValue('rows', next, { shouldDirty: true })
          }
        />
      </Form>
    </div>
  )
})

type GroupPricingGuideProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
}

function GuideCodeBlock({ children }: { children: string }) {
  return (
    <pre className='bg-muted/60 overflow-x-auto rounded-lg border px-3 py-2 text-xs leading-6 whitespace-pre-wrap'>
      {children}
    </pre>
  )
}

function GroupPricingGuide({ open, onOpenChange }: GroupPricingGuideProps) {
  const { t } = useTranslation()

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side='right'
        className={sideDrawerContentClassName('sm:max-w-2xl')}
      >
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>{t('Group pricing usage guide')}</SheetTitle>
          <SheetDescription>
            {t(
              'Use the pricing group table to manage each group ratio and description.'
            )}
          </SheetDescription>
        </SheetHeader>

        <div className={sideDrawerFormClassName('gap-5')}>
          <section className='space-y-3'>
            <h3 className='text-sm font-semibold'>
              {t('Pricing group example')}
            </h3>
            <p className='text-muted-foreground text-sm leading-6'>
              {t(
                'Use the pricing group table to manage each group ratio and description.'
              )}
            </p>
            <GuideCodeBlock>
              {`${t('Group name')}   ${t('Ratio')}   ${t('Description')}
standard     1.0     ${t('Standard price')}
premium      0.5     ${t('Premium plan, half price')}`}
            </GuideCodeBlock>
          </section>
        </div>
      </SheetContent>
    </Sheet>
  )
}
