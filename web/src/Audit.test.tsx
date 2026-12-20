import { cleanup, fireEvent, render, screen, within, waitFor } from '@testing-library/react'
import { afterEach, it, expect, vi } from 'vitest'
import { Audit } from './Audit'
import { App } from './App'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
const zero = {
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
  total_tokens: 0,
}
const only = { ...zero, total_tokens: 17 }
const split = {
  input_tokens: 1,
  output_tokens: 2,
  cache_read_tokens: 3,
  cache_write_tokens: 4,
  total_tokens: 10,
}
const total = { ...split, total_tokens: 27 }
const days = [
  {
    ...only,
    day: '2025-12-24',
    keys: [{ ...only, key_id: 'a', name: '重复' }],
    models: [{ ...only, model: 'alpha' }],
  },
  {
    ...split,
    day: '2025-12-25',
    keys: [{ ...split, key_id: 'b', name: '重复' }],
    models: [{ ...split, model: 'alpha' }],
  },
]
const report = { today: '2026-01-02', today_usage: zero, total, models: [{ ...total, model: 'alpha' }], days }
const lease = {
  id: 'a',
  name: '重复',
  purpose: 'demo',
  quota: 100,
  used_tokens: 27,
  status: 'revoked',
  issued_at: 10,
  expires_at: 500,
  revoked_at: null,
}
const props = {
  token: 'synthetic',
  invalidate: vi.fn(),
  checkHealth: vi.fn(),
  back: vi.fn(),
  list: vi.fn(),
  open: vi.fn(),
}
const button = (name: string | RegExp) => screen.getByRole('button', { name })
const click = (name: string | RegExp) => fireEvent.click(button(name))
const sum = () => Array.from(screen.getByRole('table').querySelectorAll('.sum td'), (td) => td.textContent)

it('reaches sparse history outside the first week, preserves day and totals, and never infers a split', async () => {
  vi.stubGlobal('fetch', async () => Response.json(report))
  render(<Audit {...props} />)
  await screen.findByText('这七天暂无用量记录')
  screen.getByText('2025-12-27 – 2026-01-02')
  click('前七天')
  const old = button(/2025-12-24/)
  fireEvent.mouseMove(old)
  expect(sum()).toEqual(['17', '—', '—', '—', '—'])
  fireEvent.click(old)
  fireEvent.mouseMove(button(/2025-12-25/))
  click('模型视角')
  expect(old.getAttribute('aria-pressed')).toBe('true')
  expect(sum()).toEqual(['17', '—', '—', '—', '—'])
  screen.getByText('alpha')
  click('七天合计')
  expect(sum()).toEqual(['27', '1', '2', '3', '4'])
  screen.getByText(/17 Token 未拆分/)
  click('Key 视角')
  expect(screen.getAllByText('重复')).toHaveLength(2)
  expect(sum()).toEqual(['27', '1', '2', '3', '4'])
  click('最近七天')
  click('最后有记录的一周')
  expect(sum()).toEqual(['10', '1', '2', '3', '4'])
  fireEvent.keyDown(button(/2025-12-25/), { key: 'ArrowLeft' })
  expect(document.activeElement).toBe(button(/2025-12-24/))
})

it('keeps cumulative models available across an empty week and drops a missing lease on refresh', async () => {
  let status = 200
  vi.stubGlobal('fetch', async () => Response.json({ ...report, lease }, { status }))
  render(<Audit {...props} detail={{ id: 'a', source: { history: true, expanded: new Set() }, scroll: 0 }} />)
  await screen.findByText('未记录')
  screen.getByText('原定到期')
  expect(sum()).toEqual(['27', '1', '2', '3', '4'])
  status = 503
  click('刷新')
  await screen.findByText(/刷新失败/)
  expect(sum()).toEqual(['27', '1', '2', '3', '4'])
  status = 404
  click('重试')
  await screen.findByText('返回列表并刷新')
  expect(screen.queryByRole('table')).toBeNull()
  expect(screen.queryByText('重复')).toBeNull()
})

it('follows UTC midnight only for an unpinned current day', async () => {
  let today = report.today
  vi.stubGlobal('fetch', async () => Response.json({ ...report, today }))
  render(<Audit {...props} />)
  await screen.findByText(today)
  today = '2026-01-03'
  click('刷新')
  await screen.findByText(today)
  click('固定当日')
  today = '2026-01-04'
  click('刷新')
  await screen.findByText(/2026-01-04 · UTC/)
  expect(button(/2026-01-03/).getAttribute('aria-pressed')).toBe('true')
})

it.each([
  [460, 800, '58%'],
  [300, 301, '99%'],
  [301, 301, '100%'],
  [310, 301, '100%'],
])('shows consistent quota for %i/%i in history and detail', async (used_tokens, quota, label) => {
  const item = { ...lease, used_tokens, quota }
  vi.stubGlobal('fetch', async (url: string) => {
    if (url === '/healthz') return Response.json({ status: 'ok' })
    if (url === '/admin/audit?key_id=a') return Response.json({ ...report, lease: item })
    return Response.json(url.includes('leases') ? [{ ...item, models: ['alpha'] }] : [])
  })
  render(<App />)
  fireEvent.change(screen.getByLabelText('管理员令牌'), { target: { value: 'synthetic' } })
  click('授权管理')
  await screen.findByText('历史')
  click(/历史/)
  click('重复')
  screen.getByText(label)
  click(/用量详情/)
  await screen.findByText('未记录')
  screen.getByText(label)
})

it('restores expanded history and focus through browser back, then reopens on forward', async () => {
  vi.stubGlobal('fetch', async (url: string) => {
    if (url === '/healthz') return Response.json({ status: 'ok' })
    if (url === '/admin/audit?key_id=a') return Response.json({ ...report, lease })
    return Response.json(url.includes('leases') ? [{ ...lease, models: ['alpha'] }] : [])
  })
  render(<App />)
  fireEvent.change(screen.getByLabelText('管理员令牌'), { target: { value: 'synthetic' } })
  click('授权管理')
  await screen.findByText('历史')
  click(/历史/)
  click('重复')
  click(/用量详情/)
  await screen.findByText('未记录')
  expect(document.activeElement).toBe(screen.getByRole('heading', { name: '用量详情' }))
  click('返回历史')
  await screen.findByRole('region', { name: '历史 Key' })
  expect(button('重复').getAttribute('aria-expanded')).toBe('true')
  expect(document.activeElement).toBe(button(/用量详情/))
  history.forward()
  await waitFor(() => expect(within(screen.getByRole('table')).getByText('alpha')).toBeTruthy())
})

it('does not change the selected date when loading or scrolling places a column under a stationary pointer', async () => {
  vi.stubGlobal('fetch', async () => Response.json({ ...report, today: '2025-12-25', today_usage: split }))
  render(<Audit {...props} />)
  const old = await screen.findByRole('button', { name: /2025-12-24/ })
  fireEvent.mouseOver(old)
  expect(sum()).toEqual(['10', '1', '2', '3', '4'])
  fireEvent.mouseMove(old)
  expect(sum()).toEqual(['17', '—', '—', '—', '—'])
})
