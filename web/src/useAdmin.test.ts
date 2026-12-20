import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { useAdmin } from './useAdmin'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function start() {
  vi.useFakeTimers()
  vi.setSystemTime(100000)
  const pending: Array<(response: Response) => void> = []
  const fetchMock = vi.fn((_url: string, _options: RequestInit) =>
    new Promise<Response>(resolve => pending.push(resolve)))
  vi.stubGlobal('fetch', fetchMock)
  const invalidate = vi.fn()
  const { result, unmount } = renderHook(() => useAdmin('synthetic', invalidate))
  const resolve = (index: number, key: string) => act(async () => {
    pending[index](Response.json([{ id: 'a', key, key_available: true, status: 'active', expires_at: 102 }]))
    pending[index + 1](Response.json([]))
    pending[index + 2](Response.json({ global_limit: 0 }))
  })
  return { result, unmount, pending, fetchMock, invalidate, resolve }
}

it('restricts authorization to same origin, clears secrets at expiry even offline', async () => {
  const { result, fetchMock, resolve } = start()
  expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
    '/admin/leases?all=true', '/admin/channels', '/admin/settings',
  ])
  for (const [, options] of fetchMock.mock.calls) expect(options).toMatchObject({
    headers: { Authorization: 'Bearer synthetic' }, cache: 'no-store',
    redirect: 'error', mode: 'same-origin', credentials: 'omit',
  })
  await resolve(0, 'temporary')
  expect(result.current.data?.limit).toBe(0)
  expect(result.current.data?.leases[0].key).toBe('temporary')
  act(() => vi.advanceTimersByTime(2000))
  expect(result.current.data?.leases[0]).toMatchObject({ key: undefined, key_available: false, status: 'expired' })
})

it('ignores stale responses, locks stale data on failure and invalidates on denial', async () => {
  const { result, pending, resolve, invalidate } = start()
  act(() => { void result.current.refresh() })
  await resolve(3, 'current')
  await resolve(0, 'stale')
  expect(result.current.data?.leases[0].key).toBe('current')
  await act(async () => {
    void result.current.refresh()
    pending[6](new Response(null, { status: 503 }))
  })
  expect(result.current.failed).toBe(true)
  expect(result.current.data?.leases[0].key).toBeUndefined()
  await act(async () => {
    void result.current.refresh()
    pending[10](new Response(null, { status: 401 }))
  })
  expect(invalidate).toHaveBeenCalledOnce()
})

it('serializes writes, drops revoked keys before reload and ignores late reads', async () => {
  const { result, pending, resolve } = start()
  await resolve(0, 'current')
  const done = vi.fn()
  await act(async () => {
    void result.current.refresh()
    for (let i = 0; i < 2; i++) void result.current.mutate('leases/revoke', { id: 'a' }, done, vi.fn())
    expect(pending).toHaveLength(7)
    pending[6](Response.json({ status: 'revoked' }))
  })
  await resolve(3, 'late')
  expect(done).toHaveBeenCalledOnce()
  expect(result.current.data?.leases).toHaveLength(0)
})

it('removes a deleted channel even when pre-delete reads finish late and reload fails', async () => {
  const { result, pending } = start()
  await act(async () => {
    pending[0](Response.json([]))
    pending[1](Response.json([{ name: 'sample', revision: 1 }]))
    pending[2](Response.json({ global_limit: null }))
  })
  expect(result.current.data?.channels).toHaveLength(1)
  await act(async () => {
    void result.current.refresh()
    void result.current.mutate('channels/delete', { name: 'sample', revision: 1 }, vi.fn(), vi.fn())
    pending[6](Response.json({ status: 'ok' }))
  })
  await act(async () => {
    pending[3](Response.json([]))
    pending[4](Response.json([{ name: 'sample', revision: 1 }]))
    pending[5](Response.json({ global_limit: null }))
    pending[7](new Response(null, { status: 503 }))
  })
  expect(result.current.failed).toBe(true)
  expect(result.current.data?.channels).toEqual([])
})

it('does not infer unlimited quota from an unreadable setting or discard loaded channels', async () => {
  const { result, pending } = start()
  await act(async () => {
    pending[0](Response.json([]))
    pending[1](Response.json([{ name: 'sample', revision: 1 }]))
    pending[2](new Response(null, { status: 503 }))
  })
  expect(result.current.data?.limit).toBeUndefined()
  expect(result.current.data?.channels).toHaveLength(1)
})

it('cannot mask an authorization rejection with a concurrent network failure', async () => {
  const { invalidate, pending } = start()
  await act(async () => { pending[0](new Response(null, { status: 503 })) })
  await act(async () => { pending[2](new Response(null, { status: 403 })) })
  expect(invalidate).toHaveBeenCalledOnce()
})

it('removes a newly issued secret at its exact expiry even during a pending refresh', async () => {
  const { result, pending, resolve } = start()
  await resolve(0, 'first')
  await act(async () => {
    void result.current.mutate('leases', { name: 'demo' }, vi.fn(), vi.fn())
    pending[3](Response.json({ id: 'new', key: 'ephemeral', key_available: true, status: 'active', expires_at: 101 }, { status: 201 }))
  })
  expect(result.current.data?.leases[0].key).toBe('ephemeral')
  act(() => vi.advanceTimersByTime(1000))
  expect(result.current.data?.leases[0]).toMatchObject({ status: 'expired', key: undefined })
  await resolve(4, 'stale')
  expect(result.current.data?.leases[0]).toMatchObject({ status: 'expired', key: undefined })
})

it('does not retry an ambiguous create after lost acknowledgement', async () => {
  const { result, pending, resolve, fetchMock } = start()
  await resolve(0, 'first')
  const failed = vi.fn()
  await act(async () => {
    void result.current.mutate('leases', { name: 'demo' }, vi.fn(), failed)
    pending[3](new Response(null, { status: 502 }))
  })
  await resolve(4, 'confirmed')
  expect(failed).toHaveBeenCalledOnce()
  expect(fetchMock.mock.calls.filter(([, init]) => init.method === 'POST')).toHaveLength(1)
})

it('drops secrets on audit navigation and aborts obsolete reads on return', async () => {
  const invalidate = vi.fn()
  const pending: Array<(response: Response) => void> = []
  vi.stubGlobal('fetch', (path: string) => path.startsWith('/admin/leases')
    ? new Promise<Response>(resolve => pending.push(resolve))
    : Promise.resolve(Response.json(path.endsWith('settings') ? { global_limit: null } : [])))
  const { result, rerender } = renderHook((audit: boolean) => useAdmin('synthetic', invalidate, audit),
    { initialProps: false })
  const resolve = (index: number, key: string) => act(async () => pending[index](Response.json([
    { id: 'test', status: 'active', key_available: true, key, expires_at: Math.floor(Date.now() / 1000) + 60 },
  ])))
  await resolve(0, 'first')
  expect(result.current.data?.leases[0].key).toBe('first')
  rerender(true)
  expect(result.current.data?.leases[0].key).toBeUndefined()
  rerender(false)
  await resolve(2, 'new')
  await resolve(1, 'obsolete')
  expect(result.current.data?.leases[0].key).toBe('new')
})

it('does not reintroduce credentials when a pending write completes after leaving the active list', async () => {
  const invalidate = vi.fn()
  let finish!: (response: Response) => void
  const lease = { id: 'test', status: 'active', key_available: true, key: 'sample', expires_at: Math.floor(Date.now() / 1000) + 60 }
  vi.stubGlobal('fetch', async (path: string, options: RequestInit) => {
    if (options.method === 'POST') return new Promise<Response>(resolve => { finish = resolve })
    if (path.endsWith('/channels')) return Response.json([{ name: 'test', revision: 1 }])
    if (path.includes('leases')) return Response.json([lease])
    return Response.json(path.endsWith('settings') ? { global_limit: null } : [])
  })
  const { result, rerender } = renderHook((audit: boolean) => useAdmin('synthetic', invalidate, audit),
    { initialProps: false })
  await act(async () => {})
  expect(result.current.data?.leases[0].key).toBe('sample')
  act(() => { void result.current.mutate('channels/probe', { name: 'test', revision: 1 }, vi.fn(), vi.fn()) })
  rerender(true)
  await act(async () => { finish(Response.json({ status: 'ok' })) })
  expect(result.current.data?.leases[0].key).toBeUndefined()
})

it.each([
  'channels/update',
  'channels/delete',
  'channels/disable',
  'channels/enable',
  'channels/probe',
] as const)('ignores old %s callbacks and local changes after a newer snapshot', async (path) => {
  const { result, pending } = start()
  const snapshot = async (i: number, revision: number) =>
    act(async () => {
      pending[i](Response.json([]))
      pending[i + 1](Response.json([{ name: 'demo', revision, disabled: false }]))
      pending[i + 2](Response.json({ global_limit: null }))
    })
  await snapshot(0, 1)
  const done = vi.fn()
  for (const [i, status] of [200, 409].entries()) {
    const offset = pending.length
    act(() => {
      void result.current.mutate(path, { name: 'demo', revision: i + 1 }, done, done)
    })
    act(() => {
      void result.current.refresh()
    })
    await snapshot(offset + 1, i + 2)
    await act(async () => {
      pending[offset](Response.json({ name: 'demo', revision: i + 1 }, { status }))
    })
    expect(done).not.toHaveBeenCalled()
    expect(result.current.data?.channels).toEqual([{ name: 'demo', revision: i + 2, disabled: false }])
    expect(result.current.writing).toBe(false)
    expect(result.current.review).toBeUndefined()
  }
})

it('keeps review pending across concurrent writes, late reads and polling', async () => {
  const { result, pending, resolve } = start()
  await resolve(0, 'sample')
  const done = vi.fn()
  act(() => {
    for (const name of ['a', 'b'])
      void result.current.mutate('channels/probe', { name, revision: 1 }, done, done)
  })
  await act(async () => {
    pending[3](Response.json({ error: 'channel_changed' }, { status: 409 }))
  })
  expect(result.current.review?.name).toBe('a')
  act(() => result.current.acknowledge())
  expect(result.current.review?.name).toBe('a')
  await act(async () => {
    pending[4](Response.json({}))
  })
  expect(done).toHaveBeenCalledOnce()
  await resolve(8, 'fresh')
  await resolve(5, 'late')
  expect(result.current.data?.leases[0].key).toBe('fresh')
  act(() => vi.advanceTimersByTime(15000))
  expect(result.current.review?.name).toBe('a')
  const requests = pending.length
  act(() => {
    void result.current.mutate('channels/disable', { name: 'a', revision: 2 }, done, done)
  })
  expect(pending).toHaveLength(requests)
})

it('queues independent conflicts and cannot acknowledge the next with an old callback', async () => {
  const { result, pending, resolve } = start()
  await resolve(0, 'sample')
  const done = vi.fn()
  act(() => {
    for (const name of ['a', 'b']) void result.current.mutate('channels/disable', { name, revision: 1 }, done, done)
  })
  await act(async () => { pending[3](new Response(null, { status: 409 })) })
  await act(async () => { pending[4](new Response(null, { status: 404 })) })
  await resolve(8, 'current')
  expect(result.current.review?.name).toBe('a')
  const first = result.current.acknowledge
  act(first)
  act(first)
  expect(result.current.review?.name).toBe('b')
  act(result.current.acknowledge)
  expect(result.current.review).toBeUndefined()
  expect(done).not.toHaveBeenCalled()
})

it('reloads revoked history immediately even while an unrelated probe is pending', async () => {
  const { result, pending, resolve, fetchMock } = start()
  await resolve(0, 'current')
  const channel = { name: 'test', revision: 1 }
  await act(async () => {
    void result.current.mutate('channels/probe', channel, vi.fn(), vi.fn())
    void result.current.mutate('leases/revoke', { id: 'a' }, vi.fn(), vi.fn())
    pending[4](Response.json({ status: 'revoked' }))
  })
  expect(fetchMock.mock.calls[5]?.[0]).toBe('/admin/leases?all=true')
  await act(async () => {
    pending[5](Response.json([{ id: 'a', status: 'revoked', used_tokens: 46 }]))
    pending[6](Response.json([channel]))
    pending[7](Response.json({ global_limit: null }))
  })
  expect(result.current.data?.leases).toEqual([{ id: 'a', status: 'revoked', used_tokens: 46 }])
  expect(result.current.channelAction('test')).toBe('channels/probe')
})
