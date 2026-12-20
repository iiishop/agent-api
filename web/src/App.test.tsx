import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from './App'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function list(id: string) {
  return Response.json({ object: 'list', data: [{ object: 'model', id }] })
}

function setup() {
  // Deliberately ignore cancellation so stale completions reach the component.
  const pending: Array<(r: Response) => void> = []
  const fetchMock = vi.fn((path: string, _options: RequestInit) =>
    path === '/healthz' ? Promise.resolve(Response.json({ status: 'ok' })) :
      new Promise<Response>(resolve => pending.push(resolve)))
  vi.stubGlobal('fetch', fetchMock)
  render(<App />)
  fireEvent.click(screen.getByRole('button', { name: '模型查询' }))
  const input = screen.getByLabelText('临时 Key') as HTMLInputElement
  const edit = (value: string) => fireEvent.change(input, { target: { value } })
  const submit = () => fireEvent.submit(input.form!)
  const finish = (index: number, response: Response) => act(async () => pending[index](response))
  return { input, fetchMock, edit, submit, finish }
}

it('queries only after submit and invalidates results on edit, clear and navigation', async () => {
  const { input, fetchMock, edit, submit, finish } = setup()
  await screen.findByText(/网关正常/)
  edit('test-a')
  expect(fetchMock).toHaveBeenCalledTimes(1)
  submit()
  expect(fetchMock).toHaveBeenLastCalledWith('/v1/models', expect.objectContaining({
    headers: { Authorization: 'Bearer test-a' }, credentials: 'omit', cache: 'no-store',
  }))
  await finish(0, list('first'))
  screen.getByText('first')
  edit('test-b')
  expect(screen.queryByText('first')).toBeNull()
  submit()
  fireEvent.click(screen.getByText('清除'))
  await finish(1, list('late'))
  expect(screen.queryByText('late')).toBeNull()
  expect(input.value).toBe('')
  edit('test-c')
  submit()
  await finish(2, list('third'))
  fireEvent.click(screen.getByRole('button', { name: '上游渠道' }))
  fireEvent.click(screen.getByRole('button', { name: '模型查询' }))
  expect(screen.queryByText('third')).toBeNull()
  expect((screen.getByLabelText('临时 Key') as HTMLInputElement).value).toBe('')
})

it.each([401, 403])('ignores stale success and rejection, clears on current %i', async status => {
  vi.useFakeTimers()
  const { input, edit, submit, finish, fetchMock } = setup()
  edit('test-a')
  submit()
  submit()
  edit('test-b')
  submit()
  await finish(2, list('current'))
  await finish(1, list('obsolete'))
  await finish(0, new Response(null, { status }))
  screen.getByText('current')
  expect(screen.queryByText('obsolete')).toBeNull()
  await vi.advanceTimersByTimeAsync(15000)
  await finish(3, new Response('private detail', { status }))
  expect(input.value).toBe('')
  expect(screen.queryByText(/current|private detail/)).toBeNull()
  screen.getByText(/鉴权失败/)
  await vi.advanceTimersByTimeAsync(15000)
  expect(fetchMock.mock.calls.filter(([url]) => url === '/v1/models')).toHaveLength(4)
})

it('refreshes health together with an active model query', async () => {
  const { edit, submit, finish, fetchMock } = setup()
  edit('temporary')
  submit()
  await finish(0, list('old'))
  const count = fetchMock.mock.calls.length
  fireEvent.click(screen.getByText('刷新模型'))
  expect(fetchMock.mock.calls.slice(count).map(([path]) => path).sort()).toEqual(['/healthz', '/v1/models'])
  await finish(1, new Response(null, { status: 401 }))
  expect(screen.queryByText('old')).toBeNull()
})

it('expires a standalone model lookup without admin access or a polling delay', async () => {
  vi.useFakeTimers()
  const { input, edit, submit, finish, fetchMock } = setup()
  edit('temporary')
  submit()
  const response = list('alpha')
  response.headers.set('X-Lease-Expires-At-Ms', String(Date.now() + 3000))
  await finish(0, response)
  act(() => vi.advanceTimersByTime(2999))
  screen.getByText('alpha')
  act(() => vi.advanceTimersByTime(1))
  expect(input.value).toBe('')
  expect(screen.queryByText('alpha')).toBeNull()
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual(['/healthz', '/v1/models'])
})

it('does not extend a known deadline while manual refresh is pending', async () => {
  vi.useFakeTimers()
  const { input, edit, submit, finish } = setup()
  edit('temporary')
  submit()
  const response = list('alpha')
  response.headers.set('X-Lease-Expires-At-Ms', String(Date.now() + 1000))
  await finish(0, response)
  submit()
  act(() => vi.advanceTimersByTime(1000))
  await finish(1, list('late'))
  expect(input.value).toBe('')
  expect(screen.queryByText('late')).toBeNull()
})
