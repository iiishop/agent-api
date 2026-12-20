import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { Copy, timestamp } from './Leases'
import type { Lease } from './admin'

const row: Lease = {
  id: 'a',
  name: 'demo',
  purpose: 'test',
  models: ['m'],
  status: 'active',
  issued_at: 1000,
  expires_at: 1200,
  key_available: true,
  key: 'synthetic',
  api_url: 'http://localhost/v1',
  quota: 100,
  used_tokens: 7,
}

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

function setup(writeText: () => Promise<void>) {
  vi.useFakeTimers()
  vi.setSystemTime(1000000)
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  const view = (disabled: boolean) => (
    <Copy field="key" row={row} disabled={disabled} verify={async () => ({ leases: [row] })} />
  )
  const { rerender } = render(view(false))
  const click = () =>
    act(async () => {
      fireEvent.click(screen.getByRole('button'))
    })
  return { click, disable: () => rerender(view(true)) }
}

it('resets only the latest success timer and ignores an older clipboard rejection', async () => {
  let fail!: () => void
  const write = vi
    .fn()
    .mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          fail = reject
        }),
    )
    .mockResolvedValue(undefined)
  const { click } = setup(write)
  await click()
  await click()
  act(() => vi.advanceTimersByTime(1100))
  await click()
  await act(async () => fail())
  act(() => vi.advanceTimersByTime(1499))
  screen.getByText('已复制 Key')
  act(() => vi.advanceTimersByTime(1))
  screen.getByText('复制 Key')
  expect(write).toHaveBeenCalledTimes(3)
})

it('removes manual copy as soon as actions are invalidated', async () => {
  const { click, disable } = setup(async () => {
    throw new Error('denied')
  })
  await click()
  expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe(row.key)
  disable()
  expect(screen.queryByRole('textbox')).toBeNull()
})

it('displays Unix seconds in UTC', () => {
  expect(timestamp(1000)).toBe('1970-01-01 00:16:40')
})
