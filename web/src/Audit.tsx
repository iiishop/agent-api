import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Icon, Refresh } from './Icon'
import { timestamp, statusText, quotaPercent } from './Leases'
import { endTime, useAudit, type AuditLease, type AuditReport } from './useAudit'
import { initialView, fmt, gap, labels, values } from './auditData'
import { focusEntry, type Entry, type Source } from './useDetail'
import { AuditChart } from './AuditChart'
import { Note } from './AuditTable'

function Facts({ lease: l }: { lease: AuditLease }) {
  const end = endTime(l)
  const { percent, label } = quotaPercent(l.used_tokens, l.quota)
  return (
    <section className="panel">
      <div className="facts">
        <div>
          <div className="cluster">
            <h2>{l.name}</h2>
            <span
              className={
                'status ' + (l.status === 'active' ? '' : l.status === 'unresolved' ? 'warn' : 'neutral')
              }
            >
              <i />
              {statusText[l.status]}
            </span>
          </div>
          <p>{l.purpose || '未填写用途'}</p>
          <code>ID　{l.id}</code>
        </div>
        <div className="times">
          <time>
            <span>生效</span>
            {timestamp(l.issued_at)}
          </time>
          <time>
            <span>{end.label}</span>
            {end.seconds == null ? '未记录' : timestamp(end.seconds)}
          </time>
          {l.status === 'revoked' && (
            <time>
              <span>原定到期</span>
              {timestamp(l.expires_at)}
            </time>
          )}
          <small>UTC</small>
        </div>
        <div>
          <span className="mini">累计用量 / 额度</span>
          <div className="readout">
            <span>
              <b>{fmt(l.used_tokens)}</b> / {fmt(l.quota)}
            </span>
            <small>{label}%</small>
          </div>
          <div className={percent >= 90 ? 'meter hot' : 'meter'}>
            <div style={{ width: percent + '%' }} />
          </div>
        </div>
      </div>
      {l.status === 'unresolved' && (
        <div className="notice warn">用量待对账，额度仍被占用。请按 README「额度与恢复」核对后刷新。</div>
      )}
    </section>
  )
}

interface Props {
  token: string
  invalidate: () => void
  checkHealth: () => void
  detail?: Entry
  restore?: Entry
  open: (id: string, source: Source) => void
  back: () => void
  list: () => void
}

function Report({
  report,
  detail,
  restore,
  open,
}: Pick<Props, 'detail' | 'restore' | 'open'> & { report: AuditReport }) {
  const source = (detail ?? restore)?.source
  const [view, setView] = useState(() =>
    initialView(report.today, !!detail, source && 'view' in source ? source.view : undefined),
  )
  const previous = useRef(report.today)
  useLayoutEffect(() => {
    const old = previous.current
    previous.current = report.today
    if (old !== report.today)
      setView((v) => (!v.pinned && v.day === old ? { ...v, day: report.today, end: report.today } : v))
  }, [report.today])
  useLayoutEffect(() => {
    if (restore) focusEntry(restore)
  }, [restore])
  const usage = report.lease ? report.total : report.today_usage
  return (
    <>
      {report.lease && <Facts lease={report.lease} />}
      <section className="panel" aria-label="Token 用量">
        <div className="summary">
          {values(usage).map((v, i) => (
            <div key={labels[i]}>
              <span>{i ? labels[i] : report.lease ? '累计 Token' : '今日 Token'}</span>
              <strong>{v}</strong>
            </div>
          ))}
        </div>
        <Note usage={usage} />
        <AuditChart report={report} view={view} change={setView} open={(id) => open(id, { view })} />
      </section>
    </>
  )
}

export function Audit(props: Props) {
  const { token, invalidate, detail, back, checkHealth, list } = props
  const state = useAudit(token, invalidate, detail?.id)
  const ready = state.status === 'ready' ? state : undefined
  const busy = state.status === 'loading' || !!ready?.busy
  const [feedback, setFeedback] = useState('')
  useEffect(() => {
    if (!feedback || busy) return
    const timer = setTimeout(() => setFeedback(''), 1500)
    return () => clearTimeout(timer)
  }, [busy, feedback])
  function reload() {
    if (busy) return
    setFeedback('已刷新')
    checkHealth()
    state.refresh()
  }
  const origin = detail?.source
  return (
    <div className="audit">
      <div className="title bar">
        {origin && (
          <button className="back" onClick={back}>
            <Icon name="chev" />
            返回{'view' in origin ? '总览' : origin.history ? '历史' : '有效列表'}
          </button>
        )}
        <div className="mini">
          {ready && (
            <>
              {ready.report.today} · UTC　读取于 {timestamp(ready.readAt / 1000)} UTC
            </>
          )}
        </div>
        <Refresh
          onClick={reload}
          busy={busy}
          result={state.status === 'error' || ready?.stale ? '失败' : feedback}
        />
      </div>
      {state.status === 'loading' && <p role="status">正在读取用量…</p>}
      {state.status === 'error' && (
        <div className="notice bad" role="alert">
          {state.message}
          {state.missing ? (
            <button onClick={list}>返回列表并刷新</button>
          ) : (
            <button onClick={reload}>重试</button>
          )}
        </div>
      )}
      {ready?.stale && (
        <div className="notice warn" role="alert">
          刷新失败，仍显示 {timestamp(ready.readAt / 1000)} UTC 的数据。<button onClick={reload}>重试</button>
        </div>
      )}
      {ready && <Report {...props} report={ready.report} />}
    </div>
  )
}
