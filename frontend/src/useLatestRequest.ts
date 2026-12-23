import { useCallback, useEffect, useRef } from 'react'

/** A new query supersedes any pending response for this view. */
export function useLatestRequest() {
  const active = useRef<AbortController | null>(null)
  const cancel = useCallback(() => {
    active.current?.abort()
    active.current = null
  }, [])
  useEffect(() => cancel, [cancel])

  const start = useCallback(() => {
    cancel()
    active.current = new AbortController()
    return active.current.signal
  }, [cancel])

  return { start, cancel }
}
