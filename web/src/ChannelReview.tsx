import type { MouseEventHandler } from 'react'
import type { Channel } from './admin'
import { quota } from './Channels'
import { Panel, providers } from './Forms'
import type { ChannelConflict } from './useAdmin'

interface Props {
  conflict: ChannelConflict
  capturePointer: MouseEventHandler
  current?: Channel
  loading: boolean
  failed: boolean
  retry: () => void
  close: () => void
}

export function ChannelReview({ conflict, capturePointer, current, loading, failed, retry, close }: Props) {
  return (
    <Panel title="核对渠道" sheet={false} close={close} busy={loading} onClickCapture={capturePointer}>
      <div aria-live="polite">
        <p>
          <strong>{conflict.name}</strong> · 原版本 {conflict.revision}
        </p>
        <p className="notice warn">
          {conflict.removed ? '原渠道已移除' : '渠道配置已更改'}，本次{conflict.action}未执行。
        </p>
        {loading ? (
          <p role="status">正在读取最新配置…</p>
        ) : failed ? (
          <p role="alert">最新配置读取失败，已暂停操作。</p>
        ) : current ? (
          <div className="result">
            <strong>
              最新版本 {current.revision} · {current.disabled ? '已禁用' : '已启用'}
            </strong>
            <code>
              {providers[current.type]} · {current.base_url || '未配置地址'}
            </code>
            <code>模型 · {current.models.join('、')}</code>
            {current.has_api_key ? '凭据已配置' : '凭据未配置'} · 上限 {quota(current.quota)}
          </div>
        ) : (
          <p>当前状态 · 已移除</p>
        )}
      </div>
      <div className="foot">
        {failed ? (
          <button className="primary" disabled={loading} onClick={retry}>
            重试
          </button>
        ) : (
          <button className="primary" disabled={loading} onClick={close}>
            已核对，返回列表
          </button>
        )}
      </div>
    </Panel>
  )
}
