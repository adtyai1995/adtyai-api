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
import { Link, useNavigate, useRouterState } from '@tanstack/react-router'
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useState,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { LanguageSwitcher } from '@/components/language-switcher'
import { NotificationPopover } from '@/components/notification-popover'
import { ThemeSwitch } from '@/components/theme-switch'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { useNotifications } from '@/hooks/use-notifications'
import { useSystemConfig } from '@/hooks/use-system-config'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'
import { DEFAULT_LOGO } from '@/lib/constants'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { defaultTopNavLinks } from '../config/top-nav.config'
import type { TopNavLink } from '../types'
import { HeaderLogo } from './header-logo'

const LazyProfileDropdown = lazy(() =>
  import('@/components/profile-dropdown').then((module) => ({
    default: module.ProfileDropdown,
  }))
)

const AUTH_PROMPT_SECONDS = 5

type AuthPromptTarget = {
  title: string
  href: string
}

export interface PublicHeaderProps {
  navLinks?: TopNavLink[]
  mobileLinks?: TopNavLink[]
  navContent?: React.ReactNode
  showThemeSwitch?: boolean
  showLanguageSwitcher?: boolean
  logo?: React.ReactNode
  siteName?: string
  homeUrl?: string
  leftContent?: React.ReactNode
  rightContent?: React.ReactNode
  showNavigation?: boolean
  showAuthButtons?: boolean
  showNotifications?: boolean
  className?: string
}

export function PublicHeader(props: PublicHeaderProps) {
  const {
    navLinks = defaultTopNavLinks,
    showThemeSwitch = true,
    showLanguageSwitcher = true,
    logo: customLogo,
    siteName: customSiteName,
    homeUrl = '/',
    showAuthButtons = true,
    showNotifications: notificationsRequested = true,
  } = props

  const { t } = useTranslation()
  const navigate = useNavigate()
  const [scrolled, setScrolled] = useState(false)
  const [mobileOpen, setMobileOpen] = useState(false)
  const [desktopNotificationsOpen, setDesktopNotificationsOpen] =
    useState(false)
  const [mobileNotificationsOpen, setMobileNotificationsOpen] = useState(false)
  const [authPromptTarget, setAuthPromptTarget] =
    useState<AuthPromptTarget | null>(null)
  const [authPromptSecondsLeft, setAuthPromptSecondsLeft] =
    useState(AUTH_PROMPT_SECONDS)
  const user = useAuthStore((state) => state.auth.user)
  const {
    systemName,
    logo: systemLogo,
    loading,
    logoLoaded,
  } = useSystemConfig()
  const dynamicLinks = useTopNavLinks()
  const notifications = useNotifications()
  const showNotifications = notificationsRequested && notifications.available
  const routerState = useRouterState()
  const pathname = routerState.location.pathname
  // Keep the server-rendered brand visible while /api/status refreshes.
  const [prerenderedBrand] = useState(
    () =>
      typeof document !== 'undefined' &&
      !!document.querySelector('#adty-prerender header')
  )
  const loadingBrand = loading && !prerenderedBrand

  const isAuthenticated = !!user

  useEffect(() => {
    if (isAuthenticated) {
      void import('@/i18n/config')
        .then((module) => module.loadConsoleLanguagePack())
        .catch(() => {})
    }
  }, [isAuthenticated])
  const displaySiteName = customSiteName || systemName
  const links = dynamicLinks.length > 0 ? dynamicLinks : navLinks

  // The bundled ADTY artwork already contains the wordmark, so the site name is
  // only rendered as text when no logo artwork exists at all.
  const hasSystemLogo = Boolean(systemLogo)
  let logoContent: ReactNode = hasSystemLogo ? (
    <HeaderLogo
      src={systemLogo}
      darkSrc={systemLogo === DEFAULT_LOGO ? '/logo-dark.png' : undefined}
      loading={loadingBrand}
      logoLoaded={logoLoaded || prerenderedBrand}
    />
  ) : null
  if (customLogo) logoContent = customLogo
  if (loadingBrand) logoContent = <Skeleton className='h-7 w-28 rounded-md' />

  let authContent = (
    <Button
      size='sm'
      className='h-9 rounded-full px-5 text-sm font-semibold'
      render={<Link to='/sign-in' />}
    >
      {t('Sign in')}
    </Button>
  )
  if (isAuthenticated) {
    authContent = (
      <Suspense fallback={<Skeleton className='size-9 rounded-full' />}>
        <LazyProfileDropdown />
      </Suspense>
    )
  }
  if (loading) authContent = <Skeleton className='h-9 w-20 rounded-full' />

  useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 20)
    onScroll()
    window.addEventListener('scroll', onScroll, { passive: true })
    return () => window.removeEventListener('scroll', onScroll)
  }, [])

  useEffect(() => {
    document.body.style.overflow = mobileOpen ? 'hidden' : ''
    return () => {
      document.body.style.overflow = ''
    }
  }, [mobileOpen])

  useEffect(() => {
    if (!authPromptTarget) return

    const intervalId = window.setInterval(() => {
      setAuthPromptSecondsLeft((seconds) => Math.max(seconds - 1, 0))
    }, 1000)

    const timeoutId = window.setTimeout(() => {
      const redirect = authPromptTarget.href
      setAuthPromptTarget(null)
      navigate({ to: '/sign-in', search: { redirect } })
    }, AUTH_PROMPT_SECONDS * 1000)

    return () => {
      window.clearInterval(intervalId)
      window.clearTimeout(timeoutId)
    }
  }, [authPromptTarget, navigate])

  const closeAuthPrompt = useCallback(() => {
    setAuthPromptTarget(null)
    setAuthPromptSecondsLeft(AUTH_PROMPT_SECONDS)
  }, [])

  const navigateToSignIn = useCallback(() => {
    const redirect = authPromptTarget?.href || '/'
    setAuthPromptTarget(null)
    navigate({ to: '/sign-in', search: { redirect } })
  }, [authPromptTarget?.href, navigate])

  const handleNavLinkClick = useCallback(
    (
      event: React.MouseEvent<HTMLAnchorElement>,
      link: TopNavLink,
      closeMobile = false
    ) => {
      if (link.disabled) {
        event.preventDefault()
        return
      }

      if (link.requiresAuth) {
        event.preventDefault()
        if (closeMobile) {
          setMobileOpen(false)
        }
        setAuthPromptSecondsLeft(AUTH_PROMPT_SECONDS)
        setAuthPromptTarget({
          title: t(link.title),
          href: link.href,
        })
        return
      }

      if (closeMobile) {
        setMobileOpen(false)
      }
    },
    [t]
  )

  return (
    <>
      <header className='pointer-events-none fixed inset-x-0 top-0 z-50'>
        <div
          className={cn(
            'pointer-events-auto mx-auto transition-all duration-700 ease-[cubic-bezier(0.16,1,0.3,1)]',
            scrolled
              ? 'max-w-[82rem] px-3 pt-3'
              : 'max-w-[82rem] px-4 pt-2 md:px-6'
          )}
        >
          <nav
            className={cn(
              'flex items-center justify-between gap-2 transition-all duration-700 ease-[cubic-bezier(0.16,1,0.3,1)]',
              scrolled
                ? 'bg-background/85 ring-border h-14 rounded-full pr-2 pl-5 shadow-[0_12px_32px_-16px_rgba(11,18,32,0.22)] ring-1 backdrop-blur-xl dark:shadow-[0_12px_32px_-16px_rgba(0,0,0,0.6)]'
                : 'h-16 px-2'
            )}
          >
            {/* Logo */}
            <div className='@container/system-brand flex min-w-0 flex-1 items-center gap-1 lg:min-w-36'>
              <Link
                to={homeUrl}
                aria-label={displaySiteName}
                title={displaySiteName}
                className='group flex min-w-0 items-center gap-2.5'
              >
                <div className='flex h-7 shrink-0 items-center justify-center transition-all duration-300 group-hover:scale-105'>
                  {logoContent}
                </div>
                {!hasSystemLogo && !customLogo && (
                  <span className='max-w-48 truncate text-sm font-semibold tracking-tight'>
                    {loadingBrand ? (
                      <Skeleton className='h-4 w-16' />
                    ) : (
                      displaySiteName
                    )}
                  </span>
                )}
              </Link>
            </div>

            {/* Desktop nav */}
            <div className='hidden min-w-0 shrink-0 items-center gap-0.5 lg:flex'>
              {links.map((link) => {
                const isActive = pathname === link.href
                if (link.external || link.reloadDocument) {
                  return (
                    <a
                      key={link.id}
                      href={link.href}
                      title={t(link.title)}
                      target={link.external ? '_blank' : undefined}
                      rel={link.external ? 'noopener noreferrer' : undefined}
                      aria-disabled={link.disabled}
                      tabIndex={link.disabled ? -1 : undefined}
                      onClick={(event) => handleNavLinkClick(event, link)}
                      className={cn(
                        'text-foreground/70 hover:text-foreground shrink-0 whitespace-nowrap rounded-full px-3.5 py-1.5 text-[15px] font-medium transition-colors duration-200',
                        link.disabled && 'pointer-events-none opacity-50'
                      )}
                    >
                      {t(link.title)}
                    </a>
                  )
                }
                return (
                  <Link
                    key={link.id}
                    to={link.href}
                    title={t(link.title)}
                    disabled={link.disabled}
                    onClick={(event) => handleNavLinkClick(event, link)}
                    className={cn(
                      'shrink-0 whitespace-nowrap rounded-full px-3.5 py-1.5 text-[15px] font-medium transition-colors duration-200',
                      isActive
                        ? 'text-primary font-semibold'
                        : 'text-foreground/70 hover:text-foreground',
                      link.disabled && 'pointer-events-none opacity-50'
                    )}
                  >
                    {t(link.title)}
                  </Link>
                )
              })}

              {(showLanguageSwitcher ||
                showThemeSwitch ||
                showNotifications) && (
                <div className='bg-border/40 mx-2 h-4 w-px' />
              )}

              {showLanguageSwitcher && <LanguageSwitcher />}
              {showThemeSwitch && <ThemeSwitch />}
              {showNotifications && (
                <NotificationPopover
                  open={
                    desktopNotificationsOpen ||
                    (notifications.popoverOpen && !mobileNotificationsOpen)
                  }
                  onOpenChange={(open) => {
                    setDesktopNotificationsOpen(open)
                    if (open) setMobileNotificationsOpen(false)
                    notifications.setPopoverOpen(open)
                  }}
                  unreadCount={notifications.unreadCount}
                  activeTab={notifications.activeTab}
                  onTabChange={notifications.setActiveTab}
                  notice={notifications.notice}
                  announcements={notifications.announcements}
                  onHideAnnouncement={notifications.hideAnnouncement}
                  hidingAnnouncement={notifications.hidingAnnouncement}
                  hasMore={notifications.hasMore}
                  loadingMore={notifications.loadingMore}
                  onLoadMore={() => {
                    void notifications.loadMore()
                  }}
                  loading={notifications.loading}
                  error={notifications.error}
                  onRetry={() => {
                    void notifications.refetchNotice()
                  }}
                />
              )}

              {showAuthButtons && (
                <>
                  <div className='bg-border/40 mx-1 h-4 w-px' />
                  {authContent}
                </>
              )}
            </div>

            {/* Mobile: compact actions + hamburger. The desktop cluster
                above is hidden below lg, so the language switch has to live here too. */}
            <div className='flex shrink-0 items-center gap-2 lg:hidden'>
              {showLanguageSwitcher && <LanguageSwitcher />}
              {showThemeSwitch && <ThemeSwitch />}
              {showNotifications && (
                <NotificationPopover
                  open={mobileNotificationsOpen}
                  onOpenChange={(open) => {
                    setMobileNotificationsOpen(open)
                    if (open) setDesktopNotificationsOpen(false)
                    notifications.setPopoverOpen(open)
                  }}
                  unreadCount={notifications.unreadCount}
                  activeTab={notifications.activeTab}
                  onTabChange={notifications.setActiveTab}
                  notice={notifications.notice}
                  announcements={notifications.announcements}
                  onHideAnnouncement={notifications.hideAnnouncement}
                  hidingAnnouncement={notifications.hidingAnnouncement}
                  hasMore={notifications.hasMore}
                  loadingMore={notifications.loadingMore}
                  onLoadMore={() => {
                    void notifications.loadMore()
                  }}
                  loading={notifications.loading}
                  error={notifications.error}
                  onRetry={() => {
                    void notifications.refetchNotice()
                  }}
                />
              )}
              {showAuthButtons && !loading && isAuthenticated && (
                <Suspense
                  fallback={<Skeleton className='size-9 rounded-full' />}
                >
                  <LazyProfileDropdown />
                </Suspense>
              )}
              <Button
                type='button'
                variant='ghost'
                size='icon'
                className='size-9'
                onClick={() => setMobileOpen((v) => !v)}
                aria-label={t('Toggle navigation menu')}
              >
                <div className='relative size-4'>
                  <span
                    className={cn(
                      'absolute inset-x-0 block h-[1.5px] origin-center rounded-full bg-current transition-all duration-300',
                      mobileOpen ? 'top-[7px] rotate-45' : 'top-[3px]'
                    )}
                  />
                  <span
                    className={cn(
                      'absolute inset-x-0 top-[7px] block h-[1.5px] rounded-full bg-current transition-all duration-300',
                      mobileOpen ? 'scale-x-0 opacity-0' : 'opacity-100'
                    )}
                  />
                  <span
                    className={cn(
                      'absolute inset-x-0 block h-[1.5px] origin-center rounded-full bg-current transition-all duration-300',
                      mobileOpen ? 'top-[7px] -rotate-45' : 'top-[11px]'
                    )}
                  />
                </div>
              </Button>
            </div>
          </nav>
        </div>
      </header>

      {/* Mobile menu. Absent unless open, so a closed menu cannot cover
          the page or keep a full-screen blur on the main thread. */}
      {mobileOpen && (
        <div className='bg-background/98 fixed inset-0 z-40 lg:hidden'>
          <div className='flex h-full flex-col justify-between px-8 pt-20 pb-10'>
            <nav className='flex flex-col gap-1'>
              {links.map((link) => {
                const isActive = pathname === link.href
                const linkClassName = cn(
                  'flex items-center gap-3 py-3 text-base font-medium tracking-tight',
                  isActive ? 'text-foreground' : 'text-muted-foreground',
                  link.disabled && 'pointer-events-none opacity-50'
                )
                if (link.external || link.reloadDocument) {
                  return (
                    <a
                      key={link.id}
                      href={link.href}
                      target={link.external ? '_blank' : undefined}
                      rel={link.external ? 'noopener noreferrer' : undefined}
                      aria-disabled={link.disabled}
                      tabIndex={link.disabled ? -1 : undefined}
                      onClick={(event) => handleNavLinkClick(event, link, true)}
                      className={linkClassName}
                    >
                      {t(link.title)}
                    </a>
                  )
                }
                return (
                  <Link
                    key={link.id}
                    to={link.href}
                    disabled={link.disabled}
                    onClick={(event) => handleNavLinkClick(event, link, true)}
                    className={linkClassName}
                  >
                    {t(link.title)}
                  </Link>
                )
              })}
            </nav>

            <div className='flex flex-col gap-3'>
              {showAuthButtons && (
                <Link
                  to={isAuthenticated ? '/dashboard' : '/sign-in'}
                  onClick={() => setMobileOpen(false)}
                  className='bg-foreground text-background inline-flex h-10 items-center justify-center rounded-lg text-sm font-medium transition-opacity hover:opacity-90 active:opacity-80'
                >
                  {isAuthenticated ? t('Go to Dashboard') : t('Sign in')}
                </Link>
              )}
            </div>
          </div>
        </div>
      )}

      <Dialog
        open={!!authPromptTarget}
        onOpenChange={(open) => {
          if (!open) {
            closeAuthPrompt()
          }
        }}
        title={t('Sign in required')}
        description={t('Please sign in to view {{module}}.', {
          module: authPromptTarget?.title || '',
        })}
        contentClassName='sm:max-w-md'
        contentHeight='auto'
        footer={
          <>
            <Button variant='outline' onClick={closeAuthPrompt}>
              {t('Cancel')}
            </Button>
            <Button onClick={navigateToSignIn}>{t('Sign in now')}</Button>
          </>
        }
      >
        <div className='bg-muted/40 text-muted-foreground rounded-lg px-3 py-2 text-sm'>
          {t('Redirecting to sign in in {{seconds}} seconds.', {
            seconds: authPromptSecondsLeft,
          })}
        </div>
      </Dialog>
    </>
  )
}
