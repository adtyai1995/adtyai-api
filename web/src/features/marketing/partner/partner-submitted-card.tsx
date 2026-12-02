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
import { CheckCircle2, ExternalLink, Send } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'

import type { PartnerLeadResult } from './api'
import { resolveTelegramContact } from './partner-utils'

/** Confirmation view after submitting a reseller site application. */
export function PartnerSubmittedCard(props: {
  result: PartnerLeadResult
  submittedEmail: string
  onSubmitAnother: () => void
}) {
  const { t } = useTranslation()
  const telegramContact = resolveTelegramContact(props.result.contact_telegram)

  return (
    <Card>
      <CardHeader className='space-y-3'>
        <div className='flex items-center gap-3'>
          <div className='bg-success/10 text-success flex size-10 shrink-0 items-center justify-center rounded-full'>
            <CheckCircle2 className='size-5' aria-hidden='true' />
          </div>
          <div className='space-y-1'>
            <CardTitle className='text-xl'>
              {t('Partner Application Submitted')}
            </CardTitle>
            <CardDescription className='leading-relaxed'>
              {props.submittedEmail
                ? t(
                    'Your reseller site application (#{{id}}) has been submitted and is pending administrator review. The review result will be sent to {{email}}.',
                    { id: props.result.id, email: props.submittedEmail }
                  )
                : t(
                    'Your reseller site application (#{{id}}) has been submitted and is pending administrator review.',
                    { id: props.result.id }
                  )}
            </CardDescription>
          </div>
        </div>
      </CardHeader>
      <CardContent className='space-y-6'>
        {telegramContact && (
          <div className='border-primary/25 bg-primary/5 space-y-4 rounded-xl border p-5'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <div className='flex items-center gap-2'>
                <Send
                  className='text-primary size-4 shrink-0'
                  aria-hidden='true'
                />
                <h2 className='text-base font-semibold'>
                  {t('Official Partnership Telegram')}
                </h2>
              </div>
              <Badge variant='secondary'>{t('Faster Onboarding')}</Badge>
            </div>
            <p className='text-muted-foreground text-sm leading-relaxed'>
              {t(
                'Reach out directly to our partnership team on Telegram and share application #{{id}} for faster review.',
                { id: props.result.id }
              )}
            </p>
            <div className='bg-background border-border flex flex-wrap items-center justify-between gap-3 rounded-lg border px-3.5 py-2.5'>
              <div className='min-w-0 space-y-0.5'>
                <a
                  href={telegramContact.href}
                  target='_blank'
                  rel='noopener noreferrer'
                  className='text-primary block truncate text-sm font-medium hover:underline'
                >
                  {telegramContact.display}
                </a>
                {telegramContact.display !== telegramContact.href && (
                  <p className='text-muted-foreground truncate text-xs'>
                    {telegramContact.href}
                  </p>
                )}
              </div>
              <CopyButton
                value={telegramContact.copyValue}
                variant='outline'
                size='sm'
                aria-label={t('Copy Telegram contact')}
              >
                {t('Copy')}
              </CopyButton>
            </div>
            <div className='flex flex-wrap items-center gap-3'>
              <Button
                variant='brand'
                size='lg'
                className='w-full sm:w-auto'
                render={
                  <a
                    href={telegramContact.href}
                    target='_blank'
                    rel='noopener noreferrer'
                  />
                }
              >
                <Send className='size-4' aria-hidden='true' />
                {t('Contact on Telegram')}
                <ExternalLink className='size-3.5' aria-hidden='true' />
              </Button>
            </div>
          </div>
        )}

        <div className='flex flex-wrap items-center justify-between gap-3 border-t pt-4'>
          <p className='text-muted-foreground text-xs'>
            {t('Application Reference: #{{id}}', {
              id: props.result.id,
            })}
          </p>
          <Button
            type='button'
            variant='outline'
            onClick={props.onSubmitAnother}
          >
            {t('Submit Another Application')}
          </Button>
        </div>
      </CardContent>
    </Card>
  )
}
