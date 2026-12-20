import { Icon, Title, Refresh } from './Icon'
import { useCallback, useEffect, useRef, useState } from 'react'
import { Console } from './Console'
import { Audit } from './Audit'
import { useDetail } from './useDetail'

const pages = ['API Key', 'Token 审计', '上游渠道', '模型查询'] as const
const icons = { 'API Key': 'key', 上游渠道: 'pipe', 'Token 审计': 'pulse', 模型查询: 'box' } as const
type Page = (typeof pages)[number]

function request(path: string, signal: AbortSignal, token?: string) {
  return fetch(path, {
    signal: AbortSignal.any([signal, AbortSignal.timeout(8000)]),
    cache: 'no-store',
    mode: 'same-origin',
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

function Health({ revision }: { revision: number }) {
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
      if (!signal.aborted) setStatus(healthy ? '网关正常' : '健康检查失败')
    }
    return poll(controller, check)
  }, [revision])
  return (
    <span role="status" className={status === '网关正常' ? 'ok' : ''}>
      <i className={status === '网关正常' ? '' : 'off'} />
      {status}
    </span>
  )
}

function readModels(body: unknown): string[] {
  if (
    !body ||
    typeof body !== 'object' ||
    !('object' in body) ||
    body.object !== 'list' ||
    !('data' in body) ||
    !Array.isArray(body.data)
  )
    throw new Error()
  const ids = body.data.map((item): string => {
    if (item?.object !== 'model' || typeof item.id !== 'string' || !item.id.trim()) throw new Error()
    return item.id
  })
  return [...new Set(ids)]
}

function Models({ refresh }: { refresh: () => void }) {
  const deadline = useRef<number | undefined>(undefined)
  const input = useRef<HTMLInputElement>(null)
  const [draft, setDraft] = useState('')
  const [query, setQuery] = useState<{ token: string } | null>(null)
  const [models, setModels] = useState<string[]>([])
  const [message, setMessage] = useState('输入临时 Key，查看本次租约允许使用的模型。')

  function edit(value: string) {
    deadline.current = undefined
    setDraft(value)
    setQuery(null)
    setModels([])
    setMessage(value ? '提交后查询授权模型。' : '输入临时 Key，查看本次租约允许使用的模型。')
  }

  useEffect(() => {
    if (!query) return
    const controller = new AbortController()
    const { signal } = controller
    let timer: number | undefined
    function clearLease() {
      if (signal.aborted) return
      controller.abort()
      edit('')
      setMessage('鉴权失败，请重新输入有效的临时 Key。')
      input.current?.focus()
    }
    function schedule(end: number) {
      clearTimeout(timer)
      deadline.current = end
      const delay = end - Date.now()
      if (delay <= 0) clearLease()
      else timer = window.setTimeout(() => schedule(end), Math.min(delay, 2147483647))
    }
    async function load(token: string) {
      try {
        const response = await request('/v1/models', signal, token)
        if (signal.aborted) return
        if (response.status === 401 || response.status === 403) {
          clearLease()
          return
        }
        if (!response.ok) throw new Error()
        const expiry = response.headers.get('X-Lease-Expires-At-Ms')
        if (expiry !== null && Number.isSafeInteger(Number(expiry))) schedule(Number(expiry))
        if (signal.aborted) return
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
    if (deadline.current !== undefined) schedule(deadline.current)
    if (signal.aborted) return
    const stop = poll(controller, () => load(token))
    return () => {
      stop()
      clearTimeout(timer)
    }
  }, [query])

  return (
    <>
      <div className="title bar">
        <Refresh
          onClick={() => {
            refresh()
            if (query) {
              setModels([])
              setMessage('正在查询…')
              setQuery({ ...query })
            }
          }}
        />
      </div>
      <section className="panel narrow enter">
        <h2>查询授权模型</h2>
        <p id="hint">仅限临时 Key。离开本页即清除，查询后每 15 秒刷新。</p>
        <form
          autoComplete="off"
          onSubmit={(event) => {
            event.preventDefault()
            if (!draft.trim()) return
            setModels([])
            setMessage('正在查询…')
            if (query) refresh()
            setQuery({ token: draft.trim() })
          }}
        >
          <label>
            临时 Key
            <input
              ref={input}
              type="password"
              spellCheck={false}
              aria-label="临时 Key"
              aria-describedby="hint"
              placeholder="粘贴临时 Key"
              autoComplete="off"
              value={draft}
              onChange={(event) => edit(event.target.value)}
            />
          </label>
          <div className="flex">
            <button className="primary" disabled={!draft.trim()}>
              {query ? '刷新模型' : '查询模型'}
            </button>
            <button type="button" disabled={!draft} onClick={() => edit('')}>
              清除
            </button>
          </div>
        </form>
        <p role="status">{message}</p>
        {models.length > 0 && (
          <ul>
            {models.map((id) => (
              <li key={id}>
                <code>{id}</code>
              </li>
            ))}
          </ul>
        )}
      </section>
    </>
  )
}

export function App() {
  const [page, setPage] = useState<Page>('API Key')
  const [revision, setRevision] = useState(0)
  const [token, authorize] = useState('')
  const [denied, setDenied] = useState(false)
  const [session, setSession] = useState(0)
  const route = useDetail(session)
  function navigate(next: Page) {
    route.clear()
    setPage(next)
  }
  const lock = useCallback((expired = false) => {
    authorize('')
    setDenied(expired)
    setSession((n) => n + 1)
  }, [])
  const invalidate = useCallback(() => lock(true), [lock])
  useEffect(() => {
    const leave = () => lock()
    window.addEventListener('pagehide', leave)
    return () => window.removeEventListener('pagehide', leave)
  }, [lock])
  const refresh = () => setRevision((n) => n + 1)
  return (
    <>
      <header>
        <div className="wrap flex" id="header">
          <div className="brand flex">
            <span className="symbol" aria-hidden="true">
              <i />
            </span>
            agent-api
          </div>
          <nav aria-label="主导航">
            {pages.map((name) => (
              <button
                key={name}
                aria-current={page === name ? 'page' : undefined}
                onClick={() => navigate(name)}
              >
                <Icon name={icons[name]} />
                {name}
              </button>
            ))}
          </nav>
          <div className="health flex">
            <Health revision={revision} />
            {token && (
              <button aria-label="退出管理" onClick={() => lock()}>
                <Icon name="exit" />
                <span>退出管理</span>
              </button>
            )}
          </div>
        </div>
      </header>
      <main className="wrap" id="main" key={session}>
        <Title text={route.detail && token ? '用量详情' : page} />
        {page === '模型查询' ? (
          <Models refresh={refresh} />
        ) : token ? (
          route.detail || page === 'Token 审计' ? (
            <Audit
              key={route.detail ? 'detail' : 'overview'}
              token={token}
              invalidate={invalidate}
              detail={route.detail}
              restore={route.restore}
              open={route.open}
              back={route.back}
              list={() => navigate('API Key')}
              checkHealth={refresh}
            />
          ) : (
            <Console
              openDetail={route.open}
              restore={route.restore}
              token={token}
              invalidate={invalidate}
              channels={page === '上游渠道'}
              checkHealth={refresh}
              showChannels={() => navigate('上游渠道')}
            />
          )
        ) : (
          <>
            <div className="title bar">
              <Refresh onClick={refresh} />
            </div>
            <section key={page} className="panel narrow enter">
              <h2>授权管理本机网关</h2>
              <p>使用启动网关时设置的 AGENT_API_ADMIN。仅在当前页面内存中保留，刷新浏览器后需重新授权。</p>
              <form
                autoComplete="off"
                onSubmit={(event) => {
                  event.preventDefault()
                  const input = event.currentTarget.querySelector('input')!
                  authorize(input.value.trim())
                  input.value = ''
                }}
              >
                <label>
                  管理员令牌
                  <input type="password" autoFocus={denied} spellCheck={false} autoComplete="off" required />
                </label>
                {denied && <p role="alert">授权失败或已失效，请重新输入管理员令牌。</p>}
                <div className="flex">
                  <button className="primary">授权管理</button>
                  <button type="button" className="link" onClick={() => setPage('模型查询')}>
                    只有临时 Key？查询模型
                  </button>
                </div>
              </form>
            </section>
          </>
        )}
      </main>
    </>
  )
}
