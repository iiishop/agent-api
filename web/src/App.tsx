import { useEffect, useState } from 'react'

const pages = {
  总览: '',
  渠道: '请使用 CLI 登记渠道或查看已配置的模型。',
  '临时 Key': '请使用 CLI 按工单签发或吊销临时 Key。可在总览查询授权模型。',
  用量账本: '当前版本暂不提供用量明细。',
}
type Page = keyof typeof pages

function request(path: string, signal: AbortSignal, token?: string) {
  return fetch(path, {
    signal: AbortSignal.any([signal, AbortSignal.timeout(8000)]),
    cache: 'no-store',
    credentials: 'omit',
    redirect: 'error',
    headers: token ? { Authorization: `Bearer ${token}` } : {},
  })
}

// Schedule the next check only after the previous response has been consumed.
function poll(controller: AbortController, check: () => Promise<void>) {
  let timer: number | undefined
  async function run() {
    await check()
    if (!controller.signal.aborted) timer = window.setTimeout(run, 15000)
  }
  void run()
  return () => {
    controller.abort()
    window.clearTimeout(timer)
  }
}

function Health() {
  const [status, setStatus] = useState('检查中…')
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    async function check() {
      let healthy = false
      try {
        const response = await request('/healthz', signal)
        healthy = response.ok && (await response.json()).status === 'ok'
      } catch {
        // A timeout or invalid response also fails the health check.
      }
      if (!signal.aborted) setStatus(healthy ? '运行正常' : '健康检查失败')
    }
    return poll(controller, check)
  }, [])
  return <span role="status" className={status === '运行正常' ? 'ok' : ''}>网关 · {status}</span>
}

function readModels(body: unknown): string[] {
  if (!body || typeof body !== 'object' || !('object' in body) || body.object !== 'list'
      || !('data' in body) || !Array.isArray(body.data)) throw new Error()
  const ids = body.data.map((item): string => {
    if (item?.object !== 'model' || typeof item.id !== 'string' || !item.id.trim()) throw new Error()
    return item.id
  })
  return [...new Set(ids)]
}

function Overview() {
  const [draft, setDraft] = useState('')
  const [query, setQuery] = useState<{ token: string } | null>(null)
  const [models, setModels] = useState<string[]>([])
  const [message, setMessage] = useState('输入临时 Key，查看本次租约允许使用的模型。')

  function edit(value: string) {
    setDraft(value)
    setQuery(null)
    setModels([])
    setMessage(value ? '提交后查询授权模型。' : '输入临时 Key，查看本次租约允许使用的模型。')
  }

  useEffect(() => {
    if (!query) return
    const controller = new AbortController()
    const { signal } = controller
    async function load(token: string) {
      try {
        const response = await request('/v1/models', signal, token)
        if (signal.aborted) return
        if (response.status === 401 || response.status === 403) {
          setQuery(null)
          setDraft('')
          setModels([])
          setMessage('鉴权失败，请重新输入有效的临时 Key。')
          return
        }
        if (!response.ok) throw new Error()
        const ids = readModels(await response.json())
        if (signal.aborted) return
        setModels(ids)
        setMessage(ids.length ? `共 ${ids.length} 个可用模型` : '当前租约暂无可用模型。')
      } catch {
        if (signal.aborted) return
        setModels([])
        setMessage('无法读取模型，请检查网关连接后重试。')
      }
    }
    const { token } = query
    return poll(controller, () => load(token))
  }, [query])

  return <>
    <div className="heading"><h1>总览</h1><Health /></div>
    <section>
      <h2>可用模型</h2>
      <p id="hint">仅限临时 Key。离开总览即清除，查询后每 15 秒刷新。</p>
      <form autoComplete="off" onSubmit={event => {
        event.preventDefault()
        if (!draft.trim()) return
        setModels([])
        setMessage('正在查询…')
        setQuery({ token: draft.trim() })
      }}>
        <input type="password" aria-label="临时 Key" aria-describedby="hint"
          placeholder="粘贴临时 Key" autoComplete="off" value={draft}
          onChange={event => edit(event.target.value)} />
        <button disabled={!draft.trim()}>{query ? '刷新模型' : '查询模型'}</button>
        <button type="button" disabled={!draft} onClick={() => edit('')}>清除</button>
      </form>
      <p role="status">{message}</p>
      {models.length > 0 && <ul>{models.map(id => <li key={id}><code>{id}</code></li>)}</ul>}
    </section>
  </>
}

export function App() {
  const [page, setPage] = useState<Page>('总览')
  return <>
    <header>
      <strong>agent-api</strong>
      <nav aria-label="主导航">
        {(Object.keys(pages) as Page[]).map(name =>
          <button key={name} aria-current={page === name ? 'page' : undefined}
            onClick={() => setPage(name)}>{name}</button>)}
      </nav>
    </header>
    <main>{page === '总览' ? <Overview /> : <><h1>{page}</h1><p>{pages[page]}</p></>}</main>
  </>
}
