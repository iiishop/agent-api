import { useLayoutEffect, useId, useRef, useState } from 'react'
import { currentLease, type Lease } from './admin'
import { Icon } from './Icon'

export const statusText = {
  active: '有效',
  expired: '已到期',
  revoked: '已撤销',
  unresolved: '待对账',
  scheduled: '未生效',
  exhausted: '已耗尽',
}

export function quotaPercent(used: Lease['used_tokens'], quota: Lease['quota']) {
  if (used >= quota) return { percent: 100, label: 100 }
  const percent = (100 * Number(used)) / Number(quota)
  // Round half up using exact integers, even at an int64 rounding boundary.
  const limit = BigInt(quota)
  const rounded = (100n * BigInt(used) + limit / 2n) / limit
  const label = Math.min(99, Number(rounded))
  return { percent: percent >= 100 ? label : percent, label }
}

export function timestamp(seconds: number) {
  return new Date(seconds * 1000).toISOString().slice(0, 19).replace('T', ' ')
}

type Verify = () => Promise<{ leases: Lease[] } | undefined>
interface Controls {
  row: Lease
  disabled: boolean
  verify: Verify
}

export function Copy({ row, disabled, verify, field }: Controls & { field: 'key' | 'api_url' }) {
  const object = field === 'key' ? 'Key' : 'URL'
  const label = '复制 ' + object
  const [feedback, setFeedback] = useState('')
  const generation = useRef(0)
  const timer = useRef<number>(undefined)
  useLayoutEffect(() => {
    setFeedback('')
    return () => {
      generation.current++
      clearTimeout(timer.current)
    }
  }, [disabled, row[field]])
  async function copy() {
    if (disabled || currentLease(row).status !== 'active') return
    const ticket = ++generation.current
    clearTimeout(timer.current)
    const fresh = (await verify())?.leases.find((item) => item.id === row.id)
    if (ticket !== generation.current) return
    if (!fresh || currentLease(fresh).status !== 'active' || !fresh[field]) {
      setFeedback('')
      return
    }
    try {
      await navigator.clipboard.writeText(fresh[field])
      if (ticket !== generation.current) return
      setFeedback('已复制')
      timer.current = window.setTimeout(() => setFeedback(''), 1500)
    } catch {
      if (ticket === generation.current) {
        setFeedback('手动复制')
        timer.current = window.setTimeout(() => setFeedback(''), 30000)
      }
    }
  }
  const done = feedback === '已复制'
  const caption = done ? '已复制 ' + object : feedback || label
  return (
    <>
      <button
        className={'copy' + (done ? ' done' : '')}
        aria-live="polite"
        aria-label={caption + ' · ' + row.name + ' ' + row.id}
        disabled={disabled || !row[field]}
        onClick={copy}
      >
        <Icon name={done ? 'check' : 'copy'} />
        {caption}
      </button>
      {!disabled && feedback === '手动复制' && row[field] && (
        <div className="manual">
          <label>
            剪贴板不可用，请手动复制 {object}
            <input
              type="text"
              readOnly
              autoComplete="off"
              spellCheck={false}
              value={row[field]}
              onFocus={(event) => event.target.select()}
            />
          </label>
          <button onClick={() => setFeedback('')}>关闭</button>
        </div>
      )}
    </>
  )
}

function LeaseRow({
  row,
  audit,
  disabled,
  verify,
  remove,
  color,
  expanded,
  toggle,
  inspect,
}: Controls & {
  audit: boolean
  remove: (id: string) => void
  color: number
  expanded: boolean
  toggle: () => void
  inspect: (id: string) => void
}) {
  const copyDisabled = disabled || (row.key_available && !row.key)
  const id = useId()
  const { percent, label } = quotaPercent(row.used_tokens, row.quota)
  return (
    <article aria-label={row.name + ' ' + row.id}>
      <div className="grid">
        <div className="identity">
          <span className={'orb avatar c' + color}>
            <Icon name="key" />
          </span>
          <div>
            <button
              className="disclose"
              aria-controls={id}
              aria-expanded={expanded}
              title="查看模型与 ID"
              onClick={toggle}
            >
              <b className="name">{row.name}</b>
              <Icon name="chev" />
            </button>
            <div className="desc">{row.purpose || '未填写用途'}</div>
          </div>
        </div>
        <div className="state">
          <span className={'status ' + (!audit ? '' : row.status === 'unresolved' ? 'warn' : 'neutral')}>
            <i />
            {statusText[row.status] || '请刷新核对'}
          </span>
        </div>
        <div className="times">
          <span className="mobile">有效期 · UTC</span>
          <time>
            <span>生效</span>
            {timestamp(row.issued_at)}
          </time>
          <time>
            <span>到期</span>
            {timestamp(row.expires_at)}
          </time>
        </div>
        <div className="quota">
          <span className="mobile">Token 用量</span>
          <div className="readout">
            <span>
              <b>{row.used_tokens.toLocaleString()}</b>{' '}
              <span className="sub">/ {row.quota.toLocaleString()}</span>
            </span>
            <small className={percent >= 90 ? 'warn' : ''}>{label}%</small>
          </div>
          <div className={percent >= 90 ? 'meter hot' : 'meter'}>
            <div style={{ width: percent + '%' }} />
          </div>
          <button
            className="jump"
            data-entry={row.id}
            aria-label={'用量详情 · ' + row.name + ' ' + row.id}
            disabled={disabled}
            onClick={() => inspect(row.id)}
          >
            用量详情
            <Icon name="chev" />
          </button>
        </div>
        <div className="act">
          {audit ? (
            <>
              <span className="mobile">审计 ID</span>
              <code>{row.id}</code>
            </>
          ) : (
            <>
              {!row.key_available ? (
                <small>
                  旧 Key 无法回显
                  <br />
                  原值仍有效
                </small>
              ) : (
                <Copy row={row} disabled={copyDisabled} verify={verify} field="key" />
              )}
              <Copy row={row} disabled={copyDisabled} verify={verify} field="api_url" />
              <button
                className="link danger"
                aria-label={'撤销 · ' + row.name + ' ' + row.id}
                disabled={disabled}
                onClick={() => remove(row.id)}
              >
                <Icon name="trash" />
                <span>撤销</span>
              </button>
            </>
          )}
        </div>
      </div>
      <div id={id} className="details" aria-hidden={!expanded}>
        <div>
          <div className="extra">
            授权模型　<code>{row.models.join(' · ')}</code>　　 ID　<code>{row.id}</code>
          </div>
        </div>
      </div>
    </article>
  )
}

export function LeaseList({
  rows,
  disabled,
  verify,
  remove,
  audit,
  expanded,
  toggle,
  inspect,
}: {
  expanded: Set<string>
  toggle: (id: string) => void
  inspect: (id: string) => void
  rows: Lease[]
  disabled: boolean
  verify: Verify
  remove: (id: string) => void
  audit: boolean
}) {
  if (!rows.length) return <div className="panel empty">{audit ? '暂无历史记录' : '暂无有效 Key'}</div>
  return (
    <section className="panel keytable" aria-label={audit ? '历史 Key' : '有效 Key'}>
      <div className="grid head">
        <div>名称与用途</div>
        <div>状态</div>
        <div>有效期 · UTC</div>
        <div>Token 用量 / 上限</div>
        <div>{audit ? '审计 ID' : '操作'}</div>
      </div>
      {rows.map((row, i) => (
        <LeaseRow
          key={row.id}
          expanded={expanded.has(row.id)}
          toggle={() => toggle(row.id)}
          inspect={inspect}
          row={row}
          color={i % 5}
          audit={audit}
          disabled={disabled}
          verify={verify}
          remove={remove}
        />
      ))}
    </section>
  )
}
