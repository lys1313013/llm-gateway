import { useState } from 'react'
import { Button, Card, Input, Progress, Table, Typography } from 'antd'
import type { TableColumnsType } from 'antd'
import { SearchOutlined } from '@ant-design/icons'

export type KeyStat = {
  api_key_id: number | null
  key_name: string | null
  key_prefix: string | null
  user_id: number | null
  username: string | null
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
}

type Props = {
  rows: KeyStat[]
  totalTokens: number
  onSelect: (id: number) => void
}

const { Text } = Typography

export default function KeyUsageTable({ rows, totalTokens, onSelect }: Props) {
  const [search, setSearch] = useState('')
  const query = search.trim().toLowerCase()
  const filtered = rows.filter(row => !query ||
    [row.key_name, row.key_prefix, row.username, row.api_key_id === null ? '未记录 Key' : '#' + row.api_key_id]
      .some(value => value?.toLowerCase().includes(query)))

  const columns: TableColumnsType<KeyStat> = [
    {
      title: 'API Key',
      width: 220,
      render: (_, row) => row.api_key_id === null ? (
        <Text type="secondary">未记录 Key</Text>
      ) : (
        <>
          <Button type="link" size="small" style={{ padding: 0, maxWidth: '100%' }}
            onClick={() => onSelect(row.api_key_id!)}>
            <Text ellipsis={{ tooltip: true }} style={{ color: 'inherit' }}>{row.key_name ?? '已删除的 Key'}</Text>
          </Button>
          <div>
            <Text type="secondary">#{row.api_key_id}</Text>
            {row.key_prefix && <Text code>{row.key_prefix}</Text>}
          </div>
        </>
      ),
    },
    {
      title: '所属用户',
      dataIndex: 'username',
      ellipsis: true,
      render: (name, row) => name ?? (row.user_id ? '#' + row.user_id : '未知用户'),
    },
    {
      title: '请求次数', dataIndex: 'request_count', align: 'right',
      sorter: (a, b) => a.request_count - b.request_count,
      render: (value: number) => value.toLocaleString(),
    },
    {
      title: '输入 Token', dataIndex: 'prompt_tokens', align: 'right',
      sorter: (a, b) => a.prompt_tokens - b.prompt_tokens,
      render: (value: number) => value.toLocaleString(),
    },
    {
      title: '输出 Token', dataIndex: 'completion_tokens', align: 'right',
      sorter: (a, b) => a.completion_tokens - b.completion_tokens,
      render: (value: number) => value.toLocaleString(),
    },
    {
      title: '总 Token', dataIndex: 'total_tokens', align: 'right',
      defaultSortOrder: 'descend',
      sorter: (a, b) => a.total_tokens - b.total_tokens,
      render: (value: number) => <Text strong>{value.toLocaleString()}</Text>,
    },
    {
      title: '用量占比', width: 160,
      render: (_, row) => {
        const percent = totalTokens ? row.total_tokens / totalTokens * 100 : 0
        return <Progress size="small" percent={percent}
          format={() => percent > 0 && percent < 0.1 ? '<0.1%' : percent.toFixed(1) + '%'} />
      },
    },
  ]

  return (
    <Card title="API Key 用量" style={{ marginBottom: 24 }}
      extra={<Input prefix={<SearchOutlined />} placeholder="名称、前缀、ID 或用户"
        style={{ width: 220 }} allowClear value={search} onChange={e => setSearch(e.target.value)} />}>
      <Table
        size="middle"
        columns={columns}
        rowKey={row => row.api_key_id === null ? 'unknown-' + row.user_id : 'key-' + row.api_key_id}
        dataSource={filtered}
        pagination={{ defaultPageSize: 5, hideOnSinglePage: true, showSizeChanger: true, pageSizeOptions: [5, 10, 20, 50] }}
        scroll={{ x: 980 }}
        locale={{ emptyText: query ? '没有匹配的 Key' : '所选日期内暂无请求' }}
      />
      {rows.some(row => row.api_key_id !== null) && (
        <div style={{ marginTop: 12 }}>
          <Text type="secondary">点击 Key 名称查看该 Key 的趋势和模型分布。</Text>
        </div>
      )}
    </Card>
  )
}
