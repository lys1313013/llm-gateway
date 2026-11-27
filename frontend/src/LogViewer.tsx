import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button, Card, Col, DatePicker, Descriptions, Input, Modal, Popconfirm, Row, Select, Space, Statistic, Table, Tag, Tooltip, Typography, message } from 'antd'
import type { TableColumnsType } from 'antd'
import { ClusterOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import type { Dayjs } from 'dayjs'
import JsonViewer from './JsonViewer'
import ConversationPreview from './ConversationPreview'
import LogStatusTag from './LogStatusTag'
import { apiFetch, getCurrentUser } from './api'

const { Title, Text } = Typography

type LogRecord = {
  id: number
  created_at: string
  updated_at?: string
  model?: string | null
  provider_id?: number | null
  provider_name?: string | null
  is_stream: boolean
  protocol?: string | null
  status_code?: number | null
  processing_time_ms?: number | null
  prompt_tokens?: number | null
  completion_tokens?: number | null
  total_tokens?: number | null
  cache_creation_input_tokens?: number | null
  cache_read_input_tokens?: number | null
  target_url?: string | null
  request_data?: unknown
  response_data?: unknown
  request_headers?: unknown
  response_headers?: unknown
  error_message?: string | null
  session_id?: string | null
  last_message_preview?: string | null
}

const truncateId = (id: string, head = 8) =>
  id.length <= head + 3 ? id : `${id.slice(0, head)}…`

const protocolColor = (protocol?: string | null): string => {
  switch (protocol) {
    case 'anthropic': return 'orange'
    case 'responses': return 'purple'
    case 'openai':
    default:          return 'blue'
  }
}

type LogFilters = {
  model?: string
  protocol?: string
  status_code?: number
  request_search?: string
  response_search?: string
  start_time?: string
  end_time?: string
}

const LogViewer = () => {
  const canDelete = [1, 2].includes(getCurrentUser()?.role ?? 99)
  const [selectedIds, setSelectedIds] = useState<number[]>([])
  const [deleting, setDeleting] = useState(false)
  const deleteInFlight = useRef(false)
  const [currentPage, setCurrentPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [logs, setLogs] = useState<LogRecord[]>([])
  const [loading, setLoading] = useState(false)
  const [modalVisible, setModalVisible] = useState(false)
  const [currentLog, setCurrentLog] = useState<LogRecord | null>(null)
  const activeLogDetail = useRef<{ id: number; controller: AbortController } | null>(null)
  const [headersModalVisible, setHeadersModalVisible] = useState(false)
  const [filterModel, setFilterModel] = useState('')
  const [filterRequest, setFilterRequest] = useState('')
  const [filterResponse, setFilterResponse] = useState('')
  const [filterTimeRange, setFilterTimeRange] = useState<[Dayjs | null, Dayjs | null] | null>(null)
  const [appliedFilters, setAppliedFilters] = useState<LogFilters>({})
  const fetchSequence = useRef(0)
  const [filterProtocol, setFilterProtocol] = useState<string | undefined>(undefined)
  const [filterStatusCode, setFilterStatusCode] = useState<number | undefined>(undefined)
  const [statusCodeOptions, setStatusCodeOptions] = useState<number[]>([])
  const [total, setTotal] = useState(0)
  const [todayStats, setTodayStats] = useState({ requestCount: 0, promptTokens: 0, completionTokens: 0, totalTokens: 0 })

  const fetchTodayStats = async () => {
    try {
      const res = await apiFetch('/api/logs/today_stats')
      const result = await res.json()
      if (result.success) {
        setTodayStats({
          requestCount: result.data.total_requests,
          promptTokens: result.data.prompt_tokens,
          completionTokens: result.data.completion_tokens,
          totalTokens: result.data.total_tokens,
        })
      }
    } catch (e) {
      console.error('获取今日统计失败:', e)
    }
  }

  const fetchStatusCodes = async () => {
    try {
      const res = await apiFetch('/api/logs/status_codes')
      const result = await res.json()
      if (result.success && Array.isArray(result.data)) {
        setStatusCodeOptions(result.data as number[])
      }
    } catch (e) {
      console.error('获取状态码列表失败:', e)
    }
  }

  const fetchLogs = useCallback(async (page = 1, filters: LogFilters = {}, size = 20) => {
    const sequence = ++fetchSequence.current
    setLoading(true)
    try {
      const params = new URLSearchParams({
        limit: String(size),
        offset: String((page - 1) * size),
      })
      for (const [key, value] of Object.entries(filters)) {
        if (value !== undefined && value !== '') params.set(key, String(value))
      }
      const response = await apiFetch(`/api/logs?${params}`)
      const result = await response.json()
      if (sequence !== fetchSequence.current) return
      if (!response.ok || !result.success) {
        throw new Error(result.message || '获取日志失败')
      }
      if (result.success) {
        setLogs((result.data as LogRecord[]) ?? [])
        setTotal(result.total ?? 0)
      }
    } catch (error) {
      if (sequence !== fetchSequence.current) return
      console.error('获取日志失败:', error)
      message.error(error instanceof Error ? error.message : '获取日志失败')
    } finally {
      if (sequence === fetchSequence.current) setLoading(false)
    }
  }, [])

  useEffect(() => {
    // queueMicrotask 延迟到 effect 同步阶段之后执行，避免在 effect 体内同步 setState
    queueMicrotask(() => {
      void fetchLogs()
      void fetchTodayStats()
      void fetchStatusCodes()
    })
    return () => activeLogDetail.current?.controller.abort()
  }, [fetchLogs])

  const handlePageChange = (page: number, size: number) => {
    const nextPage = size === pageSize ? page : 1
    setSelectedIds([])
    setPageSize(size)
    setCurrentPage(nextPage)
    void fetchLogs(nextPage, appliedFilters, size)
  }

  const handleRefresh = () => {
    setSelectedIds([])
    setCurrentPage(1)
    void fetchLogs(1, appliedFilters, pageSize)
    void fetchTodayStats()
  }

  const handleSearch = () => {
    setSelectedIds([])
    const filters: LogFilters = {
      model: filterModel,
      protocol: filterProtocol,
      status_code: filterStatusCode,
      request_search: filterRequest,
      response_search: filterResponse,
      start_time: filterTimeRange?.[0]?.startOf('second').toISOString(),
      // Exclusive upper bound includes the entire selected second, even with microsecond DB timestamps.
      end_time: filterTimeRange?.[1]?.startOf('second').add(1, 'second').toISOString(),
    }
    setAppliedFilters(filters)
    setCurrentPage(1)
    void fetchLogs(1, filters, pageSize)
  }

  const handleResetFilters = () => {
    setSelectedIds([])
    setCurrentPage(1)
    setFilterModel('')
    setFilterRequest('')
    setFilterResponse('')
    setFilterTimeRange(null)
    setAppliedFilters({})
    setFilterProtocol(undefined)
    setFilterStatusCode(undefined)
    void fetchLogs(1, {}, pageSize)
  }

  const closeLogDetails = useCallback(() => {
    activeLogDetail.current?.controller.abort()
    activeLogDetail.current = null
    setHeadersModalVisible(false)
    setModalVisible(false)
  }, [])

  const handleViewDetails = useCallback(async (record: LogRecord) => {
    activeLogDetail.current?.controller.abort()
    const controller = new AbortController()
    activeLogDetail.current = { id: record.id, controller }
    setCurrentLog(record)
    setModalVisible(true)
    try {
      const res = await apiFetch(`/api/logs/${record.id}`, { signal: controller.signal })
      const result = await res.json()
      if (controller.signal.aborted) return
      if (!res.ok || !result.success || result.data?.id !== record.id) {
        throw new Error('日志详情响应无效')
      }
      setCurrentLog(result.data as LogRecord)
    } catch (e) {
      if (controller.signal.aborted) return
      console.error('获取日志详情失败:', e)
      message.error('获取日志详情失败')
    }
  }, [])

  const handleDelete = useCallback(async (ids: number[]) => {
    if (deleteInFlight.current || ids.length === 0) return
    deleteInFlight.current = true
    setDeleting(true)
    try {
      const res = await apiFetch('/api/logs', {
        method: 'DELETE',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ids }),
      })
      const result = await res.json()
      if (!res.ok || !result.success) throw new Error(result.message || '删除失败')
      const deleted = result.data.deleted_logs as number
      message.success(`已物理删除 ${deleted} 条日志`)
      setSelectedIds(previous => previous.filter(id => !ids.includes(id)))
      const detail = activeLogDetail.current
      if (detail && ids.includes(detail.id)) {
        closeLogDetails()
        setCurrentLog(null)
      }
      const nextPage = Math.min(currentPage, Math.max(1, Math.ceil((total - deleted) / pageSize)))
      setCurrentPage(nextPage)
      await Promise.all([fetchLogs(nextPage, appliedFilters, pageSize), fetchTodayStats(), fetchStatusCodes()])
    } catch (e) {
      console.error('删除日志失败:', e)
      message.error(e instanceof Error ? e.message : '删除日志失败')
    } finally {
      deleteInFlight.current = false
      setDeleting(false)
    }
  }, [closeLogDetails, currentPage, pageSize, total, appliedFilters, fetchLogs])

  const columns: TableColumnsType<LogRecord> = useMemo(
    () => [
      {
        title: '请求时间',
        dataIndex: 'created_at',
        key: 'created_at',
        width: 180,
        render: (text: string) => dayjs(text).format('YYYY-MM-DD HH:mm:ss'),
      },
      {
        title: '流式',
        dataIndex: 'is_stream',
        key: 'is_stream',
        width: 80,
        render: (isStream: boolean) => (
          <Tag color={isStream ? 'purple' : 'default'}>{isStream ? 'YES' : 'NO'}</Tag>
        ),
      },
      {
        title: '协议',
        dataIndex: 'protocol',
        key: 'protocol',
        width: 100,
        render: (protocol?: string | null) => {
          if (!protocol) return '-'
          return <Tag color={protocolColor(protocol)}>{protocol}</Tag>
        },
      },
      {
        title: '供应商',
        dataIndex: 'provider_name',
        key: 'provider_name',
        width: 130,
        render: (name?: string | null) => name || '-',
      },
      {
        title: '模型',
        dataIndex: 'model',
        key: 'model',
        width: 150,
      },
      {
        title: '状态码',
        dataIndex: 'status_code',
        key: 'status_code',
        width: 120,
        render: (code: number | null | undefined, record: LogRecord) => (
          <LogStatusTag statusCode={code} errorMessage={record.error_message} />
        ),
      },
      {
        title: '耗时',
        dataIndex: 'processing_time_ms',
        key: 'processing_time_ms',
        width: 110,
        align: 'right',
        render: (value?: number | null) => {
          if (value == null) return '-'
          return `${(value / 1000).toFixed(2)}s`
        },
      },
      {
        title: '输入 Token',        dataIndex: 'prompt_tokens',
        key: 'prompt_tokens',
        width: 90,
        align: 'right',
        render: (v?: number | null) => v ?? '-',
      },
      {
        title: '输入（命中缓存）',
        dataIndex: 'cache_read_input_tokens',
        key: 'cache_read_input_tokens',
        width: 90,
        align: 'right',
        render: (v?: number | null) => v ?? '-',
      },
      {
        title: '输出 Token',
        dataIndex: 'completion_tokens',
        key: 'completion_tokens',
        width: 90,
        align: 'right',
        render: (v?: number | null) => v ?? '-',
      },
      {
        title: '总 Token',
        dataIndex: 'total_tokens',
        key: 'total_tokens',
        width: 90,
        align: 'right',
        render: (v?: number | null) => v ?? '-',
      },
      {
        title: 'Token/s',
        key: 'tokens_per_sec',
        width: 90,
        align: 'right',
        render: (_, record) => {
          const output = record.completion_tokens
          const ms = record.processing_time_ms
          if (!output || !ms || ms === 0) return '-'
          return (output / (ms / 1000)).toFixed(1)
        },
      },
      {
        title: '最近消息',
        dataIndex: 'last_message_preview',
        key: 'last_message_preview',
        width: 300,
        render: (text?: string | null) => {
          if (!text) return <Text type="secondary">-</Text>
          return (
            <Tooltip title={text} mouseEnterDelay={0.4} overlayStyle={{ maxWidth: 520 }}>
              <Text
                ellipsis
                style={{ maxWidth: 260, display: 'inline-block', whiteSpace: 'nowrap' }}
              >
                {text}
              </Text>
            </Tooltip>
          )
        },
      },
      {
        title: '会话 ID',
        dataIndex: 'session_id',
        width: 170,
        render: (sid?: string | null) => {
          if (!sid) return <Text type="secondary">-</Text>
          return (
            <Tooltip title={sid} mouseEnterDelay={0.4}>
              <Button
                type="link"
                size="small"
                style={{ padding: 0, fontFamily: 'monospace', fontSize: 12 }}
                onClick={() => { window.location.hash = `#/sessions/${sid}` }}
              >
                {truncateId(sid)}
              </Button>
            </Tooltip>
          )
        },
      },
      {
        title: '操作',
        key: 'action',
        width: 160,
        render: (_, record) => (
          <Space size={4}>
            <Button type="link" size="small" onClick={() => handleViewDetails(record)}>
              查看详情
            </Button>
            {canDelete && <Popconfirm
              title={`确定物理删除日志 #${record.id} 吗？此操作不可恢复。`}
              okText="删除"
              okButtonProps={{ danger: true }}
              cancelText="取消"
              onConfirm={() => handleDelete([record.id])}
            >
              <Button type="link" size="small" danger disabled={deleting}>删除</Button>
            </Popconfirm>}
          </Space>
        ),
      },
    ],
    [handleViewDetails, handleDelete, canDelete, deleting],
  )

  return (
    <div inert={deleting}>
      <div
        style={{
          marginBottom: '24px',
          display: 'flex',
          justifyContent: 'space-between',
          alignItems: 'center',
        }}
      >
        <Title level={2} style={{ margin: 0 }}>
          请求日志
        </Title>
        <Space>
          <Button type="primary" onClick={handleRefresh} loading={loading}>
            刷新
          </Button>
        </Space>
      </div>

      <Row gutter={[16, 16]} style={{ marginBottom: 24 }}>
        <Col span={6}>
          <Card><Statistic title="今日请求次数" value={todayStats.requestCount} /></Card>
        </Col>
        <Col span={6}>
          <Card><Statistic title="今日总计 Token" value={todayStats.totalTokens} /></Card>
        </Col>
        <Col span={6}>
          <Card><Statistic title="今日输入 Token" value={todayStats.promptTokens} /></Card>
        </Col>
        <Col span={6}>
          <Card><Statistic title="今日输出 Token" value={todayStats.completionTokens} /></Card>
        </Col>
      </Row>

      <Card style={{ marginBottom: 16 }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12, alignItems: 'center' }}>
          <Space wrap>
            <Input
              placeholder="搜索模型"
              value={filterModel}
              onChange={e => setFilterModel(e.target.value)}
              onPressEnter={handleSearch}
              allowClear
              style={{ width: 200 }}
            />
            <Select
              placeholder="协议"
              value={filterProtocol}
              onChange={v => setFilterProtocol(v)}
              allowClear
              style={{ width: 140 }}
              options={[
                { value: 'openai', label: 'OpenAI' },
                { value: 'anthropic', label: 'Anthropic' },
                { value: 'responses', label: 'Responses' },
              ]}
            />
            <Select
              placeholder="状态码"
              value={filterStatusCode}
              onChange={v => setFilterStatusCode(v)}
              allowClear
              style={{ width: 120 }}
              options={statusCodeOptions.map(code => ({ value: code, label: String(code) }))}
            />
            <Input
              aria-label="搜索请求参数"
              placeholder="搜索请求参数"
              value={filterRequest}
              onChange={e => setFilterRequest(e.target.value)}
              onPressEnter={handleSearch}
              allowClear
              style={{ width: 240 }}
            />
            <Input
              aria-label="搜索返回参数"
              placeholder="搜索返回参数"
              value={filterResponse}
              onChange={e => setFilterResponse(e.target.value)}
              onPressEnter={handleSearch}
              allowClear
              style={{ width: 240 }}
            />
            <DatePicker.RangePicker
              value={filterTimeRange}
              onChange={value => setFilterTimeRange(value)}
              showTime
              format="YYYY-MM-DD HH:mm:ss"
              placeholder={['开始时间', '结束时间']}
              allowEmpty={[true, true]}
              style={{ width: 'min(380px, 100%)' }}
            />
            <Button type="primary" onClick={handleSearch} loading={loading}>
              搜索
            </Button>
            <Button onClick={handleResetFilters}>重置</Button>
          </Space>
        </div>
      </Card>

      <Card>
        {canDelete && (
          <Space wrap style={{ marginBottom: 16 }}>
            <Text>已选 {selectedIds.length} 条</Text>
            <Popconfirm
              title={`确定物理删除选中的 ${selectedIds.length} 条日志？`}
              description="将永久删除日志及其请求、响应内容，此操作不可恢复。"
              okText="删除"
              okButtonProps={{ danger: true }}
              cancelText="取消"
              disabled={selectedIds.length === 0 || loading || deleting}
              onConfirm={() => handleDelete(selectedIds)}
            >
              <Button danger disabled={selectedIds.length === 0 || loading} loading={deleting}>
                删除所选
              </Button>
            </Popconfirm>
            {selectedIds.length > 0 && <Button onClick={() => setSelectedIds([])}>取消选择</Button>}
          </Space>
        )}
        <Table
          size="small"
          components={{
            header: { cell: (props: React.ThHTMLAttributes<HTMLTableCellElement>) => <th {...props} style={{ ...props.style, fontSize: 12 }} /> },
            body:   { cell: (props: React.TdHTMLAttributes<HTMLTableCellElement>) => <td {...props} style={{ ...props.style, fontSize: 12 }} /> },
          }}
          columns={columns}
          dataSource={logs}
          rowKey="id"
          rowSelection={canDelete ? {
            selectedRowKeys: selectedIds,
            onChange: keys => setSelectedIds(keys.map(Number)),
            getCheckboxProps: () => ({
              disabled: loading || deleting,
            }),
          } : undefined}
          loading={loading || deleting}
          pagination={{
            pageSize,
            current: currentPage,
            total,
            showTotal: (t) => `共 ${t} 条`,
            showSizeChanger: true,
            pageSizeOptions: [20, 50, 100, 200, 500],
            onChange: handlePageChange,
          }}
        />
      </Card>

      <Modal
        title={
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, alignItems: 'center', justifyContent: 'space-between', paddingRight: 32 }}>
            <span>{`日志详情 - ID: ${currentLog?.id ?? ''}`}</span>
            <Space wrap>
              {currentLog?.session_id && (
                <Button
                  size="small"
                  icon={<ClusterOutlined />}
                  onClick={() => {
                    const sid = currentLog.session_id
                    if (sid) window.location.hash = `#/sessions/${sid}`
                  }}
                >
                  查看该会话
                </Button>
              )}
              <Button size="small" onClick={() => setHeadersModalVisible(true)}>
                查看请求头
              </Button>
              {currentLog && canDelete && (
                <Popconfirm
                  title={`确定物理删除日志 #${currentLog.id} 吗？此操作不可恢复。`}
                  okText="删除"
                  okButtonProps={{ danger: true }}
                  cancelText="取消"
                  onConfirm={() => handleDelete([currentLog.id])}
                >
                  <Button size="small" danger disabled={deleting}>删除该日志</Button>
                </Popconfirm>
              )}
            </Space>
          </div>
        }
        open={modalVisible}
        onCancel={closeLogDetails}
        footer={null}
        width="100%"
        style={{ top: 0, maxWidth: 'none', height: '100dvh', margin: 0 }}
        styles={{
          container: {
            display: 'flex',
            flexDirection: 'column',
            height: '100%',
            borderRadius: 0,
          },
          body: {
            flex: 1,
            minHeight: 0,
            overflowY: 'auto',
            paddingTop: 12,
          },
        }}
      >
        {currentLog && (
          <div>
            <Descriptions bordered size="small" column={4} style={{ marginBottom: 16 }}>
              <Descriptions.Item label="请求时间">
                {dayjs(currentLog.created_at).format('YYYY-MM-DD HH:mm:ss')}
              </Descriptions.Item>
              <Descriptions.Item label="是否流式">
                <Tag>{currentLog.is_stream ? 'YES' : 'NO'}</Tag>
              </Descriptions.Item>
              <Descriptions.Item label="协议">
                <Tag color={protocolColor(currentLog.protocol)}>
                  {currentLog.protocol || '-'}
                </Tag>
              </Descriptions.Item>
              <Descriptions.Item label="供应商">
                {currentLog.provider_name || '-'}
              </Descriptions.Item>
              <Descriptions.Item label="状态码">
                <LogStatusTag statusCode={currentLog.status_code} errorMessage={currentLog.error_message} />
              </Descriptions.Item>

              <Descriptions.Item label="模型">{currentLog.model || '-'}</Descriptions.Item>
              <Descriptions.Item label="耗时 (ms)">
                {currentLog.processing_time_ms ?? '-'}
              </Descriptions.Item>
              <Descriptions.Item label="Tokens">
                <Space orientation="vertical" size={0}>
                  <Text><strong>输入（未命中缓存）:</strong> {currentLog.prompt_tokens ?? '-'}</Text>
                  <Text><strong>输入（命中缓存）:</strong> {currentLog.cache_read_input_tokens ?? '-'}</Text>
                  <Text><strong>输出:</strong> {currentLog.completion_tokens ?? '-'}</Text>
                  <Text><strong>总计:</strong> {currentLog.total_tokens ?? '-'}</Text>
                  <Text><strong>缓存创建:</strong> {currentLog.cache_creation_input_tokens ?? '-'}</Text>
                </Space>
              </Descriptions.Item>
              <Descriptions.Item label="目标 URL">
                {currentLog.target_url || '-'}
              </Descriptions.Item>
            </Descriptions>

            {currentLog.error_message && (
              <div style={{ marginBottom: 16 }}>
                <Text type="danger">
                  <strong>错误信息:</strong> {currentLog.error_message}
                </Text>
              </div>
            )}

            <div
              style={{
                display: 'flex',
                gap: 16,
                alignItems: 'stretch',
                flexWrap: 'wrap',
              }}
            >
              <JsonViewer
                title="Request Data"
                value={currentLog.request_data}
                height="70vh"
                style={{ flex: '1 1 360px', minWidth: 320 }}
              />
              <JsonViewer
                title="Response Data"
                value={currentLog.response_data}
                height="70vh"
                style={{ flex: '1 1 360px', minWidth: 320 }}
              />
              <ConversationPreview
                requestData={currentLog.request_data}
                responseData={currentLog.response_data}
                protocol={currentLog.protocol}
              />
            </div>
          </div>
        )}
      </Modal>

      <Modal
        title={`请求头 - 日志 ID: ${currentLog?.id ?? ''}`}
        open={headersModalVisible}
        onCancel={() => setHeadersModalVisible(false)}
        footer={null}
        width="min(72vw, 1100px)"
        style={{ top: 48 }}
        styles={{
          body: {
            maxHeight: 'calc(86vh - 88px)',
            overflowY: 'auto',
            paddingTop: 12,
          },
        }}
      >
        <div
          style={{
            display: 'flex',
            gap: 16,
            alignItems: 'stretch',
            flexWrap: 'wrap',
          }}
        >
          <JsonViewer title="Request Headers" value={currentLog?.request_headers} height="60vh" />
          <JsonViewer title="Response Headers" value={currentLog?.response_headers} height="60vh" />
        </div>
      </Modal>
    </div>
  )
}

export default LogViewer
