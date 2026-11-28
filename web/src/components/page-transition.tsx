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
import { Outlet, useRouterState } from '@tanstack/react-router'
import type { CSSProperties, ReactNode } from 'react'

import { cn } from '@/lib/utils'

interface PageTransitionProps {
  children: ReactNode
  className?: string
}

export function PageTransition(props: PageTransitionProps) {
  return (
    <div className={cn('adty-page-enter', props.className)}>
      {props.children}
    </div>
  )
}

export function AnimatedOutlet() {
  // Key the page transition by the matched route id, not the resolved pathname.
  // Navigating between params of the same route (e.g. dashboard tabs served by
  // /dashboard/$section) then re-renders in place instead of remounting the
  // route component and discarding its state (such as the selected time range).
  const routeKey = useRouterState({
    select: (s) => s.matches.at(-1)?.routeId ?? s.location.pathname,
  })

  return (
    <div
      key={routeKey}
      className='adty-page-enter flex min-h-0 flex-1 flex-col'
    >
      <Outlet />
    </div>
  )
}

interface StaggerContainerProps {
  children: ReactNode
  className?: string
  variants?: unknown
}

export function StaggerContainer(props: StaggerContainerProps) {
  return (
    <div className={cn('adty-fade-in', props.className)}>{props.children}</div>
  )
}

interface StaggerItemProps {
  children: ReactNode
  className?: string
  variants?: unknown
}

export function StaggerItem(props: StaggerItemProps) {
  return (
    <div className={cn('adty-fade-in', props.className)}>{props.children}</div>
  )
}

export function CardStaggerContainer(props: StaggerContainerProps) {
  return (
    <div className={cn('adty-fade-in', props.className)}>{props.children}</div>
  )
}

export function CardStaggerItem(props: StaggerItemProps) {
  return (
    <div className={cn('adty-fade-in', props.className)}>{props.children}</div>
  )
}

interface FadeInProps {
  children: ReactNode
  className?: string
  delay?: number
}

export function FadeIn(props: FadeInProps) {
  const style: CSSProperties | undefined =
    props.delay && props.delay > 0
      ? { animationDelay: `${props.delay}s` }
      : undefined
  return (
    <div className={cn('adty-fade-in', props.className)} style={style}>
      {props.children}
    </div>
  )
}
