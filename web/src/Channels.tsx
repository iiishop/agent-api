import { useEffect, useState } from 'react'
import { describeError, type Channel } from './admin'
import type { useAdmin } from './useAdmin'
import { providers } from './Forms'
import { Icon } from './Icon'

export function quota(value?: number | null) {
  return value == null ? '不限' : value === 0 ? '0 · 禁止调用' : value.toLocaleString() + ' token'
}

export type ProbeResult = { target: string; message: string }

type Actions = {
  probes: Map<string, ProbeResult>
  recordProbe: (name: string, result: ProbeResult) => void
  channelAction: ReturnType<typeof useAdmin>['channelAction']
  disabled: boolean
  edit: (channel: Channel) => void
  remove: (name: string) => void
  mutate: ReturnType<typeof useAdmin>['mutate']
}

function ChannelRow({
  row,
  disabled,
  edit,
  remove,
  mutate,
  probes,
  recordProbe,
  channelAction,
}: Actions & { row: Channel }) {
  const target = JSON.stringify([row.type, row.base_url, row.has_api_key, row.models])
  const previous = probes.get(row.name)
  const probe = previous?.target === target ? previous.message : undefined
  const report = (message: string) => recordProbe(row.name, { target, message })
  const [feedback, setFeedback] = useState('')
  const action = channelAction(row.name)
  const testing = action === 'channels/probe'
  const toggling = action === 'channels/enable' || action === 'channels/disable'
  const i = Object.keys(providers).indexOf(row.type)
  useEffect(() => {
    if (!feedback) return
    const timer = setTimeout(() => setFeedback(''), 1500)
    return () => clearTimeout(timer)
  }, [feedback])
  function run(test: boolean) {
    const started = performance.now()
    const path = test ? 'channels/probe' : row.disabled ? 'channels/enable' : 'channels/disable'
    setFeedback('')
    void mutate(
      path,
      { name: row.name },
      () => {
        if (test) report('可达 · 耗时 ' + Math.round(performance.now() - started) + ' ms')
        setFeedback(test ? '可达' : row.disabled ? '已启用' : '已禁用')
      },
      (reason) => {
        if (test) report(describeError(reason, path))
        setFeedback(test ? '失败' : '未确认')
      },
    )
  }
  const locked = disabled || !!action
  const showingResult = feedback === '已启用' || feedback === '已禁用' || feedback === '未确认'
  const toggle = toggling ? '提交中' : showingResult ? feedback : row.disabled ? '启用' : '禁用'
  return (
    <article className="grid" aria-label={row.name}>
      <div>
        <div className="identity">
          <span className={'type c' + i}>
            <Icon name={i === 1 ? 'pipe' : i === 2 ? 'key' : 'box'} />
          </span>
          <div>
            <div className="name">{row.name}</div>
            <div className="desc">{providers[row.type]}</div>
          </div>
        </div>
        <code>{row.base_url || '未配置地址，仅列模型'}</code>
      </div>
      <div>
        <code>{row.models.join(' · ')}</code>
        <div className="desc">{row.has_api_key ? '凭据已配置' : '凭据未配置'}</div>
      </div>
      <div className={row.quota === 0 ? 'bad' : ''}>
        <span className="mobile">渠道上限 · token</span>
        {quota(row.quota)}
      </div>
      <div className="state">
        <span className={'status ' + (row.disabled ? 'neutral' : '')}>
          <i />
          {row.disabled ? '已禁用' : '已启用'}
        </span>
        <div role="status" className={'desc ' + (probe && !probe.startsWith('可达') ? 'bad' : '')}>
          {probe || '未测活'}
        </div>
      </div>
      <div className="act">
        <button
          disabled={locked || !row.base_url}
          aria-busy={testing}
          aria-label={'测活 · ' + row.name}
          onClick={() => run(true)}
        >
          <Icon name={feedback === '可达' ? 'check' : 'pulse'} />
          {testing ? '检测' : feedback === '可达' || feedback === '失败' ? feedback : '测活'}
        </button>
        <button
          className="toggle"
          disabled={locked || showingResult}
          aria-busy={toggling}
          aria-label={toggle + ' · ' + row.name}
          onClick={() => run(false)}
        >
          {toggle}
        </button>
        <button disabled={locked} aria-label={'编辑 · ' + row.name} onClick={() => edit(row)}>
          编辑
        </button>
        <button
          className="link danger"
          disabled={locked}
          aria-label={'删除 · ' + row.name}
          onClick={() => remove(row.name)}
        >
          <Icon name="trash" />
          <span>删除</span>
        </button>
      </div>
    </article>
  )
}

export function ChannelList({
  rows,
  revisions,
  ...actions
}: Actions & { rows: Channel[]; revisions: Record<string, number> }) {
  return (
    <>
      <div className="bar tools">
        <b>已配置渠道 · {rows.length}</b>
        <small>测活仅检查模型接口，不发起推理</small>
      </div>
      <section className="panel channels">
        {!rows.length ? (
          <div className="empty">尚未配置渠道，请先导入上游。</div>
        ) : (
          <>
            <div className="grid head">
              <div>渠道与地址</div>
              <div>模型与凭据</div>
              <div>上限 · token</div>
              <div>路由与测活</div>
              <div>操作</div>
            </div>
            {rows.map((row) => (
              <ChannelRow
                key={JSON.stringify([
                  row.name,
                  row.base_url,
                  row.type,
                  row.has_api_key,
                  row.models,
                  revisions[row.name],
                ])}
                row={row}
                {...actions}
              />
            ))}
          </>
        )}
      </section>
    </>
  )
}
