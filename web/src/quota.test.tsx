import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from './App'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it.each([
  [9007199254740992n, 9007199254740993n, '99%'],
  [9007199254740993n, 9007199254740993n, '100%'],
  [9007199254740994n, 9007199254740993n, '100%'],
  [9223372036854775806n, 9223372036854775807n, '99%'],
  [5174999999999999999n, 9000000000000000000n, '57%'],
])('preserves int64 usage %s/%s in list and detail', async (used, quota, label) => {
  const active = used < quota
  // Send raw integer literals just as the Go encoder does.
  const lease = `{
    "id":"a","name":"demo","purpose":"test","models":["m"],
    "issued_at":1000,"expires_at":4102444800,"status":"${active ? 'active' : 'exhausted'}",
    "quota":${quota},"used_tokens":${used}
  }`
  const total = {
    input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0,
    total_tokens: Number(used),
  }
  const report = `{
    "lease":${lease},"today":"2026-01-02","today_usage":${JSON.stringify(total)},
    "total":${JSON.stringify(total)},"models":[],"days":[]
  }`
  vi.stubGlobal('fetch', async (url: string) => {
    if (url === '/healthz') return Response.json({ status: 'ok' })
    if (url === '/admin/audit?key_id=a') return new Response(report)
    return new Response(url.includes('leases') ? `[${lease}]` : '[]')
  })
  render(<App />)
  fireEvent.change(screen.getByLabelText('管理员令牌'), { target: { value: 'synthetic' } })
  const click = async (name: RegExp) => fireEvent.click(await screen.findByRole('button', { name }))
  await click(/授权管理/)
  if (!active) await click(/历史/)
  await click(/^demo$/)
  const check = async (locale?: string) => {
    const percent = await screen.findByText(/^\d+%$/)
    const readout = percent.parentElement!
    expect(readout.textContent).toContain(used.toLocaleString(locale) + ' / ' + quota.toLocaleString(locale))
    expect(percent.textContent).toBe(label)
  }
  await check()
  await click(/用量详情/)
  await check('en-US')
})
