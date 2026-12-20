import { act, cleanup, createEvent, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from './App'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function setup() {
  let status = 200
  let revoked = false
  const current = {
    id: 'one',
    name: 'test-active',
    purpose: 'demo',
    models: ['a'],
    status: 'active',
    issued_at: 1000,
    expires_at: Math.floor(Date.now() / 1000) + 3600,
    api_url: 'http://localhost/v1',
    quota: 100,
    used_tokens: 7,
    key_available: true,
    key: 'synthetic-lease',
  }
  const mock = vi.fn(async (url: string) => {
    if (url === '/healthz') return Response.json({ status: 'ok' })
    if (status !== 200) return new Response('sensitive detail', { status })
    if (url === '/admin/settings') return Response.json({ global_limit: null })
    if (url === '/admin/channels') return Response.json([])
    if (url === '/admin/leases?all=true')
      return Response.json([
        { ...current, status: revoked ? 'revoked' : 'active' },
        { ...current, id: 'two', name: 'test-legacy', key_available: false, key: undefined },
        {
          ...current,
          id: 'three',
          name: 'test-held',
          status: 'unresolved',
          key_available: false,
          key: undefined,
        },
      ])
    throw new Error()
  })
  vi.stubGlobal('fetch', mock)
  render(<App />)
  return {
    mock,
    revoke: () => {
      revoked = true
    },
    respond: (code: number) => {
      status = code
    },
    login: async () => {
      fireEvent.click(screen.getByRole('button', { name: 'API Key' }))
      const input = screen.getByLabelText('管理员令牌') as HTMLInputElement
      fireEvent.change(input, { target: { value: 'synthetic-admin' } })
      expect(mock.mock.calls.filter(([url]) => url.startsWith('/admin'))).toHaveLength(0)
      fireEvent.submit(input.form!)
      await screen.findByText('test-active')
    },
  }
}

it('clears the management view on denial and never persists either credential', async () => {
  const setItem = vi.fn()
  vi.stubGlobal('localStorage', { setItem })
  vi.stubGlobal('sessionStorage', { setItem })
  const { login, respond, mock } = setup()
  await login()
  expect(document.body.textContent).not.toMatch(/synthetic/)
  expect(setItem).not.toHaveBeenCalled()
  const count = mock.mock.calls.length
  respond(403)
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await screen.findByLabelText('管理员令牌')
  expect(mock.mock.calls.slice(count).map(([path]) => path)).toContain('/healthz')
  expect(screen.queryByText(/test-active|sensitive detail/)).toBeNull()
})

it('locks stale actions, recovers, and checks for external revocation before copying', async () => {
  const { login, respond, revoke } = setup()
  const writeText = vi.fn()
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  await login()
  screen.getByText(/旧 Key/)
  respond(503)
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await screen.findByText('重试')
  expect((screen.getByText('复制 Key') as HTMLButtonElement).disabled).toBe(true)
  respond(200)
  fireEvent.click(screen.getByText('重试'))
  await waitFor(() => expect(screen.queryByText('重试')).toBeNull())
  revoke()
  fireEvent.click(screen.getByText('复制 Key'))
  await waitFor(() => expect(screen.queryByText('test-active')).toBeNull())
  expect(writeText).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: /历史/ }))
  screen.getByText('待对账')
  screen.getByText('test-active')
  expect(screen.queryByRole('button', { name: /撤销|删除|复制/ })).toBeNull()
})

it.each([200, 502])('keeps a probe locked across navigation and releases it on %i', async (status) => {
  let finish!: (response: Response) => void
  let disabled = false
  const writes: string[] = []
  vi.stubGlobal('fetch', async (path: string, init: RequestInit) => {
    if (path === '/healthz') return Response.json({ status: 'ok' })
    if (path === '/admin/settings') return Response.json({ global_limit: null })
    if (path === '/admin/leases?all=true') return Response.json([])
    if (path === '/admin/channels')
      return Response.json([
        {
          name: 'demo',
          revision: 1,
          models: ['alpha'],
          type: 'ollama',
          base_url: 'http://localhost:11434',
          disabled,
        },
      ])
    if (init.method === 'POST') {
      writes.push(path)
      expect(JSON.parse(String(init.body))).toEqual({ name: 'demo', revision: 1 })
    }
    if (path.endsWith('/probe'))
      return new Promise<Response>((resolve) => {
        finish = resolve
      })
    disabled = path.endsWith('/disable')
    return Response.json({ status: 'ok' })
  })
  render(<App />)
  const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
  click('上游渠道')
  fireEvent.change(screen.getByLabelText('管理员令牌'), { target: { value: 'synthetic' } })
  click('授权管理')
  await screen.findByText('demo')
  click('测活 · demo')
  click('API Key')
  click('上游渠道')
  click('禁用 · demo')
  expect(writes).toEqual(['/admin/channels/probe'])
  const controls = () => [...document.querySelectorAll<HTMLButtonElement>('article button')]
  expect(controls().filter((button) => button.disabled)).toHaveLength(4)
  await act(async () => {
    finish(Response.json({}, { status }))
  })
  expect(controls().filter((button) => button.disabled)).toHaveLength(0)
  screen.getByText(status === 200 ? /可达 · 耗时/ : /测活失败/)
  vi.useFakeTimers()
  try {
    const toggle = screen.getByRole('button', { name: '禁用 · demo' }) as HTMLButtonElement
    await act(async () => {
      fireEvent.click(toggle)
    })
    expect(toggle.textContent).toBe('已禁用')
    expect(toggle.disabled).toBe(true)
    expect(toggle.getAttribute('aria-label')).toBe('已禁用 · demo')
    act(() => vi.advanceTimersByTime(150))
    fireEvent.click(toggle)
    expect(writes).toEqual(['/admin/channels/probe', '/admin/channels/disable'])
    act(() => vi.advanceTimersByTime(1350))
    expect(toggle.disabled).toBe(false)
    expect(toggle.textContent).toBe('启用')
    await act(async () => {
      click('启用 · demo')
    })
    expect(toggle.disabled).toBe(true)
    act(() => vi.advanceTimersByTime(1500))
    screen.getByRole('button', { name: '禁用 · demo' })
  } finally {
    vi.useRealTimers()
  }
  expect(writes).toEqual(['/admin/channels/probe', '/admin/channels/disable', '/admin/channels/enable'])
})

it('reserves both copy targets while returning from history and labels the copied object', async () => {
  const { login, mock } = setup()
  const writeText = vi.fn()
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  await login()
  fireEvent.click(screen.getByRole('button', { name: /历史/ }))
  await screen.findByText('待对账')
  let release!: () => void
  const read = mock.getMockImplementation()!
  mock.mockImplementationOnce(async (url) => {
    await new Promise<void>((resolve) => {
      release = resolve
    })
    return read(url)
  })
  fireEvent.click(screen.getByRole('button', { name: /有效/ }))
  const key = screen.getByRole('button', { name: /复制 Key · test-active/ }) as HTMLButtonElement
  const url = screen.getByRole('button', { name: /复制 URL · test-active/ }) as HTMLButtonElement
  expect(key.disabled && url.disabled).toBe(true)
  expect(key.nextElementSibling).toBe(url)
  await act(async () => release())
  expect(key.isConnected && url.isConnected).toBe(true)
  expect(key.disabled || url.disabled).toBe(false)
  fireEvent.click(url)
  await screen.findByText('已复制 URL')
  expect(writeText).toHaveBeenCalledExactlyOnceWith('http://localhost/v1')
})

it.each(['removed', 'late success', 'late failure', 'replaced'])(
  'discards a previous channel probe after same-name reimport (%s)',
  async (scenario) => {
    const channel = {
      name: 'demo',
      type: 'ollama',
      base_url: 'http://localhost:11434',
      models: ['a'],
      revision: 1,
    }
    let rows = [channel]
    let finish!: (response: Response) => void
    vi.stubGlobal('fetch', async (path: string) => {
      if (path.endsWith('/probe'))
        return new Promise<Response>((resolve) => {
          finish = resolve
        })
      if (path === '/admin/channels') return Response.json(rows)
      if (path === '/admin/leases?all=true') return Response.json([])
      return Response.json({ status: 'ok', global_limit: null })
    })
    render(<App />)
    const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
    click('上游渠道')
    fireEvent.change(screen.getByLabelText('管理员令牌'), { target: { value: 'synthetic' } })
    click('授权管理')
    await screen.findByText('demo')
    click('测活 · demo')
    if (!scenario.startsWith('late')) {
      await act(async () => {
        finish(Response.json({}))
      })
      click('API Key')
      await act(async () => {
        click('上游渠道')
      })
      screen.getByText(/可达 · 耗时/)
    }
    if (scenario !== 'replaced') {
      rows = []
      await act(async () => {
        click('刷新')
      })
      screen.getByText(/尚未配置渠道/)
    }
    rows = [{ ...channel, revision: scenario === 'replaced' ? 2 : 1 }]
    await act(async () => {
      click('刷新')
    })
    if (scenario.startsWith('late')) {
      const stale = finish
      click('测活 · demo')
      expect(finish).not.toBe(stale)
      await act(async () => {
        stale(Response.json({}, { status: scenario === 'late failure' ? 502 : 200 }))
      })
      screen.getByText('未测活')
      screen.getByText('检测')
      await act(async () => {
        finish(Response.json({}, { status: 502 }))
      })
      screen.getByText(/测活失败/)
      return
    }
    screen.getByText('未测活')
    expect((screen.getByRole('button', { name: '测活 · demo' }) as HTMLButtonElement).disabled).toBe(false)
  },
)

it.each([
  ['编辑', 'refresh'],
  ['删除', 'refresh'],
  ['编辑', '409'],
  ['删除', '409'],
  ['删除', '404'],
])('retires the open %s dialog on %s without replay', async (action, mode) => {
  let revision = 1
  const posts: string[] = []
  vi.stubGlobal('fetch', async (path: string, init: RequestInit) => {
    if (init.method === 'POST') {
      posts.push(path)
      expect(JSON.parse(String(init.body))).toMatchObject({ name: 'demo', revision: 1 })
      return Response.json(
        { error: mode === '409' ? 'channel_changed' : 'Not Found' },
        { status: Number(mode) },
      )
    }
    if (path === '/admin/channels' && revision > 1 && mode === '404') return Response.json([])
    if (path === '/admin/channels')
      return Response.json([
        { name: 'demo', revision, models: ['alpha'], type: 'ollama', base_url: 'http://localhost:11434' },
      ])
    if (path === '/admin/leases?all=true') return Response.json([])
    return Response.json({ status: 'ok', global_limit: null })
  })
  const dialog = HTMLDialogElement.prototype
  dialog.showModal = function () {
    this.open = true
  }
  dialog.close = function () {
    this.open = false
  }
  try {
    render(<App />)
    const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
    click('上游渠道')
    fireEvent.change(screen.getByLabelText('管理员令牌'), { target: { value: 'synthetic' } })
    click('授权管理')
    await screen.findByText('demo')
    click(action + ' · demo')
    const field = document.querySelector<HTMLInputElement>('[name=api_key]')
    if (action === '编辑') fireEvent.change(field!, { target: { value: 'synthetic' } })
    revision++
    await act(async () => {
      if (mode === 'refresh') fireEvent.focus(window)
      else click(action === '删除' ? '确认删除' : '保存')
    })
    screen.getByText(/请重新打开确认/)
    expect(document.querySelector('[name=api_key]')).toBeNull()
    expect(screen.queryByRole('button', { name: /确认删除|保存/ })).toBeNull()
    expect(posts).toEqual(
      mode === 'refresh' ? [] : ['/admin/channels/' + (action === '删除' ? 'delete' : 'update')],
    )
    click('返回列表')
    if (mode === '404') screen.getByText(/尚未配置渠道/)
    else screen.getByRole('button', { name: '编辑 · demo' })
  } finally {
    cleanup()
    Reflect.deleteProperty(dialog, 'showModal')
    Reflect.deleteProperty(dialog, 'close')
  }
})

it.each([
  ['启用', 409],
  ['禁用', 409],
  ['测活', 409],
  ['启用', 404],
  ['禁用', 404],
  ['测活', 404],
] as const)('requires explicit review after inline %s receives %i', async (action, status) => {
  const row = {
    name: 'demo',
    revision: 1,
    models: ['alpha'],
    disabled: action === '启用',
    type: 'ollama',
    base_url: 'http://localhost:11434',
  }
  const neighbour = { ...row, name: 'before' }
  let rows = [neighbour, row]
  const posts: object[] = []
  let offline = false
  vi.stubGlobal('fetch', async (path: string, init: RequestInit) => {
    if (init.method === 'POST') {
      posts.push(JSON.parse(String(init.body)))
      if (posts.length > 1) return Response.json({})
      rows = status === 409 ? [neighbour, { ...row, revision: 2, models: ['beta'] }] : [neighbour]
      offline = true
      return Response.json({ error: status === 409 ? 'channel_changed' : 'Not Found' }, { status })
    }
    if (path === '/admin/channels') return offline ? new Response(null, { status: 503 }) : Response.json(rows)
    if (path === '/admin/leases?all=true') return Response.json([])
    return Response.json({ status: 'ok', global_limit: null })
  })
  const dialog = HTMLDialogElement.prototype
  dialog.showModal = function () {
    this.open = true
  }
  dialog.close = function () {
    this.open = false
  }
  try {
    render(<App />)
    const button = (name: string) => screen.getByRole('button', { name }) as HTMLButtonElement
    fireEvent.click(button('上游渠道'))
    fireEvent.change(screen.getByLabelText('管理员令牌'), { target: { value: 'synthetic' } })
    fireEvent.click(button('授权管理'))
    await screen.findByText('demo')
    const tap = (label: string, time: number) => {
      const node = button(label)
      const event = createEvent.click(node, { detail: 1, clientX: 200, clientY: 601 })
      Object.defineProperty(event, 'timeStamp', { value: time })
      fireEvent(node, event)
    }
    await act(async () => { tap(action + ' · demo', 1000) })
    const panel = screen.getByRole('dialog')
    expect(panel.textContent).toContain('demo')
    expect(panel.textContent).toContain('未执行')
    expect(panel.textContent).toContain('读取失败')
    offline = false
    await act(async () => {
      fireEvent.click(button('重试'))
    })
    expect(panel.textContent).toContain(status === 409 ? 'beta' : '已移除')
    const current = status === 409 ? 'demo' : 'before'
    expect(button(action + ' · ' + current).disabled).toBe(true)
    tap('已核对，返回列表', 1150)
    expect(screen.getByRole('dialog')).toBe(panel)
    fireEvent.click(button(action + ' · ' + current))
    if (status === 409) rows = [neighbour, { ...row, revision: 3, models: ['gamma'] }]
    await act(async () => {
      fireEvent.focus(window)
    })
    if (status === 409) expect(panel.textContent).toContain('gamma')
    expect(posts).toEqual([{ name: 'demo', revision: 1 }])
    expect(screen.getByRole('dialog')).toBe(panel)
    fireEvent.click(button('已核对，返回列表'))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(document.activeElement?.tagName).toBe(status === 409 ? 'ARTICLE' : 'H1')
    expect(posts).toHaveLength(1)
    await act(async () => {
      fireEvent.click(button(action + ' · ' + current))
    })
    expect(posts).toEqual([
      { name: 'demo', revision: 1 },
      { name: current, revision: status === 409 ? 3 : 1 },
    ])
  } finally {
    cleanup()
    Reflect.deleteProperty(dialog, 'showModal')
    Reflect.deleteProperty(dialog, 'close')
  }
})
