import { lazy, Suspense, useEffect, useState } from 'react'
import { Alert, Button, Card, Col, DatePicker, Row, Spin, Statistic, Table, Typography, theme } from 'antd'
import type { TableColumnsType } from 'antd'
import { ReloadOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import type { Dayjs } from 'dayjs'
import { apiFetch } from './api'
import KeyUsageTable, { type KeyStat } from './KeyUsageTable'

const { RangePicker } = DatePicker
const { Title } = Typography
const Column = lazy(() => import('./statsCharts').then(({ Column }) => ({ default: Column })))
const Pie = lazy(() => import('./statsCharts').then(({ Pie }) => ({ default: Pie })))
const chartLoading = <Spin style={{ display: 'grid', placeItems: 'center', height: 400 }} />

type DailyStat = {
  date: string
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
}

type ModelStat = {
  model: string
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
}

type HourlyStat = {
  hour: number
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
}

type Stats = {
  daily: DailyStat[]
  hourly: HourlyStat[]
  models: ModelStat[]
  api_keys?: KeyStat[]
}

const TokenStats = () => {
  const [stats, setStats] = useState<Stats>()
  const [keyId, setKeyId] = useState<number>()
  const [loading, setLoading] = useState(true)
  const [failed, setFailed] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const { token } = theme.useToken()

  const [dateRange, setDateRange] = useState<[Dayjs, Dayjs]>([dayjs(), dayjs()])
  const start = dateRange[0].format('YYYY-MM-DD')
  const end = dateRange[1].format('YYYY-MM-DD')
  const isSingleDay = start === end

  const presets: { label: string; value: [Dayjs, Dayjs] }[] = [
    { label: '今天', value: [dayjs(), dayjs()] },
    { label: '昨天', value: [dayjs().subtract(1, 'day'), dayjs().subtract(1, 'day')] },
    { label: '近 7 天', value: [dayjs().subtract(6, 'day'), dayjs()] },
    { label: '近 30 天', value: [dayjs().subtract(29, 'day'), dayjs()] },
    { label: '近 90 天', value: [dayjs().subtract(89, 'day'), dayjs()] },
    { label: '近 6 个月', value: [dayjs().subtract(6, 'month').add(1, 'day'), dayjs()] },
  ]

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    const query = new URLSearchParams({ start_date: start, end_date: end })
    if (keyId !== undefined) query.set('api_key_id', String(keyId))

    queueMicrotask(async () => {
      if (signal.aborted) return
      setLoading(true)
      setFailed(false)
      try {
        const response = await apiFetch('/api/stats/daily_tokens?' + query, { signal })
        const result = await response.json()
        if (!result.success || (keyId !== undefined && !result.data.api_keys)) {
          throw new Error('获取统计数据失败')
        }
        if (!signal.aborted) setStats(result.data)
      } catch {
        if (!signal.aborted) {
          setStats(undefined)
          setFailed(true)
        }
      } finally {
        if (!signal.aborted) setLoading(false)
      }
    })
    return () => controller.abort()
  }, [start, end, keyId, refresh])

  const dailyData = stats?.daily ?? []
  const hourlyData = stats?.hourly ?? []
  const modelData = stats?.models ?? []
  const selected = stats?.api_keys?.find(row => row.api_key_id === keyId)

  // Calculate totals for cards
  const sourceData = isSingleDay ? hourlyData : dailyData
  const totalRequests = sourceData.reduce((sum, item) => sum + item.request_count, 0)
  const totalPromptTokens = sourceData.reduce((sum, item) => sum + item.prompt_tokens, 0)
  const totalCompletionTokens = sourceData.reduce((sum, item) => sum + item.completion_tokens, 0)
  const totalTokens = sourceData.reduce((sum, item) => sum + item.total_tokens, 0)

  // Chart configuration
  // Transform data for stacked column chart
  const chartData = dailyData.flatMap(item => [
    { date: item.date, type: '输入 Token', value: item.prompt_tokens },
    { date: item.date, type: '输出 Token', value: item.completion_tokens }
  ])

  const config = {
    data: chartData,
    xField: 'date',
    yField: 'value',
    colorField: 'type',
    stack: true,
    height: 400,
    legend: {
      position: 'top-left' as const,
    },
    tooltip: {
      title: 'Tokens'
    }
  }

  const hourlyChartData = hourlyData.map(item => ({
    ...item,
    hourLabel: `${item.hour}`,
  }))

  const hourlyChartSeries = hourlyChartData.flatMap(item => [
    { hour: item.hourLabel, type: '输入 Token', value: item.prompt_tokens },
    { hour: item.hourLabel, type: '输出 Token', value: item.completion_tokens }
  ])

  // Find peak hour for annotation
  const maxHourlyTotal = hourlyData.reduce((max, item) =>
    item.total_tokens > max ? item.total_tokens : max, 0)
  const maxHourLabel = hourlyData.find(h => h.total_tokens === maxHourlyTotal && maxHourlyTotal > 0)
    ? `${hourlyData.find(h => h.total_tokens === maxHourlyTotal)!.hour}`
    : null

  const hourlyConfig = {
    data: hourlyChartSeries,
    xField: 'hour',
    yField: 'value',
    colorField: 'type',
    stack: true,
    height: 400,
    legend: {
      position: 'top-left' as const,
    },
    tooltip: {
      title: 'Tokens'
    },
    label: {
      text: (d: { hour: string; type: string }) => {
        if (String(d.hour) === String(maxHourLabel) && d.type === '输出 Token') {
          return maxHourlyTotal.toLocaleString()
        }
        return ''
      },
      position: 'outside',
      style: {
        fontSize: 13,
        fontWeight: 'bold' as const,
        dy: -8,
      },
    },
  }

  const columns: TableColumnsType<DailyStat> = [
    {
      title: '日期',
      dataIndex: 'date',
      key: 'date',
      sorter: (a: DailyStat, b: DailyStat) => a.date.localeCompare(b.date),
      defaultSortOrder: 'descend' as const,
    },
    {
      title: '请求次数',
      dataIndex: 'request_count',
      key: 'request_count',
    },
    {
      title: '输入 Token',
      dataIndex: 'prompt_tokens',
      key: 'prompt_tokens',
    },
    {
      title: '输出 Token',
      dataIndex: 'completion_tokens',
      key: 'completion_tokens',
    },
    {
      title: '总计 Tokens',
      dataIndex: 'total_tokens',
      key: 'total_tokens',
    },
  ]

  const hourlyColumns: TableColumnsType<HourlyStat> = [
    {
      title: '小时',
      dataIndex: 'hour',
      key: 'hour',
      render: (hour: number) => `${hour.toString().padStart(2, '0')}:00`,
    },
    {
      title: '请求次数',
      dataIndex: 'request_count',
      key: 'request_count',
    },
    {
      title: '输入 Token',
      dataIndex: 'prompt_tokens',
      key: 'prompt_tokens',
    },
    {
      title: '输出 Token',
      dataIndex: 'completion_tokens',
      key: 'completion_tokens',
    },
    {
      title: '总计 Tokens',
      dataIndex: 'total_tokens',
      key: 'total_tokens',
    },
  ]

  // Hourly table: drop empty hours and sort newest first
  const hourlyTableData = hourlyData
    .filter(h => h.request_count > 0)
    .sort((a, b) => b.hour - a.hour)

  const modelTotal = modelData.reduce((s, m) => s + m.total_tokens, 0)
  const pieConfig = {
    data: modelData,
    angleField: 'total_tokens',
    colorField: 'model',
    radius: 0.65,
    innerRadius: 0.35,
    height: 450,
    label: {
      text: (d: ModelStat) => {
        const pct = (d.total_tokens / modelTotal) * 100
        if (pct < 5) return ''
        return `${d.model}\n${pct.toFixed(1)}%`
      },
      position: 'outside',
      labelSpacing: 8,
      style: { fontSize: 11 },
      connector: false,
    },
    labelTransform: [{ type: 'overlapHide' }],
    tooltip: {
      title: (d: ModelStat) => d.model,
      items: [
        { field: 'total_tokens', name: 'Total Tokens', valueFormatter: (v: number) => v.toLocaleString() },
      ],
    },
    legend: {
      color: {
        title: false,
        position: 'bottom',
        rowPadding: 15,
      },
    },
  }

  return (
    <div>
      <div style={{ marginBottom: 24, display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <Title level={3} style={{ margin: 0 }}>Token 消耗统计</Title>
        <div style={{ display: 'flex', gap: 8 }}>
          <RangePicker
            value={dateRange}
            onChange={dates => { if (dates?.[0] && dates[1]) setDateRange([dates[0], dates[1]]) }}
            presets={presets}
            allowClear={false}
          />
          <Button icon={<ReloadOutlined />} loading={loading} onClick={() => setRefresh(n => n + 1)}>刷新</Button>
        </div>
      </div>

      {keyId !== undefined && (
        <Alert type="info" style={{ marginBottom: 16 }}
          title={`当前仅统计 API Key #${keyId} ${selected?.key_name ?? ''} ${selected?.key_prefix ?? ''}`}
          action={<Button size="small" onClick={() => setKeyId(undefined)}>查看全部 Key</Button>}
        />
      )}
      {failed && <Alert type="error" showIcon title="获取统计数据失败，请刷新重试" />}
      <div hidden={failed}>
        <Row gutter={[16, 16]} style={{ marginBottom: 24 }}>
          <Col span={6}>
            <Card>
              <Statistic title="总请求次数" value={totalRequests} loading={loading} />
            </Card>
          </Col>
          <Col span={6}>
            <Card>
              <Statistic title="总计 Tokens" value={totalTokens} loading={loading} />
            </Card>
          </Col>
          <Col span={6}>
            <Card>
              <Statistic title="输入 Token" value={totalPromptTokens} loading={loading} />
            </Card>
          </Col>
          <Col span={6}>
            <Card>
              <Statistic title="输出 Token" value={totalCompletionTokens} loading={loading} />
            </Card>
          </Col>
        </Row>

        {keyId === undefined && !loading && stats && (
          stats.api_keys
            ? <KeyUsageTable rows={stats.api_keys} totalTokens={totalTokens} onSelect={setKeyId} />
            : <Alert type="info" showIcon title="当前后端尚未支持按 API Key 统计，升级后可查看新请求的用量。" style={{ marginBottom: 24 }} />
        )}

        <Row gutter={[16, 16]} style={{ marginBottom: 24 }}>
          <Col span={12}>
            <Card
              title={isSingleDay ? '每小时 Token 消耗趋势' : '每日 Token 消耗趋势'}
              loading={loading}
              style={{ height: '100%' }}
            >
              {isSingleDay ? (
                hourlyData.some(h => h.request_count > 0) ? (
                  <Suspense fallback={chartLoading}><Column {...hourlyConfig} /></Suspense>
                ) : (
                  <div style={{ height: 400, display: 'flex', justifyContent: 'center', alignItems: 'center', color: token.colorTextQuaternary }}>
                    暂无数据
                  </div>
                )
              ) : (
                dailyData.length > 0 ? (
                  <Suspense fallback={chartLoading}><Column {...config} /></Suspense>
                ) : (
                  <div style={{ height: 400, display: 'flex', justifyContent: 'center', alignItems: 'center', color: token.colorTextQuaternary }}>
                    暂无数据
                  </div>
                )
              )}
            </Card>
          </Col>
          <Col span={12}>
            <Card title="模型消耗占比" loading={loading} style={{ height: '100%', overflow: 'hidden' }}>
              {modelTotal > 0 ? (
                <Suspense fallback={chartLoading}><Pie {...pieConfig} /></Suspense>
              ) : (
                <div style={{ height: 400, display: 'flex', justifyContent: 'center', alignItems: 'center', color: token.colorTextQuaternary }}>
                  暂无数据
                </div>
              )}
            </Card>
          </Col>
        </Row>

        <Card title={isSingleDay ? '每小时详细数据' : '每日详细数据'} loading={loading}>
          {isSingleDay ? (
            <Table
              columns={hourlyColumns}
              dataSource={hourlyTableData}
              rowKey="hour"
              pagination={false}
              locale={{ emptyText: '暂无数据' }}
            />
          ) : (
            <Table
              columns={columns}
              dataSource={dailyData}
              rowKey="date"
              pagination={{ pageSize: 10 }}
            />
          )}
        </Card>
      </div>
    </div>
  )
}

export default TokenStats
