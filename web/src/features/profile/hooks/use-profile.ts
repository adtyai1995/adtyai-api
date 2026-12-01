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
import i18next from 'i18next'
import { useCallback, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'

import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import { getUserProfile, updateUserProfile, updateUserSettings } from '../api'
import type {
  UserProfile,
  UpdateUserRequest,
  UpdateUserSettingsRequest,
} from '../types'

// ============================================================================
// Profile Hook
// ============================================================================

export function useProfile() {
  const userId = useAuthStore((s) => s.auth.user?.id)
  const [profile, setProfile] = useState<UserProfile | null>(null)
  const [loading, setLoading] = useState(true)
  const [updating, setUpdating] = useState(false)
  const requestIdRef = useRef(0)

  // Fetch user profile (with optional silent mode)
  const fetchProfile = useCallback(
    async (silent = false) => {
      const requestId = ++requestIdRef.current
      if (!userId) {
        setProfile(null)
        setLoading(false)
        return
      }
      try {
        if (!silent) {
          setLoading(true)
        }
        const response = await getUserProfile()
        if (requestIdRef.current !== requestId) return

        if (response.success && response.data) {
          const nextProfile = response.data
          setProfile(nextProfile)
          const { user: currentUser, setUser } = useAuthStore.getState().auth
          if (currentUser && currentUser.id === nextProfile.id) {
            const nextMustChange =
              nextProfile.must_change_password ??
              currentUser.must_change_password
            const nextRebind =
              nextProfile.twofa_rebind_required ??
              currentUser.twofa_rebind_required
            const nextHasPassword =
              nextProfile.has_password ?? currentUser.has_password
            const nextSiteOwner =
              nextProfile.adty_site_owner ?? currentUser.adty_site_owner
            const nextArchivedOwner =
              nextProfile.adty_archived_site_owner ??
              currentUser.adty_archived_site_owner
            if (
              nextMustChange !== currentUser.must_change_password ||
              nextRebind !== currentUser.twofa_rebind_required ||
              nextHasPassword !== currentUser.has_password ||
              nextSiteOwner !== currentUser.adty_site_owner ||
              nextArchivedOwner !== currentUser.adty_archived_site_owner
            ) {
              setUser({
                ...currentUser,
                must_change_password: nextMustChange,
                twofa_rebind_required: nextRebind,
                has_password: nextHasPassword,
                adty_site_owner: nextSiteOwner,
                adty_archived_site_owner: nextArchivedOwner,
              })
            }
          }
        } else if (!silent) {
          handleServerError(response, i18next.t('Failed to load profile'))
        }
      } catch (error) {
        if (requestIdRef.current !== requestId) return
        if (!silent) {
          handleServerError(error, i18next.t('Failed to load profile'))
        }
      } finally {
        if (!silent && requestIdRef.current === requestId) {
          setLoading(false)
        }
      }
    },
    [userId]
  )

  // Refresh profile silently (without loading state)
  const refreshProfile = useCallback(async () => {
    await fetchProfile(true)
  }, [fetchProfile])

  // Update user profile
  const updateProfile = useCallback(
    async (data: UpdateUserRequest): Promise<boolean> => {
      try {
        setUpdating(true)
        const response = await updateUserProfile(data)

        if (response.success) {
          toast.success(i18next.t('Profile updated successfully'))
          await refreshProfile() // Refresh profile silently
          return true
        }

        handleServerError(response, i18next.t('Failed to update profile'))
        return false
      } catch (error) {
        handleServerError(error, i18next.t('Failed to update profile'))
        return false
      } finally {
        setUpdating(false)
      }
    },
    [refreshProfile]
  )

  // Update user settings
  const updateSettings = useCallback(
    async (data: UpdateUserSettingsRequest): Promise<boolean> => {
      try {
        setUpdating(true)
        const response = await updateUserSettings(data)

        if (response.success) {
          toast.success(i18next.t('Settings updated successfully'))
          await refreshProfile() // Refresh profile silently
          return true
        }

        handleServerError(response, i18next.t('Failed to update settings'))
        return false
      } catch (error) {
        handleServerError(error, i18next.t('Failed to update settings'))
        return false
      } finally {
        setUpdating(false)
      }
    },
    [refreshProfile]
  )

  // Initial fetch & reset on user switch
  useEffect(() => {
    setProfile(null)
    void fetchProfile()
    return () => {
      requestIdRef.current += 1
    }
  }, [fetchProfile])

  return {
    profile,
    loading,
    updating,
    fetchProfile,
    refreshProfile,
    updateProfile,
    updateSettings,
  }
}
