import { Alert, Button, Spin } from 'antd'
import ConversationPreview from './ConversationPreview'
import JsonViewer from './JsonViewer'
import type { LogDetailStatus } from './useLogDetail'

type Props = {
  log: { request_data?: unknown; response_data?: unknown; protocol?: string | null }
  status: LogDetailStatus
  onRetry: () => void
}

export default function LogDetailPayload({ log, status, onRetry }: Props) {
  if (status === 'loading') {
    return (
      <div style={{ display: 'grid', placeItems: 'center', minHeight: 240 }}>
        <Spin size="large" description="正在加载日志详情…" />
      </div>
    )
  }

  if (status === 'error') {
    return (
      <Alert
        type="error"
        showIcon
        title="获取日志详情失败"
        action={<Button size="small" onClick={onRetry}>重试</Button>}
      />
    )
  }

  return (
    <div style={{ display: 'flex', gap: 16, alignItems: 'stretch', flexWrap: 'wrap' }}>
      <JsonViewer
        title="Request Data"
        value={log.request_data}
        height="70vh"
        style={{ flex: '1 1 360px', minWidth: 320 }}
      />
      <JsonViewer
        title="Response Data"
        value={log.response_data}
        height="70vh"
        style={{ flex: '1 1 360px', minWidth: 320 }}
      />
      <ConversationPreview
        requestData={log.request_data}
        responseData={log.response_data}
        protocol={log.protocol}
      />
    </div>
  )
}
