import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { Editor, type Edit } from './Forms'
import { AdminError, describeError } from './admin'

afterEach(cleanup)

function setup(edit: Edit) {
  const save = vi.fn()
  const { container } = render(
    <Editor edit={edit} busy={false} blocked={false} close={vi.fn()} error="" save={save} />,
  )
  const form = container.querySelector('form')!
  const fill = (field: string, value: string) =>
    fireEvent.change(form.elements.namedItem(field) as Element, { target: { value } })
  return { fill, save, submit: () => fireEvent.submit(form), form }
}

it('distinguishes retained, replaced and explicitly cleared upstream credentials', () => {
  const { fill, save, submit, form } = setup({
    kind: 'channels',
    channel: {
      revision: 1,
      name: 'demo',
      base_url: 'http://localhost:11434',
      type: 'ollama',
      quota: 0,
      models: ['model'],
      disabled: true,
      has_api_key: true,
    },
  })
  expect((form.elements.namedItem('api_key') as HTMLInputElement).value).toBe('')
  submit()
  const payload = JSON.parse(JSON.stringify(save.mock.calls[0][1]))
  expect(payload).not.toHaveProperty('api_key')
  expect(payload).not.toHaveProperty('disabled')
  expect(payload.quota).toBe(0)
  expect(payload.revision).toBe(1)
  fill('base_url', 'https://example.invalid')
  submit()
  screen.getByRole('alert')
  expect(save).toHaveBeenCalledTimes(1)
  fill('api_key', 'replacement')
  submit()
  expect(save).toHaveBeenLastCalledWith(
    'channels/update',
    expect.objectContaining({ api_key: 'replacement' }),
  )
  fireEvent.click(screen.getByRole('checkbox'))
  submit()
  expect(save).toHaveBeenLastCalledWith('channels/update', expect.objectContaining({ api_key: null }))
})

it('keeps zero separate from an unlimited global quota', () => {
  const { fill, save, submit } = setup({ kind: 'settings', limit: null })
  submit()
  expect(save).toHaveBeenCalledWith('settings', { global_limit: null })
  fill('scope', 'cap')
  fill('quota', '0')
  submit()
  expect(save).toHaveBeenLastCalledWith('settings', { global_limit: 0 })
})

it('defaults to a 24 hour snapshot and accepts explicit model scope', () => {
  const { fill, save, submit } = setup({ kind: 'leases' })
  fill('name', 'demo')
  fill('purpose', 'test')
  fill('quota', '10')
  submit()
  expect(save).toHaveBeenCalledWith('leases', { name: 'demo', purpose: 'test', quota: 10, ttl: '86400s' })
  fill('models', 'a, b，a')
  submit()
  expect(save).toHaveBeenLastCalledWith('leases', expect.objectContaining({ models: ['a', 'b'] }))
})

it('explains retained usage on reimport and distinguishes loop errors without echoing secrets', () => {
  setup({ kind: 'channels' })
  screen.getByText(/历史累计用量/)
  expect(describeError(new AdminError(400, 'self_url'), 'channels')).toContain('地址')
  expect(describeError(new AdminError(400, 'self_key'), 'channels')).toContain('Key')
  expect(describeError(new AdminError(409, 'channel_changed'), 'channels/update')).toContain('重新打开确认')
  expect(describeError(new AdminError(409), 'channels')).toContain('名称已存在')
  expect(describeError(new AdminError(400, 'secret'), 'channels')).not.toContain('secret')
})

it('supports compound durations and rejects the second beyond 30 days', () => {
  const { fill, save, submit } = setup({ kind: 'leases' })
  fill('name', 'demo')
  fill('purpose', 'test')
  fill('quota', '10')
  fill('ttl', '720h1s')
  submit()
  expect(save).not.toHaveBeenCalled()
  fill('ttl', '1h30m')
  submit()
  expect(save).toHaveBeenCalledWith('leases', expect.objectContaining({ ttl: '5400s' }))
})
