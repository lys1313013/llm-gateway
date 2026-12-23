import { useCallback, useEffect, useRef, useState } from 'react'
import { apiFetch } from './api'

export type LogDetailStatus = 'loading' | 'ready' | 'error'

export function useLogDetail<T extends { id: number }>() {
  const [detail, setDetail] = useState<{ log: T; status: LogDetailStatus } | null>(null)
  const [modalVisible, setModalVisible] = useState(false)
  const [headersModalVisible, setHeadersModalVisible] = useState(false)
  const activeLogDetail = useRef<{ id: number; controller: AbortController } | null>(null)

  useEffect(() => () => activeLogDetail.current?.controller.abort(), [])

  const closeLogDetails = useCallback(() => {
    activeLogDetail.current?.controller.abort()
    activeLogDetail.current = null
    setHeadersModalVisible(false)
    setModalVisible(false)
    setDetail(null)
  }, [])

  const closeDeletedLogDetails = useCallback((ids: number[]) => {
    const active = activeLogDetail.current
    if (active && ids.includes(active.id)) {
      closeLogDetails()
    }
  }, [closeLogDetails])

  const handleViewDetails = useCallback(async (record: T) => {
    activeLogDetail.current?.controller.abort()
    const controller = new AbortController()
    activeLogDetail.current = { id: record.id, controller }
    setDetail({ log: record, status: 'loading' })
    setHeadersModalVisible(false)
    setModalVisible(true)
    try {
      const res = await apiFetch(`/api/logs/${record.id}`, { signal: controller.signal })
      const result = await res.json()
      if (controller.signal.aborted) return
      if (!res.ok || !result.success || result.data?.id !== record.id) {
        throw new Error(result.message || '日志详情响应无效')
      }
      setDetail({ log: result.data as T, status: 'ready' })
    } catch (error) {
      if (controller.signal.aborted) return
      console.error('获取日志详情失败:', error)
      setDetail({ log: record, status: 'error' })
    }
  }, [])

  return {
    currentLog: detail?.log ?? null,
    detailStatus: detail?.status ?? 'loading',
    modalVisible,
    headersModalVisible,
    setHeadersModalVisible,
    handleViewDetails,
    closeLogDetails,
    closeDeletedLogDetails,
  }
}
