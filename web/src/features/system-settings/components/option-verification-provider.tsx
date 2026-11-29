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
import { useCallback, useContext, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'

import { OptionVerificationContext } from '../hooks/option-verification-context'

type SystemOptionVerificationProviderProps = {
  children: ReactNode
}

function SystemOptionVerificationHost(
  props: SystemOptionVerificationProviderProps
) {
  const { t } = useTranslation()
  const verification = useSecureVerification()

  const { requestVerification } = verification

  const requestOptionVerification = useCallback(
    (key: string) => {
      const trimmedKey = key.trim()
      return requestVerification({
        scope: 'option.security.update',
        context: { key: trimmedKey },
        title: t('Confirm it is you'),
        description: t(
          'Updating "{{key}}" affects security boundaries and requires fresh verification.',
          { key: trimmedKey }
        ),
      })
    },
    [requestVerification, t]
  )

  const value = useMemo(
    () => ({ requestOptionVerification }),
    [requestOptionVerification]
  )

  return (
    <OptionVerificationContext.Provider value={value}>
      {props.children}
      <SecureVerificationDialog {...verification.dialogProps} />
    </OptionVerificationContext.Provider>
  )
}

/**
 * Provides a shared step-up verification host for security-boundary option writes.
 * Nested instances reuse the nearest parent host so only one dialog mounts.
 */
export function SystemOptionVerificationProvider(
  props: SystemOptionVerificationProviderProps
) {
  const existing = useContext(OptionVerificationContext)
  if (existing) {
    return props.children
  }
  return (
    <SystemOptionVerificationHost>
      {props.children}
    </SystemOptionVerificationHost>
  )
}
