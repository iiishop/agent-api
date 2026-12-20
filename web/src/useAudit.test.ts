import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { endTime, useAudit } from './useAudit'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const usage = {
  input_tokens: 11,
  output_tokens: 12,
  cache_read_tokens: 7,
  cache_write_tokens: 4,
  total_tokens: 34,
}
const overview = {
  today: '2026-12-20',
  today_usage: usage,
  total: { ...usage, total_tokens: 46 },
  days: [],
  models: [],
}
function detail(id: string) {
  return {
    ...overview,
    lease: {
      id,
      name: 'same',
      issued_at: 10,
      used_tokens: 46,
      quota: 100,
      status: 'revoked',
      revoked_at: null,
      expires_at: 500,
    },
  }
}

function start(id?: string) {
  const pending: ((response: Response) => void)[] = []
  const fetch = vi.fn(
    (_url: string, _options: RequestInit) => new Promise<Response>((resolve) => pending.push(resolve)),
  )
  vi.stubGlobal('fetch', fetch)
  const invalidate = vi.fn()
  const hook = renderHook(({ id, token }) => useAudit(token, invalidate, id), {
    initialProps: { id, token: 'synthetic' },
  })
  const reply = (i: number, response: Response) =>
    act(async () => {
      pending[i](response)
    })
  return { ...hook, fetch, invalidate, reply }
}

it('keeps server totals and UTC day, and requests no lease secrets', async () => {
  const { result, fetch, reply } = start()
  expect(fetch.mock.calls[0][0]).toBe('/admin/audit')
  expect(fetch.mock.calls[0][1]).toMatchObject({ method: 'GET', cache: 'no-store', mode: 'same-origin' })
  await reply(0, Response.json(overview))
  expect(result.current).toMatchObject({ status: 'ready', report: overview })
})

it('discards late success and denial across same-name keys even if transport ignores abort', async () => {
  const { result, rerender, reply, fetch, invalidate } = start('a&b')
  expect(fetch.mock.calls[0][0]).toBe('/admin/audit?key_id=a%26b')
  rerender({ id: 'b', token: 'synthetic' })
  expect(fetch.mock.calls[0][1].signal?.aborted).toBe(true)
  rerender({ id: 'c', token: 'synthetic' })
  await reply(2, Response.json(detail('c')))
  await reply(0, Response.json(detail('a&b')))
  await reply(1, new Response(null, { status: 401 }))
  expect(invalidate).not.toHaveBeenCalled()
  expect(result.current).toMatchObject({ status: 'ready', report: detail('c') })
  rerender({ id: 'a&b', token: 'synthetic' })
  expect(result.current).not.toHaveProperty('report')
  await reply(3, Response.json(detail('c')))
  expect(result.current.status).toBe('error')
})

it('clears the report on session change, retries errors and locks on current denial', async () => {
  const { result, rerender, reply, invalidate } = start('a')
  await reply(0, Response.json(detail('a')))
  rerender({ id: 'a', token: 'replacement' })
  expect(result.current).not.toHaveProperty('report')
  await reply(1, new Response(null, { status: 503 }))
  expect(result.current.status).toBe('error')
  act(() => result.current.refresh())
  await reply(2, Response.json(detail('a')))
  expect(result.current.status).toBe('ready')
  act(() => result.current.refresh())
  await reply(3, new Response(null, { status: 403 }))
  expect(invalidate).toHaveBeenCalledOnce()
  expect(result.current).not.toHaveProperty('report')
})

it('never substitutes planned expiry for an unknown revocation', () => {
  const lease = { status: 'revoked' as const, revoked_at: null, expires_at: 500 }
  expect(endTime(lease)).toEqual({ label: '撤销', seconds: null })
  expect(endTime({ ...lease, revoked_at: 100 }).seconds).toBe(100)
  expect(endTime({ ...lease, status: 'expired' })).toEqual({ label: '到期', seconds: 500 })
})

it('reopens the same ID from history with a fresh snapshot after revocation', async () => {
  const first = start('a')
  first.unmount()
  expect(first.fetch.mock.calls[0][1].signal?.aborted).toBe(true)
  const history = start('a')
  expect(history.fetch.mock.calls[0][0]).toBe('/admin/audit?key_id=a')
  const revoked = detail('a')
  await history.reply(0, Response.json(revoked))
  await first.reply(0, Response.json({ ...revoked, lease: { ...revoked.lease, status: 'active' } }))
  expect(history.result.current).toMatchObject({ status: 'ready', report: revoked })
})
