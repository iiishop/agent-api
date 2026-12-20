import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { admin, AdminError, channelTarget, currentLease, type Action, type Channel, type Lease } from './admin'

interface Snapshot {
  leases: Lease[]
  channels: Channel[]
  limit?: number | null
}

function expire(snapshot: Snapshot): Snapshot {
  const leases = snapshot.leases.map(row => currentLease(row))
  return leases.some((row, i) => row !== snapshot.leases[i]) ? { ...snapshot, leases } : snapshot
}

function withoutKeys(data: Snapshot) {
  return { ...data, leases: data.leases.map(row => ({ ...row, key: undefined })) }
}

function applyResult(data: Snapshot, path: Action, body: object, result: unknown): Snapshot {
  const name = 'name' in body ? body.name : undefined
  switch (path) {
    case 'leases':
      return { ...data, leases: [currentLease(result as Lease), ...data.leases] }
    case 'leases/revoke':
      return { ...data, leases: data.leases.filter(row => !('id' in body) || row.id !== body.id) }
    case 'settings':
      return { ...data, limit: (result as { global_limit: number | null }).global_limit }
    case 'channels/delete':
      return { ...data, channels: data.channels.filter(row => row.name !== name) }
    case 'channels':
    case 'channels/update':
      return { ...data, channels: [...data.channels.filter(row => row.name !== name), result as Channel] }
    case 'channels/enable':
    case 'channels/disable':
      return { ...data, channels: data.channels.map(row =>
        row.name === name ? { ...row, disabled: path === 'channels/disable' } : row) }
    default: return data
  }
}

export function useAdmin(token: string, invalidate: () => void, hideKeys = false) {
  const [data, setData] = useState<Snapshot>()
  const [failed, setFailed] = useState(false)
  const [loading, setLoading] = useState(false)
  const writes = useRef(new Map<string, { controller: AbortController, path: Action, target?: string }>())
  const [pending, setPending] = useState(() => new Map(writes.current))
  const conceal = useRef(hideKeys)
  useLayoutEffect(() => {
    conceal.current = hideKeys
    if (hideKeys) setData(previous => previous && withoutKeys(previous))
  }, [hideKeys])
  const read = useRef<AbortController | null>(null)

  const denied = useCallback((error: unknown) => {
    if (error instanceof AdminError && [401, 403].includes(error.status)) {
      invalidate()
      return true
    }
    return false
  }, [invalidate])

  const refresh = useCallback(async () => {
    read.current?.abort()
    const controller = new AbortController()
    read.current = controller
    const { signal } = controller
    setLoading(true)
    try {
      const get = async <T>(path: 'leases?all=true' | 'channels' | 'settings') => {
        try {
          return await admin<T>(token, signal, path)
        } catch (error) {
          if (!signal.aborted && denied(error)) controller.abort()
          throw error
        }
      }
      const [leases, channels, settings] = await Promise.all([
        get<Lease[]>('leases?all=true'),
        get<Channel[]>('channels'),
        get<{ global_limit: number | null }>('settings').catch(() => undefined),
      ])
      if (signal.aborted) return
      if (!Array.isArray(leases) || !Array.isArray(channels)) throw new Error()
      // A probe can outlive its row across tabs. Retire it before publishing
      // the new list so even a transport that ignores abort cannot report back.
      const active = writes.current
      for (const [key, write] of active) {
        if (write.target && !channels.some(row => channelTarget(row) === write.target)) {
          write.controller.abort()
          active.delete(key)
          setPending(new Map(active))
        }
      }
      const snapshot = expire({ leases, channels, limit: settings?.global_limit })
      const visible = conceal.current ? withoutKeys(snapshot) : snapshot
      setData(visible)
      setFailed(false)
      return visible
    } catch {
      if (signal.aborted) return
      setFailed(true)
      setData(previous => previous && withoutKeys(previous))
    } finally {
      if (!signal.aborted) setLoading(false)
    }
  }, [token, denied])

  useEffect(() => {
    const active = writes.current
    return () => {
      active.forEach(({ controller }) => controller.abort())
      active.clear()
    }
  }, [])

  useEffect(() => {
    void refresh()
    function check() {
      setData(previous => previous && expire(previous))
      if (!writes.current.size) void refresh()
    }
    const interval = window.setInterval(check, 15000)
    window.addEventListener('focus', check)
    return () => {
      window.removeEventListener('focus', check)
      clearInterval(interval)
      read.current?.abort()
    }
  }, [refresh, hideKeys])

  useEffect(() => {
    if (!data) return
    let next = Infinity
    for (const row of data.leases) {
      if (row.status === 'expired' || row.status === 'revoked') continue
      next = Math.min(next, row.expires_at * 1000)
      if (row.status === 'scheduled' && row.issued_at * 1000 > Date.now()) next = Math.min(next, row.issued_at * 1000)
    }
    if (!isFinite(next)) return
    const timer = window.setTimeout(() => {
      setData(previous => previous && expire(previous))
      void refresh()
    }, Math.min(next - Date.now(), 2147483647))
    return () => clearTimeout(timer)
  }, [data, refresh])

  async function mutate(path: Action, body: object, success: (created?: Lease) => void,
    failure: (error: unknown) => void) {
    const key = path.startsWith('channels') && 'name' in body ? 'channel:' + body.name : path
    const active = writes.current
    if (active.has(key) || failed) return
    read.current?.abort()
    setLoading(false)
    const controller = new AbortController()
    const probing = path === 'channels/probe' && 'name' in body
      ? data?.channels.find(row => row.name === body.name) : undefined
    active.set(key, { controller, path, target: probing && channelTarget(probing) })
    setPending(new Map(active))
    try {
      const result = await admin<unknown>(token, controller.signal, path, body)
      if (controller.signal.aborted) return
      read.current?.abort()
      setData(previous => previous && applyResult(previous, path, body, result))
      success(path === 'leases' ? currentLease(result as Lease) : undefined)
    } catch (error) {
      if (controller.signal.aborted || denied(error)) return
      failure(error)
    } finally {
      if (!controller.signal.aborted) {
        active.delete(key)
        setPending(new Map(active))
        if (!active.size) void refresh()
      }
    }
  }
  const channelAction = (name: string) => pending.get('channel:' + name)?.path
  return { data, loading, failed, channelAction, writing: pending.size > 0, refresh, mutate }
}
