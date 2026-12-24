import { App as AntApp } from 'antd'
import { useQueryClient } from '@tanstack/react-query'
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
// 远控一律走北向 `/api/v1/devices/{id}/remote-control*`，而不是并行的
// Console 家族 `/console/api/v1/...`：Alcor 只在 `/api/v2/device-farm/console/*`
// 上注册了 GET（静态资源前缀），嵌入态下该前缀的 POST/DELETE 会命中 Alcor 的
// 404（text/plain），控制台解析失败后误报「无法连接设备农场服务」。北向路径在
// 嵌入态被翻译成 `/api/v2/device-farm/proxy/api/v1/*`（Alcor 全方法白名单），
// 直连态则用同一个 console cookie —— 两条链路都接受控制台会话，且后端
// remoteOperator 对两者施加完全相同的 operator/admin 校验。
import {
  endIntegratedDeviceRemoteControl,
  getGetIntegratedDeviceRemoteControlQueryKey,
  getListDevicesQueryKey,
  heartbeatIntegratedDeviceRemoteControl,
  useEndIntegratedDeviceRemoteControl,
  useGetIntegratedDeviceRemoteControl,
  useStartIntegratedDeviceRemoteControl,
} from '../api/generated/device-farm'
import type { Device, RemoteControl } from '../api/generated/models'
import { unwrapData } from '../api/unwrap'
import { apiErrorText } from '../api/presentation'

const storedDeviceKey = 'device-farm.remote-control-device'
const remoteConnectTimeoutMs = 30_000

type RemoteDevice = Pick<Device, 'id' | 'serial' | 'platform' | 'device_kind'>

interface RemoteState {
  device: RemoteDevice
  popup: Window | null
  started: boolean
  opened: boolean
  startedAt: number
}

type RemoteAPIError = { code?: string; requestId?: string; message?: string; status?: number }

function isRemoteAlreadyGone(error: RemoteAPIError): boolean {
  return error.status === 404 || error.code === 'NOT_FOUND' || error.code === 'REMOTE_CONTROL_NOT_FOUND'
}

interface RemoteControlContextValue {
  device: RemoteDevice | null
  view?: RemoteControl
  start(device: RemoteDevice): void
  end(closePopup?: boolean, silent?: boolean): void
  reopen(): void
  isStarting: boolean
  isEnding: boolean
}

const RemoteControlContext = createContext<RemoteControlContextValue | null>(null)

function restoreDevice(): RemoteDevice | null {
  try {
    const stored = window.sessionStorage.getItem(storedDeviceKey)
    if (!stored) return null
    const parsed = JSON.parse(stored) as Partial<RemoteDevice>
    return typeof parsed.id === 'string' && typeof parsed.serial === 'string'
      ? {
          id: parsed.id,
          serial: parsed.serial,
          platform: parsed.platform === 'ios' ? 'ios' : 'android',
          device_kind: typeof parsed.device_kind === 'string' ? parsed.device_kind : 'emulator',
        }
      : null
  } catch {
    window.sessionStorage.removeItem(storedDeviceKey)
    return null
  }
}

export function RemoteControlProvider({
  children,
  connectTimeoutMs = remoteConnectTimeoutMs,
}: {
  children: ReactNode
  connectTimeoutMs?: number
}) {
  const { message } = AntApp.useApp()
  const queryClient = useQueryClient()
  const restored = useMemo(restoreDevice, [])
  const [remoteState, setRemoteState] = useState<RemoteState | null>(() => restored
    ? { device: restored, popup: null, started: true, opened: false, startedAt: Date.now() }
    : null)
  const remotePopup = useRef<Window | null>(null)
  const endingRemote = useRef(false)
  const remoteAttempt = useRef(0)
  const activeDeviceId = useRef<string | null>(restored?.id ?? null)
  // 记录弹窗最后一次实际导航到的入口 URL。入口 URL 每次轮询都是现签的
  // （token 含预约 ID 与过期时间），若发现「待导航 URL === 已导航 URL」，
  // 说明它来自上一次预约的残留 —— 二次导航必然 401，直接跳过。
  const navigatedUrl = useRef<string | null>(null)
  const startRemote = useStartIntegratedDeviceRemoteControl()
  const endRemote = useEndIntegratedDeviceRemoteControl()

  const remoteQuery = useGetIntegratedDeviceRemoteControl(
    remoteState?.device.id ?? '',
    {
      query: {
        enabled: remoteState?.started === true,
        retry: false,
        refetchInterval: remoteState?.started ? 1_000 : false,
        // 预先打开空白标签页后，控制台会进入后台；后台轮询可在入口就绪时
        // 直接替换空白页，无需管理员再次切回控制台。
        refetchIntervalInBackground: true,
      },
    },
  )
  const remoteView = unwrapData<RemoteControl>(remoteQuery.data)

  const invalidate = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: getListDevicesQueryKey() })
    void queryClient.invalidateQueries({
      predicate: ({ queryKey }) => {
        const key = queryKey[0]
        return typeof key === 'string'
          && (key.startsWith('/api/v1/devices') || key.startsWith('/api/v1/device-reservations'))
      },
    })
  }, [queryClient])

  const clearRemote = useCallback((closePopup: boolean) => {
    // 先取设备 ID 再清理状态：远控 GET 的 React Query 缓存里可能还留着上一次
    // 预约的入口 URL（服务端每次 GET 现签 token，旧 URL 里的 token 必然已随旧
    // 预约作废）。若不清掉，重连同一台设备时该查询一恢复 enabled 就会同步返回
    // 旧 URL，下面的导航 effect 会把它推给弹窗 —— 用户看到的将是一次必 401 的
    // 死链，且 opened 标记置位后新 URL 永远不会再导航。
    let lastDeviceId: string | null = activeDeviceId.current
    if (!lastDeviceId) {
      try {
        const stored = window.sessionStorage.getItem(storedDeviceKey)
        if (stored) {
          lastDeviceId = (JSON.parse(stored) as { id?: string }).id ?? null
        }
      } catch {
        lastDeviceId = null
      }
    }
    if (lastDeviceId) {
      queryClient.removeQueries({ queryKey: getGetIntegratedDeviceRemoteControlQueryKey(lastDeviceId) })
    }
    const popup = remotePopup.current
    if (closePopup && popup) {
      try {
        popup.close()
      } catch {
        // A cross-origin browser context may already have severed the opener.
      }
    }
    remotePopup.current = null
    activeDeviceId.current = null
    navigatedUrl.current = null
    endingRemote.current = false
    remoteAttempt.current += 1
    window.sessionStorage.removeItem(storedDeviceKey)
    setRemoteState(null)
    invalidate()
  }, [invalidate, queryClient])

  const finishRemote = useCallback((closePopup = true, silent = false, settleOnError = false) => {
    if (!remoteState || endingRemote.current) return
    endingRemote.current = true
    endRemote.mutate(
      { id: remoteState.device.id },
      {
        onSuccess: () => {
          if (!silent) message.success('远控已挂断，设备预约正在释放')
          clearRemote(closePopup)
        },
        onError: (error) => {
          endingRemote.current = false
          const err = error as RemoteAPIError
          if (isRemoteAlreadyGone(err)) {
            if (!silent) message.info('远控会话已结束，设备状态已刷新')
            clearRemote(closePopup)
            return
          }
          if (settleOnError) {
            message.warning(`取消连接未能确认，设备状态已刷新：${apiErrorText(error)}`)
            clearRemote(closePopup)
            return
          }
          message.error(`挂断失败：${apiErrorText(error)}`)
        },
      },
    )
  }, [clearRemote, endRemote, message, remoteState])

  const navigatePopup = useCallback((popup: Window, url: string) => {
    navigatedUrl.current = url
    popup.location.replace(url)
    setRemoteState((current) => current ? { ...current, opened: true } : current)
  }, [])

  const beginRemote = useCallback((device: RemoteDevice) => {
    if (remoteState) {
      message.warning('已有远控会话，请先挂断后再连接其他设备')
      return
    }
    const popup = window.open('about:blank', '_blank')
    if (!popup) {
      message.error('浏览器阻止了远控标签页，请允许本站弹出窗口后重试')
      return
    }
    popup.document.title = '正在连接设备…'
    popup.document.body.textContent = device.platform === 'ios'
      ? '正在预约设备并连接 iOS 远程画面，请稍候…'
      : '正在预约设备并连接 STF，请稍候…'
    remotePopup.current = popup
    activeDeviceId.current = device.id
    navigatedUrl.current = null
    endingRemote.current = false
    const attempt = ++remoteAttempt.current
    setRemoteState({ device, popup, started: false, opened: false, startedAt: Date.now() })
    startRemote.mutate(
      { id: device.id },
      {
        onSuccess: (data) => {
          if (attempt !== remoteAttempt.current || endingRemote.current) {
            void endIntegratedDeviceRemoteControl(device.id).catch(() => undefined).finally(invalidate)
            return
          }
          const view = unwrapData<RemoteControl>(data)
          window.sessionStorage.setItem(storedDeviceKey, JSON.stringify(device))
          setRemoteState((current) => current?.device.id === device.id ? { ...current, started: true } : current)
          if (view?.url) {
            navigatePopup(popup, view.url)
            if (device.platform === 'ios') {
              message.success('iOS 远控已打开，只会显示当前预约的目标模拟器')
            }
          }
          message.info(device.platform === 'ios'
            ? 'iOS 设备已预约，正在打开受控远程画面…'
            : '设备已预约，正在建立 STF 远控连接…')
          invalidate()
        },
        onError: (error) => {
          popup.close()
          clearRemote(false)
          // The server may have committed the reservation before the response
          // timed out or the browser lost it. DELETE is owner-scoped and idempotent.
          void endIntegratedDeviceRemoteControl(device.id).catch(() => undefined).finally(invalidate)
          const err = error as RemoteAPIError
          if (isRemoteAlreadyGone(err)) {
            message.info('设备或远控会话已不存在，列表状态已刷新')
          } else {
            message.error(`远控连接失败：${apiErrorText(error)}`)
          }
        },
      },
    )
  }, [clearRemote, invalidate, message, navigatePopup, remoteState, startRemote])

  useEffect(() => {
    if (!remoteState || remoteView?.status === 'connected' || endingRemote.current) return
    const remaining = connectTimeoutMs - (Date.now() - remoteState.startedAt)
    const timeout = window.setTimeout(() => {
      message.error('设备连接超时，已取消本次连接并刷新设备状态')
      finishRemote(true, true, true)
    }, Math.max(0, remaining))
    return () => window.clearTimeout(timeout)
  }, [connectTimeoutMs, finishRemote, message, remoteState, remoteView?.status])

  const reopenRemote = useCallback(() => {
    if (!remoteState || !remoteView?.url) {
      message.info('远控入口仍在准备，请稍后重试')
      return
    }
    const popup = window.open('about:blank', '_blank')
    if (!popup) {
      message.error('浏览器阻止了远控标签页，请允许本站弹出窗口后重试')
      return
    }
    remotePopup.current = popup
    setRemoteState((current) => current ? { ...current, popup, opened: false } : current)
    navigatePopup(popup, remoteView.url)
  }, [message, navigatePopup, remoteState, remoteView?.url])

  useEffect(() => {
    if (!remoteView?.url || remoteState?.opened || !remoteState?.popup || remoteState.popup.closed) return
    if (remoteView.url === navigatedUrl.current) return
    navigatePopup(remoteState.popup, remoteView.url)
    message.success(remoteState.device.platform === 'ios'
      ? 'iOS 远控已连接；画面和操作已绑定当前预约的目标模拟器'
      : 'Android 远控已连接；点击挂断会释放本次设备预约')
  }, [message, navigatePopup, remoteState, remoteView?.url])

  const sendHeartbeat = useCallback(async () => {
    if (!remoteState?.started || remoteView?.status !== 'connected') return
    try {
      const data = await heartbeatIntegratedDeviceRemoteControl(remoteState.device.id)
      const next = unwrapData<RemoteControl>(data)
      if (next?.status === 'ended') {
        message.info('远控租约已结束，设备状态已刷新')
        clearRemote(true)
      }
    } catch {
      // A sustained failure stops renewal and the Reservation Reaper safely recovers the device.
    }
  }, [clearRemote, message, remoteState, remoteView?.status])

  useEffect(() => {
    if (!remoteState?.started || remoteView?.status !== 'connected') return
    const interval = Math.max(5, remoteView.heartbeat_interval_seconds) * 1_000
    let inFlight = false
    const heartbeat = () => {
      if (inFlight) return
      inFlight = true
      void sendHeartbeat().finally(() => { inFlight = false })
    }
    const timer = window.setInterval(heartbeat, interval)
    const resumeHeartbeat = () => heartbeat()
    window.addEventListener('focus', resumeHeartbeat)
    window.addEventListener('online', resumeHeartbeat)
    document.addEventListener('visibilitychange', resumeHeartbeat)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', resumeHeartbeat)
      window.removeEventListener('online', resumeHeartbeat)
      document.removeEventListener('visibilitychange', resumeHeartbeat)
    }
  }, [remoteState?.started, remoteView?.heartbeat_interval_seconds, remoteView?.status, sendHeartbeat])

  useEffect(() => {
    if (!remoteQuery.isError) return
    const err = remoteQuery.error as RemoteAPIError
    if (isRemoteAlreadyGone(err)) {
      message.info('远控会话已结束，设备状态已刷新')
      clearRemote(false)
    }
  }, [clearRemote, message, remoteQuery.error, remoteQuery.isError])

  const value = useMemo<RemoteControlContextValue>(() => ({
    device: remoteState?.device ?? null,
    view: remoteView,
    start: beginRemote,
    end: finishRemote,
    reopen: reopenRemote,
    isStarting: startRemote.isPending,
    isEnding: endRemote.isPending,
  }), [beginRemote, endRemote.isPending, finishRemote, remoteState?.device, remoteView, reopenRemote, startRemote.isPending])

  return <RemoteControlContext.Provider value={value}>{children}</RemoteControlContext.Provider>
}

export function useRemoteControl(): RemoteControlContextValue {
  const value = useContext(RemoteControlContext)
  if (!value) throw new Error('useRemoteControl must be used within RemoteControlProvider')
  return value
}
