import { useLayoutEffect, useRef, useState } from 'react'
import type { View } from './auditData'

export type Source = { view: View } | { history: boolean; expanded: Set<string> }
export interface Entry {
  id: string
  source: Source
  scroll: number
}

export function useDetail(session: number) {
  const [detail, setDetail] = useState<Entry>()
  const [restore, setRestore] = useState<Entry>()
  const route = useRef<{ entry: Entry; index: number } | undefined>(undefined)
  function clear() {
    route.current = undefined
    setDetail(undefined)
    setRestore(undefined)
  }
  useLayoutEffect(() => {
    clear()
    const previous = history.scrollRestoration
    history.scrollRestoration = 'manual'
    function pop() {
      const current = route.current
      if (!current) return
      const forward = history.state?.audit === current.index
      setDetail(forward ? current.entry : undefined)
      setRestore(forward ? undefined : current.entry)
    }
    window.addEventListener('popstate', pop)
    return () => {
      window.removeEventListener('popstate', pop)
      history.scrollRestoration = previous
    }
  }, [session])
  useLayoutEffect(() => {
    if (detail) {
      document.querySelector('h1')?.focus({ preventScroll: true })
      if (window.scrollY) window.scrollTo(0, 0)
    }
  }, [detail])
  function open(id: string, source: Source) {
    const entry = { id, source, scroll: window.scrollY }
    const index = Date.now()
    route.current = { entry, index }
    history.pushState({ audit: index }, '')
    setRestore(undefined)
    setDetail(entry)
  }
  return { detail, restore, open, clear, back: () => history.back() }
}

export function focusEntry(entry: Entry, fallback?: HTMLElement | null) {
  const button = Array.from(document.querySelectorAll<HTMLElement>('[data-entry]')).find(
    (b) => b.dataset.entry === entry.id,
  )
  const target = button ?? fallback ?? document.querySelector('h1')
  if (button && entry.scroll) window.scrollTo(0, entry.scroll)
  target?.focus({ preventScroll: !!button })
  if (
    button &&
    (button.getBoundingClientRect().top < 0 || button.getBoundingClientRect().bottom > innerHeight)
  )
    button.scrollIntoView({ block: 'center' })
  return !!button
}
