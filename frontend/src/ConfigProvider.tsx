import { useCallback, useEffect, useState } from 'react'
import {
  Alert,
  Badge,
  Button,
  Card,
  Checkbox,
  Col,
  Drawer,
  Empty,
  Form,
  Input,
  Modal,
  Popconfirm,
  Progress,
  Row,
  Select,
  Skeleton,
  Space,
  Statistic,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd'
import type { TableColumnsType } from 'antd'
import { ClockCircleOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { apiFetch, getCurrentUser } from './api'
import { useTheme } from './theme/ThemeContext'

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

export type ProviderRecord = {
  id: number
  name: string
  openai_base_url: string | null
  anthropic_base_url: string | null
  responses_base_url: string | null
  has_api_key: boolean
  has_openai_admin_api_key: boolean
  remark: string | null
  quota_url: string | null
  quota_format: string | null
  has_quota_access_token: boolean
  has_quota_refresh_token: boolean
  quota_account_id: string | null
  is_active: boolean
  create_time: string
  update_time: string
}

type QuotaModel = {
  model_name: string
  status: number
  status_text: string
  interval_usage_count?: number
  interval_total_count?: number
  interval_used_percent: number
  interval_remains_ms?: number
  interval_start_time?: string
  interval_end_time?: string
  interval_window_seconds?: number
  weekly_usage_count?: number
  weekly_total_count?: number
  weekly_used_percent: number
  weekly_remains_ms?: number
  weekly_start_time?: string
  weekly_end_time?: string
  weekly_window_seconds?: number
  // false = 上游没有周窗口（如 ChatGPT Pro 只有一个窗口），隐藏该行；
  // undefined = 不确定（旧 format），照常显示
  weekly_present?: boolean
  monthly_used_percent?: number
  monthly_remains_ms?: number
  monthly_end_time?: string
}

type QuotaBalance = {
  is_available: boolean
  currency: string
  total: string
  granted: string
  topped_up: string
}

type OpenAIBilling = {
  month_utc: string
  costs?: Record<string, number>
  limit?: { currency: string; threshold_cents: number; enforcement: string }
  cost_error?: string
  limit_error?: string
}

type QuotaSnapshot = {
  display_type: 'model_remains' | 'balance' | 'openai_billing' | ''
  models?: QuotaModel[]
  balance?: QuotaBalance
  openai_billing?: OpenAIBilling
  last_error?: string
  fetched_at: string
}

type ProviderQuotaEntry = {
  provider_id: number
  provider_name: string
  has_config: boolean
  openai_billing?: boolean
  is_active: boolean
  present: boolean
  snapshot: QuotaSnapshot
}

// ---------------------------------------------------------------------------
// Constants
// ---------------------------------------------------------------------------

// 配额查询 format 值由预置产商携带，不在表单暴露。chatgpt 格式（ChatGPT
// 订阅，Codex OAuth）需要用户填 token 三件套。
const QUOTA_FORMAT_CHATGPT = 'chatgpt'

const QUOTA_POLL_INTERVAL_MS = 30_000

type ProviderPreset = {
  id: string
  name: string
  description?: string
  openai_base_url?: string
  anthropic_base_url?: string
  responses_base_url?: string
  quota_url?: string
  quota_format?: string
  remark?: string
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

const formatTime = (ms?: number): string => {
  if (!ms || ms <= 0) return '无限制'
  const totalSec = Math.floor(ms / 1000)
  const min = Math.floor(totalSec / 60)
  const hr = Math.floor(min / 60)
  const day = Math.floor(hr / 24)
  const month = Math.floor(day / 30)
  if (month > 0) return `${month}月${day % 30}天`
  if (day > 0) return `${day}天${hr % 24}时`
  if (hr > 0) return `${hr}小时${min % 60}分`
  if (min > 0) return `${min}分${totalSec % 60}秒`
  return `${totalSec}秒`
}

// Compact duration for inline quota display: 3h20m / 1d22h / 45m.
const formatDurationCompact = (ms?: number): string => {
  if (!ms || ms <= 0) return ''
  const totalMin = Math.floor(ms / 60000)
  const day = Math.floor(totalMin / 1440)
  const hr = Math.floor((totalMin % 1440) / 60)
  const min = totalMin % 60
  if (day > 0) return `${day}d${hr}h`
  if (hr > 0) return `${hr}h${min}m`
  return `${min}m`
}

const quotaStatusColor = (pct: number): string => {
  if (pct >= 90) return '#EF4444'
  if (pct >= 70) return '#F59E0B'
  if (pct >= 30) return '#3B82F6'
  return '#22C55E'
}

const remainingQuotaPercent = (usedPct: number): number => Math.min(100, Math.max(0, 100 - usedPct))

// 周期标签：上游声明了窗口长度（windowSec）就用真实长度（如 ChatGPT Pro
// 的主窗口不是 5h），否则回退到该槽位的默认叫法。
const windowLabel = (windowSec: number | undefined, fallback: string): string => {
  if (!windowSec || windowSec <= 0) return fallback
  if (windowSec % 604800 === 0) return `${windowSec / 604800}周`
  if (windowSec % 86400 === 0) return `${windowSec / 86400}天`
  if (windowSec % 3600 === 0) return `${windowSec / 3600}h`
  if (windowSec >= 60) return `${Math.round(windowSec / 60)}分`
  return `${windowSec}秒`
}

const summarizeSnapshot = (s?: QuotaSnapshot, showRemaining = false): { text: string; tone: 'success' | 'warning' | 'error' | 'default' } => {
  if (!s) return { text: '—', tone: 'default' }
  if (s.last_error) return { text: '拉取失败', tone: 'error' }
  if (s.display_type === 'balance' && s.balance) {
    return { text: `${s.balance.currency} ${s.balance.total}`, tone: 'success' }
  }
  if (s.display_type === 'openai_billing' && s.openai_billing) {
    const billing = s.openai_billing
    return {
      text: billing.costs ? `本月已用 ${formatOpenAICosts(billing.costs)}` : '本月费用拉取失败',
      tone: billing.cost_error || billing.limit_error ? 'warning' : 'success',
    }
  }
  if (s.display_type === 'model_remains' && s.models && s.models.length > 0) {
    const agg = aggregateModels(s.models)
    const worst = Math.max(agg.interval.usedPct, agg.weeklyPresent ? agg.weekly.usedPct : 0, agg.monthly?.usedPct ?? 0)
    const formatPercent = (usedPct: number) =>
      showRemaining ? `剩余 ${remainingQuotaPercent(usedPct)}%` : `${usedPct}%`
    const iRem = formatDurationCompact(agg.interval.remainsMs)
    const wRem = formatDurationCompact(agg.weekly.remainsMs)
    const mRem = formatDurationCompact(agg.monthly?.remainsMs)
    const weeklyPart = agg.weeklyPresent
      ? ` · ${windowLabel(agg.weekly.windowSec, '本周')} ${formatPercent(agg.weekly.usedPct)}${wRem ? ` ${wRem}` : ''}`
      : ''
    const monthlyPart = agg.monthly ? ` · 本月 ${formatPercent(agg.monthly.usedPct)}${mRem ? ` ${mRem}` : ''}` : ''
    return {
      text: `${windowLabel(agg.interval.windowSec, '5h')} ${formatPercent(agg.interval.usedPct)}${iRem ? ` ${iRem}` : ''}${weeklyPart}${monthlyPart}`,
      tone: worst >= 90 ? 'error' : worst >= 70 ? 'warning' : 'success',
    }
  }
  return { text: '—', tone: 'default' }
}

const billingNumber = new Intl.NumberFormat('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 4 })
const formatOpenAICosts = (costs: Record<string, number>) =>
  Object.entries(costs).map(([currency, amount]) => `${currency} ${billingNumber.format(amount)}`).join(' · ')

// Aggregates per-model quota into a single 5h / weekly (/ monthly) view.
// Uses the max-used-percent across models so the worst-case cycle is what
// shows. Monthly only appears when at least one model reports it.
type AggregatedCycle = {
  usedPct: number
  usage?: number
  total?: number
  start?: string
  end?: string
  remainsMs?: number
  windowSec?: number
}

type AggregatedQuota = {
  interval: AggregatedCycle
  weekly: AggregatedCycle
  // false 仅当上游明确说没有周窗口（weekly_present === false）
  weeklyPresent: boolean
  monthly?: AggregatedCycle
}

const aggregateModels = (models: QuotaModel[]): AggregatedQuota => {
  const pickMax = (ms: QuotaModel[], key: 'interval_used_percent' | 'weekly_used_percent' | 'monthly_used_percent'): QuotaModel =>
    ms.reduce((acc, x) => ((x[key] ?? 0) > (acc[key] ?? 0) ? x : acc), ms[0])
  const interval = pickMax(models, 'interval_used_percent')
  const weekly = pickMax(models, 'weekly_used_percent')
  // Monthly is optional (only OpenCode Go exposes it) — skip entirely when
  // no model reports it, so other providers render unchanged.
  const withMonthly = models.filter((m) => m.monthly_used_percent !== undefined)
  const monthly = withMonthly.length > 0 ? pickMax(withMonthly, 'monthly_used_percent') : undefined
  return {
    weeklyPresent: models.some((m) => m.weekly_present !== false),
    interval: {
      usedPct: interval.interval_used_percent,
      usage: interval.interval_usage_count,
      total: interval.interval_total_count,
      start: interval.interval_start_time,
      end: interval.interval_end_time,
      remainsMs: interval.interval_remains_ms,
      windowSec: interval.interval_window_seconds,
    },
    weekly: {
      usedPct: weekly.weekly_used_percent,
      usage: weekly.weekly_usage_count,
      total: weekly.weekly_total_count,
      start: weekly.weekly_start_time,
      end: weekly.weekly_end_time,
      remainsMs: weekly.weekly_remains_ms,
      windowSec: weekly.weekly_window_seconds,
    },
    ...(monthly && {
      monthly: {
        usedPct: monthly.monthly_used_percent ?? 0,
        end: monthly.monthly_end_time,
        remainsMs: monthly.monthly_remains_ms,
      },
    }),
  }
}

// ---------------------------------------------------------------------------
// Subcomponent: quota overview card
// ---------------------------------------------------------------------------

type OverviewProps = {
  entries: ProviderQuotaEntry[]
  kimiProviderIds: ReadonlySet<number>
  loading: boolean
  onRefreshOne: (providerId: number) => Promise<void>
  onOpenDetail: (providerId: number) => void
}

const QuotaOverviewCard = ({ entries, kimiProviderIds, loading, onRefreshOne, onOpenDetail }: OverviewProps) => {
  const { isDark } = useTheme()
  // 停用的产商不参与统计与展示；一个启用的都没有时整张卡不渲染
  const configured = entries.filter((e) => e.has_config && e.is_active)
  if (!entries.some((e) => e.is_active)) return null
  const successCount = configured.filter((e) => e.snapshot && !e.snapshot.last_error && e.snapshot.display_type).length
  const errorCount = configured.filter((e) => e.snapshot?.last_error).length
  const pendingCount = configured.length - successCount - errorCount

  return (
    <Card
      title="配额概览"
      variant="borderless"
      style={{ marginBottom: 16 }}
      extra={loading ? <Skeleton.Button active size="small" style={{ width: 80 }} /> : null}
    >
      {configured.length === 0 ? (
        <Empty
          description="暂无产商配置配额（选择带配额查询的预置产商即可启用）"
          image={Empty.PRESENTED_IMAGE_SIMPLE}
        />
      ) : (
        <>
          <Row gutter={16} style={{ marginBottom: 12 }}>
            <Col span={6}><Statistic title="已配置" value={configured.length} /></Col>
            <Col span={6}><Statistic title="正常" value={successCount} valueStyle={{ color: isDark ? '#4ade80' : '#16A34A' }} /></Col>
            <Col span={6}><Statistic title="拉取中" value={pendingCount} valueStyle={{ color: isDark ? '#94a3b8' : '#64748B' }} /></Col>
            <Col span={6}><Statistic title="异常" value={errorCount} valueStyle={{ color: errorCount > 0 ? (isDark ? '#f87171' : '#EF4444') : (isDark ? '#94a3b8' : '#64748B') }} /></Col>
          </Row>
          <Row gutter={[12, 12]}>
            {configured.map((e) => {
              const sum = summarizeSnapshot(e.snapshot)
              const isErr = !!e.snapshot?.last_error
              return (
                <Col key={e.provider_id} xs={24} sm={12} md={8} lg={6}>
                  <Card size="small" hoverable onClick={() => onOpenDetail(e.provider_id)}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 8 }}>
                      <Typography.Text strong>{e.provider_name}</Typography.Text>
                      <Tag color={e.snapshot ? (isErr ? 'red' : sum.tone === 'success' ? 'green' : sum.tone === 'warning' ? 'orange' : 'default') : 'default'}>
                        {e.snapshot ? (isErr ? '异常' : sum.tone === 'success' ? '正常' : sum.tone === 'warning' ? '注意' : '—') : '拉取中'}
                      </Tag>
                    </div>
                    {e.snapshot?.display_type === 'balance' && e.snapshot.balance ? (
                      <div style={{ fontSize: 18, fontWeight: 600 }}>
                        {e.snapshot.balance.currency} {e.snapshot.balance.total}
                      </div>
                    ) : e.snapshot?.display_type === 'model_remains' && e.snapshot.models && e.snapshot.models.length > 0 ? (
                      <DualProgressLine models={e.snapshot.models} showRemaining={kimiProviderIds.has(e.provider_id)} />
                    ) : e.snapshot?.display_type === 'openai_billing' ? (
                      <Typography.Text>{sum.text}</Typography.Text>
                    ) : (
                      <Typography.Text type="secondary">—</Typography.Text>
                    )}
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: 8 }}>
                      <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                        {e.snapshot?.fetched_at ? dayjs(e.snapshot.fetched_at).format('HH:mm:ss') : '尚未拉取'}
                      </Typography.Text>
                      <Button
                        type="link"
                        size="small"
                        onClick={(ev) => {
                          ev.stopPropagation()
                          void onRefreshOne(e.provider_id)
                        }}
                      >
                        刷新
                      </Button>
                    </div>
                    {isErr && (
                      <Tooltip title={e.snapshot!.last_error}>
                        <Typography.Text type="danger" style={{ fontSize: 11 }} ellipsis>
                          {e.snapshot!.last_error}
                        </Typography.Text>
                      </Tooltip>
                    )}
                  </Card>
                </Col>
              )
            })}
          </Row>
        </>
      )}
    </Card>
  )
}

// ---------------------------------------------------------------------------
// Subcomponent: detail drawer
// ---------------------------------------------------------------------------

type DetailProps = {
  providerId: number | null
  providerName?: string
  openAIBilling: boolean
  hasConfig: boolean
  canConfigure: boolean
  onConfigChange: () => void
  onClose: () => void
  onRefresh: (providerId: number) => Promise<void>
}

const QuotaDetailDrawer = ({ providerId, providerName, openAIBilling, hasConfig, canConfigure, onConfigChange, onClose, onRefresh }: DetailProps) => {
  const [snapshot, setSnapshot] = useState<QuotaSnapshot | null>(null)
  const [loading, setLoading] = useState(false)
  const [configured, setConfigured] = useState<boolean | null>(null)
  const keySaved = configured ?? hasConfig
  const needsOpenAIKey = openAIBilling && !keySaved

  const load = useCallback(async () => {
    if (providerId == null || needsOpenAIKey) return
    setLoading(true)
    try {
      const res = await apiFetch(`/api/provider/${providerId}/quota`)
      const json = await res.json()
      if (json.success) {
        setSnapshot(json.data.snapshot)
      } else if (json.message === 'no quota snapshot cached for this provider') {
        setSnapshot(null)
      } else {
        message.error(json.message || '加载失败')
      }
    } catch {
      message.error('加载失败')
    } finally {
      setLoading(false)
    }
  }, [providerId, needsOpenAIKey])

  useEffect(() => {
    // queueMicrotask 延迟到 effect 同步阶段之后执行，避免在 effect 体内同步 setState
    queueMicrotask(() => void load())
  }, [load])

  if (providerId == null) return null

  return (
    <Drawer
      title={`配额详情 — ${providerName ?? providerId}`}
      open={providerId != null}
      onClose={onClose}
      width={560}
      extra={
        <Button type="primary" disabled={needsOpenAIKey} loading={loading} onClick={() => void onRefresh(providerId).then(load)}>
          立即刷新
        </Button>
      }
    >
      {openAIBilling && canConfigure && (
        <OpenAIKeyForm
          providerId={providerId}
          configured={keySaved}
          onChange={(saved) => {
            setSnapshot(null)
            setConfigured(saved)
            onConfigChange()
          }}
        />
      )}
      {openAIBilling && (
        <Space orientation="vertical" size={4} style={{ width: '100%', marginBottom: 20 }}>
          <Typography.Text strong>API 额度余额</Typography.Text>
          <Typography.Link
            href="https://platform.openai.com/settings/organization/billing/overview"
            target="_blank"
            rel="noopener noreferrer"
          >
            在 OpenAI 账单页查看余额和到期日
          </Typography.Link>
        </Space>
      )}
      {needsOpenAIKey ? (
        !canConfigure && <Alert type="info" showIcon message="请联系超级管理员配置 OpenAI Admin API Key" />
      ) : loading && !snapshot ? (
        <Skeleton active />
      ) : !snapshot ? (
        <Empty description="暂无缓存数据，请点击「立即刷新」拉取" />
      ) : snapshot.last_error ? (
        <Alert type="error" showIcon message="拉取失败" description={snapshot.last_error} />
      ) : snapshot.display_type === 'balance' && snapshot.balance ? (
        <BalanceView balance={snapshot.balance} />
      ) : snapshot.display_type === 'model_remains' && snapshot.models ? (
        <ModelRemainsView models={snapshot.models} />
      ) : snapshot.display_type === 'openai_billing' && snapshot.openai_billing ? (
        <OpenAIBillingView billing={snapshot.openai_billing} />
      ) : (
        <Empty description="未知快照类型" />
      )}
      {snapshot && !needsOpenAIKey && (
        <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginTop: 16 }}>
          上次更新：{dayjs(snapshot.fetched_at).format('YYYY-MM-DD HH:mm:ss')}
        </Typography.Text>
      )}
    </Drawer>
  )
}

const OpenAIKeyForm = ({ providerId, configured, onChange }: {
  providerId: number
  configured: boolean
  onChange: (configured: boolean) => void
}) => {
  const [key, setKey] = useState('')
  const [saving, setSaving] = useState(false)

  const update = async (method: 'PUT' | 'DELETE') => {
    if (saving || (method === 'PUT' && !key.trim())) return
    setSaving(true)
    try {
      const res = await apiFetch(`/api/provider/${providerId}/quota/openai-key`, {
        method,
        ...(method === 'PUT' ? {
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ admin_api_key: key.trim() }),
        } : {}),
      })
      const json = await res.json()
      if (!json.success) {
        message.error(json.message || '更新密钥失败')
        return
      }
      setKey('')
      onChange(json.data.configured)
      message.success(method === 'PUT' ? '密钥已保存' : '密钥已清除')
    } catch {
      message.error('更新密钥失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Space orientation="vertical" style={{ width: '100%', marginBottom: 20 }}>
      <Typography.Text strong>OpenAI 组织 Admin API Key</Typography.Text>
      <Space.Compact block>
        <Input.Password
          aria-label="OpenAI 组织 Admin API Key"
          autoComplete="new-password"
          placeholder={configured ? '已配置，填入新密钥可替换' : '输入组织 Admin API Key'}
          value={key}
          disabled={saving}
          onChange={(event) => setKey(event.target.value)}
          onPressEnter={() => void update('PUT')}
        />
        <Button type="primary" disabled={!key.trim() || saving} onClick={() => void update('PUT')}>保存</Button>
      </Space.Compact>
      {configured && (
        <Popconfirm title="清除该渠道的 OpenAI Admin API Key？" onConfirm={() => update('DELETE')}>
          <Button size="small" disabled={saving}>清除密钥</Button>
        </Popconfirm>
      )}
    </Space>
  )
}

const OpenAIBillingView = ({ billing }: { billing: OpenAIBilling }) => {
  const { costs, limit } = billing
  const limitAmount = limit && limit.threshold_cents / 100
  const spent = limit && costs && Object.hasOwn(costs, limit.currency) ? costs[limit.currency] : undefined
  const remaining = limit?.enforcement === 'enforcing' && limitAmount !== undefined && spent !== undefined
    ? Math.max(0, limitAmount - spent)
    : undefined

  return (
    <Space direction="vertical" size="middle" style={{ width: '100%' }}>
      <Typography.Text type="secondary">OpenAI 组织账务 · {billing.month_utc} (UTC)</Typography.Text>
      <Row gutter={[16, 16]}>
        {costs && <Col span={12}><Statistic title="本月已用费用" value={formatOpenAICosts(costs)} /></Col>}
        {limit && limitAmount !== undefined && (
          <Col span={12}>
            <Statistic title="组织月度支出上限" value={`${limit.currency} ${billingNumber.format(limitAmount)}`} />
            {limit.enforcement === 'inactive' && <Typography.Text type="secondary">当前未启用强制上限</Typography.Text>}
          </Col>
        )}
        {!limit && !billing.limit_error && (
          <Col span={12}><Statistic title="组织月度支出上限" value="未设置" /></Col>
        )}
        {limit && remaining !== undefined && (
          <Col span={24}>
            <Statistic title="距组织上限还可支出（估算）" value={`${limit.currency} ${billingNumber.format(remaining)}`} />
          </Col>
        )}
      </Row>
      {billing.cost_error && <Alert type="warning" showIcon message={billing.cost_error} />}
      {billing.limit_error && <Alert type="warning" showIcon message={billing.limit_error} />}
    </Space>
  )
}

const BalanceView = ({ balance }: { balance: QuotaBalance }) => (
  <div>
    <Badge status={balance.is_available ? 'success' : 'error'} text={balance.is_available ? '账户可用' : '账户不可用'} />
    <Row gutter={16} style={{ marginTop: 16 }}>
      <Col span={8}><Statistic title="总额" value={balance.total} prefix={balance.currency} /></Col>
      <Col span={8}><Statistic title="充值" value={balance.topped_up} prefix={balance.currency} /></Col>
      <Col span={8}><Statistic title="赠送" value={balance.granted} prefix={balance.currency} /></Col>
    </Row>
  </div>
)

const ModelRemainsView = ({ models }: { models: QuotaModel[] }) => {
  if (models.length === 0) return <Empty description="暂无模型数据" />
  const agg = aggregateModels(models)
  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <ProgressBlock
        label={`${windowLabel(agg.interval.windowSec, '5 小时')}用量`}
        pct={agg.interval.usedPct}
        start={agg.interval.start}
        end={agg.interval.end}
        usage={agg.interval.usage}
        total={agg.interval.total}
        remainsMs={agg.interval.remainsMs}
      />
      {agg.weeklyPresent && (
        <ProgressBlock
          label={`${windowLabel(agg.weekly.windowSec, '本周')}用量`}
          pct={agg.weekly.usedPct}
          start={agg.weekly.start}
          end={agg.weekly.end}
          usage={agg.weekly.usage}
          total={agg.weekly.total}
          remainsMs={agg.weekly.remainsMs}
        />
      )}
      {agg.monthly && (
        <ProgressBlock
          label="本月用量"
          pct={agg.monthly.usedPct}
          end={agg.monthly.end}
          remainsMs={agg.monthly.remainsMs}
        />
      )}
    </Space>
  )
}

const CycleLine = ({ label, usedPct, remainsMs, showRemaining }: {
  label: string
  usedPct: number
  remainsMs?: number
  showRemaining: boolean
}) => {
  const rem = formatDurationCompact(remainsMs)
  const pct = showRemaining ? remainingQuotaPercent(usedPct) : usedPct
  return (
    <>
      <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 2 }}>
        <Typography.Text type="secondary" style={{ fontSize: 11 }}>{label}</Typography.Text>
        <Typography.Text style={{ fontSize: 11 }}>
          {showRemaining ? '剩余 ' : ''}{pct}%
          {rem && (
            <Typography.Text type="secondary" style={{ fontSize: 11, marginLeft: 6 }}>
              <ClockCircleOutlined style={{ marginRight: 2 }} />
              {rem}
            </Typography.Text>
          )}
        </Typography.Text>
      </div>
      <Progress percent={pct} strokeColor={quotaStatusColor(usedPct)} size="small" showInfo={false} />
    </>
  )
}

const DualProgressLine = ({ models, showRemaining }: { models: QuotaModel[]; showRemaining: boolean }) => {
  const agg = aggregateModels(models)
  return (
    <div>
      <CycleLine label={windowLabel(agg.interval.windowSec, '5h')} usedPct={agg.interval.usedPct} remainsMs={agg.interval.remainsMs} showRemaining={showRemaining} />
      {agg.weeklyPresent && (
        <div style={{ marginTop: 6 }}>
          <CycleLine label={windowLabel(agg.weekly.windowSec, '本周')} usedPct={agg.weekly.usedPct} remainsMs={agg.weekly.remainsMs} showRemaining={showRemaining} />
        </div>
      )}
      {agg.monthly && (
        <div style={{ marginTop: 6 }}>
          <CycleLine label="本月" usedPct={agg.monthly.usedPct} remainsMs={agg.monthly.remainsMs} showRemaining={showRemaining} />
        </div>
      )}
    </div>
  )
}

const ProgressBlock = ({
  label, pct, start, end, usage, total, remainsMs,
}: {
  label: string
  pct: number
  start?: string
  end?: string
  usage?: number
  total?: number
  remainsMs?: number
}) => (
  <div style={{ marginBottom: 12 }}>
    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'baseline', marginBottom: 4 }}>
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>{label}</Typography.Text>
      <Typography.Text style={{ fontSize: 12 }}>剩余 {formatTime(remainsMs)}</Typography.Text>
    </div>
    <Progress
      percent={pct}
      strokeColor={quotaStatusColor(pct)}
      format={() => `${usage ?? '—'}/${total ?? '—'} (${pct}%)`}
    />
    {(start || end) && (
      <Typography.Text type="secondary" style={{ fontSize: 11 }}>
        {start ? dayjs(start).format('MM-DD HH:mm') : '—'} 至 {end ? dayjs(end).format('MM-DD HH:mm') : '—'}
      </Typography.Text>
    )}
  </div>
)

// ---------------------------------------------------------------------------
// Main: ConfigProvider
// ---------------------------------------------------------------------------

const supportedProtocols = (p: ProviderRecord) => {
  const tags: { color: string; label: string }[] = []
  if (p.openai_base_url) tags.push({ color: 'green', label: 'OpenAI' })
  if (p.anthropic_base_url) tags.push({ color: 'orange', label: 'Anthropic' })
  if (p.responses_base_url) tags.push({ color: 'blue', label: 'Responses' })
  return tags
}

const ConfigProvider = () => {
  const { isDark } = useTheme()
  const currentUser = getCurrentUser()
  const isRoot = (currentUser?.role ?? 99) === 1
  const [data, setData] = useState<ProviderRecord[]>([])
  const [loading, setLoading] = useState(false)
  const [modalVisible, setModalVisible] = useState(false)
  const [editingRecord, setEditingRecord] = useState<ProviderRecord | null>(null)
  const [form] = Form.useForm()
  // 驱动 chatgpt token 字段的条件渲染（quota_format 由预置写入隐藏字段）
  const quotaFormat = Form.useWatch('quota_format', form)
  const clearAPIKey = Form.useWatch('clear_api_key', form)
  const clearQuotaTokens = Form.useWatch('clear_quota_tokens', form)
  const hasQuotaTokens = editingRecord?.has_quota_access_token && editingRecord.has_quota_refresh_token

  const [presets, setPresets] = useState<ProviderPreset[]>([])

  // Quota state — fully independent from the provider table state.
  const [quotaEntries, setQuotaEntries] = useState<ProviderQuotaEntry[]>([])
  const [quotaLoading, setQuotaLoading] = useState(false)
  const [detailProviderId, setDetailProviderId] = useState<number | null>(null)

  // ---- Self-test state (one-button connectivity probe) ----
  // Reads unsaved form values, backend auto-detects the protocol.
  const [testLoading, setTestLoading] = useState(false)
  const [testResults, setTestResults] = useState<Record<string, {
    ok: boolean; model?: string; latency_ms?: number; status?: number; response?: string; error?: string;
  }> | null>(null)
  const [testModalOpen, setTestModalOpen] = useState(false)

  const fetchData = async () => {
    setLoading(true)
    try {
      const res = await apiFetch('/api/provider')
      const json = await res.json()
      if (json.success) setData(json.data ?? [])
    } catch {
      message.error('获取产商列表失败')
    } finally {
      setLoading(false)
    }
  }

  const fetchQuota = useCallback(async () => {
    setQuotaLoading(true)
    try {
      const res = await apiFetch('/api/provider/quota')
      const json = await res.json()
      if (json.success) setQuotaEntries(json.data ?? [])
    } catch {
      // Silent — quota card shows its own error state.
    } finally {
      setQuotaLoading(false)
    }
  }, [])

  useEffect(() => {
    // queueMicrotask 延迟到 effect 同步阶段之后执行，避免在 effect 体内同步 setState
    queueMicrotask(() => void fetchData())
  }, [])

  useEffect(() => {
    // 同上：首次拉取延后一个微任务，轮询回调本身异步不受影响
    queueMicrotask(() => void fetchQuota())
    const t = setInterval(() => void fetchQuota(), QUOTA_POLL_INTERVAL_MS)
    return () => clearInterval(t)
  }, [fetchQuota])

  // Load preset catalog once. Missing file is fine — selector just won't show.
  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const res = await apiFetch('/api/provider/presets')
        const json = await res.json()
        if (cancelled) return
        if (json.success && Array.isArray(json.data)) {
          setPresets(json.data)
        }
      } catch {
        // Silent — empty preset list is acceptable.
      }
    })()
    return () => { cancelled = true }
  }, [])

  const applyPreset = useCallback((preset: ProviderPreset) => {
    form.setFieldsValue({
      preset_id: preset.id,
      name: preset.name,
      openai_base_url: preset.openai_base_url || undefined,
      anthropic_base_url: preset.anthropic_base_url || undefined,
      responses_base_url: preset.responses_base_url || undefined,
      quota_url: preset.quota_url || undefined,
      quota_format: preset.quota_format || undefined,
      remark: preset.remark || undefined,
      // Credentials are bound to a destination. Changing the preset must
      // never send an earlier entry to the new provider.
      api_key: undefined,
      quota_access_token: undefined,
      quota_refresh_token: undefined,
      quota_account_id: undefined,
    })
  }, [form])

  useEffect(() => {
    // 预置可能晚于弹窗加载，避免覆盖用户已填写的地址或凭据。
    if (modalVisible && !editingRecord && presets.length === 1 && !form.isFieldsTouched()) {
      applyPreset(presets[0])
    }
  }, [modalVisible, editingRecord, presets, form, applyPreset])

  const handleRefreshOne = useCallback(async (providerId: number) => {
    try {
      const res = await apiFetch(`/api/provider/${providerId}/quota/refresh`, { method: 'POST' })
      const json = await res.json()
      if (json.success) {
        message.success('已刷新')
      } else {
        message.error(json.message || '刷新失败')
      }
    } catch {
      message.error('刷新失败')
    }
    // Re-fetch to pick up the new state regardless of success/fail.
    void fetchQuota()
  }, [fetchQuota])

  const handleAdd = () => {
    setEditingRecord(null)
    form.resetFields()
    setModalVisible(true)
  }

  // 只更新开关，避免覆盖并发修改或已自动轮换的凭据。
  const handleToggleActive = async (record: ProviderRecord, checked: boolean) => {
    try {
      const res = await apiFetch(`/api/provider/${record.id}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ is_active: checked }),
      })
      const json = await res.json()
      if (json.success) {
        message.success(checked ? '已启用' : '已停用')
        void fetchData()
      } else {
        message.error(json.message || '操作失败')
      }
    } catch {
      message.error('操作失败')
    }
  }

  const handleEdit = (record: ProviderRecord) => {
    setEditingRecord(record)
    form.resetFields()
    form.setFieldsValue({
      name: record.name,
      openai_base_url: record.openai_base_url,
      anthropic_base_url: record.anthropic_base_url,
      responses_base_url: record.responses_base_url,
      remark: record.remark,
      quota_url: record.quota_url,
      quota_format: record.quota_format,
      quota_account_id: record.quota_account_id,
      is_active: record.is_active,
    })
    setModalVisible(true)
  }

  const handleDelete = async (id: number) => {
    try {
      const res = await apiFetch(`/api/provider/${id}`, { method: 'DELETE' })
      const json = await res.json()
      if (json.success) {
        message.success('删除成功')
        void fetchData()
        void fetchQuota()
      } else {
        message.error('删除失败: ' + json.message)
      }
    } catch {
      message.error('删除失败')
    }
  }

  const handleSave = async () => {
    try {
      const values = await form.validateFields()
      delete values.preset_id
      if (!values.openai_base_url && !values.anthropic_base_url && !values.responses_base_url) {
        message.error('请至少填写一个协议的 Base URL')
        return
      }
      values.api_key = values.clear_api_key ? undefined : values.api_key?.trim() || undefined
      if (!editingRecord && !values.api_key) {
        message.error('请填写 API Key')
        return
      }
      if (values.quota_format === QUOTA_FORMAT_CHATGPT) {
        values.quota_access_token = values.clear_quota_tokens ? undefined : values.quota_access_token?.trim() || undefined
        values.quota_refresh_token = values.clear_quota_tokens ? undefined : values.quota_refresh_token?.trim() || undefined
        if (!!values.quota_access_token !== !!values.quota_refresh_token ||
          (!editingRecord && !values.quota_access_token)) {
          message.error('请同时填写 Access Token 和 Refresh Token')
          return
        }
      }

      const isEdit = !!editingRecord
      const url = isEdit ? `/api/provider/${editingRecord.id}` : '/api/provider'
      const method = isEdit ? 'PUT' : 'POST'

      const res = await apiFetch(url, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(values),
      })
      const json = await res.json()
      if (json.success) {
        message.success('保存成功')
        setModalVisible(false)
        void fetchData()
        void fetchQuota()
      } else {
        message.error('保存失败: ' + json.message)
      }
    } catch (error) {
      // Ant Design validation errors include the entire form, including
      // credentials. The fields already display the validation messages.
      if (error instanceof Error) message.error('保存失败，请重试')
    }
  }

  const quotaByProviderId = (id: number): ProviderQuotaEntry | undefined =>
    quotaEntries.find((e) => e.provider_id === id)
  const kimiProviderIds = new Set(data.filter((p) => p.quota_format === 'kimi').map((p) => p.id))
  const detailQuota = detailProviderId == null ? undefined : quotaByProviderId(detailProviderId)

  // ---- One-button connectivity test ----
  // Reads unsaved form values; the backend auto-detects which protocol
  // is configured and runs a full list+chat cycle for it.
  const handleTestConnection = async () => {
    const v = form.getFieldsValue() as {
      openai_base_url?: string
      anthropic_base_url?: string
      responses_base_url?: string
      api_key?: string
      clear_api_key?: boolean
    }
    const apiKey = v.api_key?.trim()
    if (v.clear_api_key || (!apiKey && !editingRecord?.has_api_key)) {
      message.error('请先填写 API Key')
      return
    }
    if (!v.openai_base_url && !v.anthropic_base_url && !v.responses_base_url) {
      message.error('请至少填写一个协议的 Base URL')
      return
    }
    setTestLoading(true)
    setTestResults(null)
    try {
      const res = await apiFetch('/api/provider/test/connect', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          openai_base_url: v.openai_base_url || undefined,
          anthropic_base_url: v.anthropic_base_url || undefined,
          responses_base_url: v.responses_base_url || undefined,
          api_key: apiKey || undefined,
          provider_id: apiKey ? undefined : editingRecord?.id,
        }),
      })
      const json = await res.json()
      if (!json.success) {
        message.error(json.message || '测试失败')
        return
      }
      setTestResults(json.data.results || {})
      setTestModalOpen(true)
    } catch (e) {
      message.error(e instanceof Error ? e.message : '测试失败')
    } finally {
      setTestLoading(false)
    }
  }

  useEffect(() => {
    // queueMicrotask 延迟到 effect 同步阶段之后执行，避免在 effect 体内同步 setState
    queueMicrotask(() => {
      if (!modalVisible) {
        setTestResults(null)
        setTestModalOpen(false)
      }
    })
  }, [modalVisible])

  const columns: TableColumnsType<ProviderRecord> = [
    { title: '产商名称', dataIndex: 'name' },
    {
      title: '支持协议',
      dataIndex: 'id',
      width: 200,
      render: (_, record) => {
        const tags = supportedProtocols(record)
        if (tags.length === 0) return <Tag color="default">未配置</Tag>
        return (
          <Space size={4}>
            {tags.map((t) => (
              <Tag key={t.label} color={t.color}>{t.label}</Tag>
            ))}
          </Space>
        )
      },
    },
    { title: '备注', dataIndex: 'remark', ellipsis: true },
    {
      title: '配额摘要',
      key: 'quota',
      width: 220,
      render: (_, record) => {
        const entry = quotaByProviderId(record.id)
        if (entry?.openai_billing && !entry.has_config) return <Typography.Text type="secondary">待配置 Admin API Key</Typography.Text>
        if (!entry || !entry.has_config) return <Typography.Text type="secondary">未配置</Typography.Text>
        const sum = summarizeSnapshot(entry.snapshot, kimiProviderIds.has(record.id))
        return (
          <Tag style={{ whiteSpace: 'normal', marginInlineEnd: 0 }} color={sum.tone === 'success' ? 'green' : sum.tone === 'warning' ? 'orange' : sum.tone === 'error' ? 'red' : 'default'}>
            {sum.text}
          </Tag>
        )
      },
    },
    { title: '更新时间', dataIndex: 'update_time', width: 170, render: (t) => dayjs(t).format('YYYY-MM-DD HH:mm:ss') },
    {
      title: '启用',
      dataIndex: 'is_active',
      width: 70,
      render: (active: boolean, record) => (
        <Switch
          size="small"
          checked={active}
          disabled={!isRoot}
          onChange={(checked) => void handleToggleActive(record, checked)}
        />
      ),
    },
    {
      title: '操作',
      width: 200,
      render: (_, record) => (
        <Space>
          <Button type="link" size="small" onClick={() => setDetailProviderId(record.id)}>配额</Button>
          {isRoot && <Button type="link" size="small" onClick={() => handleEdit(record)}>编辑</Button>}
          {isRoot && <Popconfirm title="确定删除吗？" onConfirm={() => handleDelete(record.id)}>
            <Button type="link" danger size="small">删除</Button>
          </Popconfirm>}
        </Space>
      ),
    },
  ]

  return (
    <>
      <QuotaOverviewCard
        entries={quotaEntries}
        kimiProviderIds={kimiProviderIds}
        loading={quotaLoading}
        onRefreshOne={handleRefreshOne}
        onOpenDetail={setDetailProviderId}
      />

      <Card
        title="大模型产商配置"
        extra={isRoot ? <Button type="primary" onClick={handleAdd}>新增产商</Button> : null}
        variant="borderless"
      >
        <Table
          columns={columns}
          dataSource={data}
          rowKey="id"
          loading={loading}
          pagination={{ pageSize: 10 }}
          size="middle"
        />

        <Modal
          title={editingRecord ? '编辑产商' : '新增产商'}
          open={modalVisible}
          onOk={handleSave}
          onCancel={() => setModalVisible(false)}
          afterClose={() => form.resetFields()}
          destroyOnHidden
          width={720}
        >
          <Form form={form} layout="vertical" initialValues={{ is_active: true }}>
            {!editingRecord && presets.length > 0 && (
              <Form.Item name="preset_id" label="选择预置产商" tooltip="选填；选择后会自动填入接口地址和配额查询，仍可手动修改">
                <Select
                  allowClear
                  showSearch
                  placeholder={presets.length === 0 ? '暂无预置' : '从预置列表中选择（可选）'}
                  onChange={(id: string | undefined) => {
                    if (!id) return
                    const p = presets.find((x) => x.id === id)
                    if (p) applyPreset(p)
                  }}
                  options={presets.map((p) => ({
                    value: p.id,
                    label: p.name,
                    title: p.description || p.name,
                  }))}
                  optionFilterProp="label"
                />
              </Form.Item>
            )}
            <Form.Item name="name" label="产商名称" rules={[{ required: true }]}>
              <Input placeholder="如: DashScope" />
            </Form.Item>
            <Form.Item name="remark" label="备注">
              <Input.TextArea placeholder="输入备注信息..." rows={2} />
            </Form.Item>
            <Form.Item
              name="is_active"
              label="是否启用"
              tooltip="停用后该产商不参与路由转发，后台也不再定时拉取配额（仍可手动刷新）"
              valuePropName="checked"
            >
              <Switch />
            </Form.Item>

            <Form.Item style={{ marginBottom: 8 }}>
              <Typography.Text strong>接口地址</Typography.Text>
            </Form.Item>
            <Form.Item
              name="openai_base_url"
              label="OpenAI Base URL"
              tooltip="留空表示该厂商不提供 OpenAI 协议"
            >
              <Input placeholder="如: https://dashscope.aliyuncs.com/compatible-mode/v1" />
            </Form.Item>
            <Form.Item
              name="anthropic_base_url"
              label="Anthropic Base URL"
              tooltip="留空表示该厂商不提供 Anthropic 协议"
            >
              <Input placeholder="如: https://dashscope.aliyuncs.com/apps/anthropic" />
            </Form.Item>
            <Form.Item
              name="responses_base_url"
              label="Responses Base URL"
              tooltip="留空表示该厂商不提供 OpenAI Responses 协议"
            >
              <Input placeholder="如: https://dashscope.aliyuncs.com/compatible-mode/v1" />
            </Form.Item>

            <Form.Item style={{ marginBottom: 8 }}>
              <Typography.Text strong>认证</Typography.Text>
            </Form.Item>
            <Form.Item
              name="api_key"
              label="API Key"
              tooltip="同一厂商的协议共用此 Key。修改接口地址时请重新填写或清除 Key。"
              rules={[{ required: !editingRecord }]}
            >
              <Input.Password
                autoComplete="new-password"
                disabled={clearAPIKey}
                placeholder={editingRecord?.has_api_key ? '已配置，留空保留原值' : '输入 API Key'}
              />
            </Form.Item>
            {editingRecord?.has_api_key && (
              <Form.Item name="clear_api_key" valuePropName="checked">
                <Checkbox>保存时清除 API Key</Checkbox>
              </Form.Item>
            )}

            {/* 配额查询的 URL 和格式由预置产商提供。 */}
            <Form.Item name="quota_url" hidden>
              <Input />
            </Form.Item>
            <Form.Item name="quota_format" hidden>
              <Input />
            </Form.Item>

            {quotaFormat === QUOTA_FORMAT_CHATGPT && (
              <>
                <Form.Item style={{ marginBottom: 8 }}>
                  <Typography.Text strong>ChatGPT 订阅配额查询</Typography.Text>
                </Form.Item>
                <Form.Item
                  name="quota_access_token"
                  label="Access Token"
                  tooltip="来自 ~/.codex/auth.json 的 tokens.access_token（先运行 codex login）"
                  rules={[{ required: !editingRecord, message: '请填写 access_token' }]}
                >
                  <Input.Password autoComplete="new-password" disabled={clearQuotaTokens}
                    placeholder={hasQuotaTokens ? '已配置，留空保留原值' : 'tokens.access_token'} />
                </Form.Item>
                <Form.Item
                  name="quota_refresh_token"
                  label="Refresh Token"
                  tooltip="来自 ~/.codex/auth.json 的 tokens.refresh_token，access_token 过期后自动用它换新"
                  rules={[{ required: !editingRecord, message: '请填写 refresh_token' }]}
                >
                  <Input.Password autoComplete="new-password" disabled={clearQuotaTokens}
                    placeholder={hasQuotaTokens ? '已配置，留空保留原值' : 'tokens.refresh_token'} />
                </Form.Item>
                {(editingRecord?.has_quota_access_token || editingRecord?.has_quota_refresh_token) && (
                  <Form.Item name="clear_quota_tokens" valuePropName="checked">
                    <Checkbox>保存时清除 Access Token 和 Refresh Token</Checkbox>
                  </Form.Item>
                )}
                <Form.Item
                  name="quota_account_id"
                  label="Account ID（可选）"
                  tooltip="来自 ~/.codex/auth.json 的 tokens.account_id，仅 Team 账号需要"
                >
                  <Input placeholder="tokens.account_id" />
                </Form.Item>
              </>
            )}

          </Form>

          <div style={{ marginTop: 16 }}>
            <Button
              type="primary"
              onClick={handleTestConnection}
              loading={testLoading}
            >
              测试连接
            </Button>
          </div>
        </Modal>

        <Modal
          title="测试连接结果"
          open={testModalOpen}
          onCancel={() => setTestModalOpen(false)}
          footer={<Button onClick={() => setTestModalOpen(false)}>关闭</Button>}
          width={600}
          centered
        >
          {testResults && Object.entries(testResults).map(([proto, r]) => {
            const protoLabel = proto === 'openai' ? 'OpenAI' : proto === 'responses' ? 'Responses' : 'Anthropic'
            const protoColor = proto === 'openai' ? 'green' : proto === 'responses' ? 'purple' : 'orange'
            return (
              <Alert
                key={proto}
                style={{ marginBottom: 12 }}
                type={r.ok ? 'success' : 'error'}
                showIcon
                message={
                  <Space size="small" wrap>
                    <Tag color={protoColor}>{protoLabel}</Tag>
                    {r.model && <Typography.Text type="secondary" style={{ fontSize: 12 }}>model: {r.model}</Typography.Text>}
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>{r.latency_ms}ms</Typography.Text>
                    {r.status ? <Tag>{r.status}</Tag> : null}
                  </Space>
                }
                description={
                  r.ok ? (
                    <Typography.Paragraph
                      copyable
                      style={{ whiteSpace: 'pre-wrap', marginBottom: 0, marginTop: 4 }}
                    >
                      {r.response || '连接成功，已隐藏上游返回内容'}
                    </Typography.Paragraph>
                  ) : (
                    <Typography.Paragraph
                      copyable={{ tooltips: ['复制错误'] }}
                      style={{ whiteSpace: 'pre-wrap', marginBottom: 0, marginTop: 4, color: isDark ? '#fca5a5' : '#ff4d4f' }}
                    >
                      {r.error || '未知错误'}
                    </Typography.Paragraph>
                  )
                }
              />
            )
          })}
        </Modal>
      </Card>

      <QuotaDetailDrawer
        key={detailProviderId}
        providerId={detailProviderId}
        providerName={detailProviderId != null ? data.find((p) => p.id === detailProviderId)?.name : undefined}
        openAIBilling={detailQuota?.openai_billing === true}
        hasConfig={detailQuota?.has_config === true}
        canConfigure={isRoot}
        onConfigChange={() => void fetchQuota()}
        onClose={() => setDetailProviderId(null)}
        onRefresh={handleRefreshOne}
      />
    </>
  )
}

export default ConfigProvider
