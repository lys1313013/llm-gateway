import { lazy, Suspense, useCallback, useEffect, useState } from 'react'
import { Layout, Menu, Button, Dropdown, Spin, Tooltip, theme } from 'antd'
import {
  FileTextOutlined,
  BarChartOutlined,
  ApiOutlined,
  NodeIndexOutlined,
  AppstoreOutlined,
  KeyOutlined,
  UserOutlined,
  LogoutOutlined,
  LockOutlined,
  ClusterOutlined,
  TeamOutlined,
  BulbOutlined,
  BulbFilled,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
} from '@ant-design/icons'
import Login from './Login'
import Register from './Register'
import ChangePassword from './ChangePassword'
import { isAuthenticated, removeToken, getCurrentUser } from './api'
import { useTheme } from './theme/ThemeContext'
import './App.css'

const { Content } = Layout
const TokenStats = lazy(() => import('./TokenStats'))
const ConfigProvider = lazy(() => import('./ConfigProvider'))
const ConfigRoute = lazy(() => import('./ConfigRoute'))
const ConfigExposedModel = lazy(() => import('./ConfigExposedModel'))
const LogViewer = lazy(() => import('./LogViewer'))
const ApiKeys = lazy(() => import('./ApiKeys'))
const Sessions = lazy(() => import('./Sessions'))
const SessionDetail = lazy(() => import('./SessionDetail'))
const UserManagement = lazy(() => import('./UserManagement'))
const TeamManagement = lazy(() => import('./TeamManagement'))
const SIDEBAR_STORAGE_KEY = 'llm-gateway-sidebar-collapsed'

const ALL_KEYS = [
  'logs',
  'sessions',
  'stats',
  'provider',
  'route',
  'model',
  'api-keys',
  'team',
  'users',
] as const
type PageKey = (typeof ALL_KEYS)[number]

type AuthPage = 'login' | 'register'

type HashRoute = { page: PageKey | AuthPage | null; id?: string }

function getHashRoute(): HashRoute {
  const raw = window.location.hash.replace(/^#\/?/, '')
  const [page, ...rest] = raw.split('/')
  let id = rest.join('/')
  try {
    id = decodeURIComponent(id)
  } catch {
    // Allow old links with unescaped '%' characters.
  }
  return { page: (page || null) as HashRoute['page'], id: id || undefined }
}

const contentMap: Record<PageKey, React.ReactNode> = {
  logs: <LogViewer />,
  sessions: <Sessions />,
  stats: <TokenStats />,
  provider: <ConfigProvider />,
  route: <ConfigRoute />,
  model: <ConfigExposedModel />,
  'api-keys': <ApiKeys />,
  team: <TeamManagement />,
  users: <UserManagement />,
}

const App = () => {
  const { isDark, toggle: toggleTheme } = useTheme()
  const { token } = theme.useToken()
  const [authed, setAuthed] = useState(() => isAuthenticated())
  const [hashRoute, setHashRoute] = useState<HashRoute>(() => getHashRoute())
  const [sidebarCollapsed, setSidebarCollapsed] = useState(() => {
    try {
      return localStorage.getItem(SIDEBAR_STORAGE_KEY) === 'true'
    } catch {
      return false
    }
  })
  const sidebarWidth = sidebarCollapsed ? 72 : 216

  useEffect(() => {
    try {
      localStorage.setItem(SIDEBAR_STORAGE_KEY, String(sidebarCollapsed))
    } catch {
      // Keep the toggle usable when browser storage is unavailable.
    }
  }, [sidebarCollapsed])

  useEffect(() => {
    const onHashChange = () => {
      const route = getHashRoute()
      setHashRoute(route)
      // Re-check auth on navigation
      const page = route.page
      if (!isAuthenticated() && page !== 'login' && page !== 'register') {
        setAuthed(false)
        window.location.hash = '#/login'
      }
    }
    window.addEventListener('hashchange', onHashChange)
    return () => window.removeEventListener('hashchange', onHashChange)
  }, [])

  useEffect(() => {
    const onAuthExpired = () => setAuthed(false)
    window.addEventListener('auth:expired', onAuthExpired)
    return () => window.removeEventListener('auth:expired', onAuthExpired)
  }, [])

  // Redirect to login if not authenticated
  useEffect(() => {
    const page = hashRoute.page
    if (!authed && page !== 'login' && page !== 'register') {
      window.location.hash = '#/login'
    }
  }, [authed, hashRoute])

  const handleLogin = useCallback(() => {
    setAuthed(true)
    window.location.hash = '#/logs'
  }, [])

  const handleLogout = useCallback(() => {
    removeToken()
    setAuthed(false)
    window.location.hash = '#/login'
  }, [])

  // Must be declared before any early return so the hook order stays stable
  // across auth transitions.
  const [changePasswordOpen, setChangePasswordOpen] = useState(false)

  // Show login/register pages without sidebar
  if (!authed) {
    if (hashRoute.page === 'register') {
      return <Register onRegister={handleLogin} />
    }
    return <Login onLogin={handleLogin} />
  }

  const page = hashRoute.page
  const isSessionDetail = page === 'sessions' && hashRoute.id
  const activeKey = (ALL_KEYS.includes(page as PageKey) ? page : 'logs') as PageKey
  const handleMenuClick = ({ key }: { key: string }) => {
    window.location.hash = `#/${key}`
  }
  const openKeys: string[] = []

  const user = getCurrentUser()
  const isAdmin = (user?.role ?? 99) <= 2
  const roleLabel = ({ 1: '超级管理员', 2: '管理员', 3: '普通用户' } as Record<number, string>)[user?.role ?? 0] || ''
  const userLabel = roleLabel ? `${user?.username || 'User'} (${roleLabel})` : (user?.username || 'User')
  const sidebarToggleLabel = sidebarCollapsed ? '展开菜单' : '收起菜单'

  const menuItems = [
    { key: 'logs', icon: <FileTextOutlined />, label: '请求日志' },
    { key: 'sessions', icon: <ClusterOutlined />, label: '会话视图' },
    { key: 'stats', icon: <BarChartOutlined />, label: 'Token 统计' },
    ...(isAdmin
      ? [
          { key: 'provider' as const, icon: <ApiOutlined />, label: '大模型产商' },
          { key: 'route' as const, icon: <NodeIndexOutlined />, label: '模型路由' },
        ]
      : []),
    { key: 'model', icon: <AppstoreOutlined />, label: '模型列表' },
    { key: 'api-keys', icon: <KeyOutlined />, label: 'API Key' },
    ...(isAdmin
      ? [
          { key: 'team' as const, icon: <TeamOutlined />, label: '团队管理' },
          { key: 'users' as const, icon: <UserOutlined />, label: '用户管理' },
        ]
      : []),
  ]

  const userMenuItems = [
    {
      key: 'change_password',
      icon: <LockOutlined />,
      label: '修改密码',
      onClick: () => setChangePasswordOpen(true),
    },
    { type: 'divider' as const },
    {
      key: 'logout',
      icon: <LogoutOutlined />,
      label: '退出登录',
      onClick: handleLogout,
    },
  ]

  return (
    <Layout style={{ minHeight: '100vh' }}>
      <div
        id="app-sidebar"
        className={`app-sidebar${sidebarCollapsed ? ' is-collapsed' : ''}`}
        style={{
          width: sidebarWidth,
          boxSizing: 'border-box',
          background: token.colorBgContainer,
          position: 'fixed',
          left: 0,
          top: 0,
          bottom: 0,
          borderRight: `1px solid ${token.colorBorderSecondary}`,
          display: 'flex',
          flexDirection: 'column',
          overflow: 'hidden',
          zIndex: 10,
        }}
      >
        <div className="sidebar-brand" title="LLM Gateway">
          <span className="sidebar-brand-mark" style={{ color: token.colorPrimary, background: token.colorPrimaryBg }}>G</span>
          {!sidebarCollapsed && <span className="sidebar-brand-name">LLM Gateway</span>}
        </div>
        <div className="sidebar-navigation">
          <Menu
            className="sidebar-menu"
            mode="inline"
            inlineCollapsed={sidebarCollapsed}
            selectedKeys={[activeKey]}
            defaultOpenKeys={openKeys}
            onClick={handleMenuClick}
            items={menuItems}
            style={{ width: '100%', border: 'none', background: 'transparent', color: token.colorTextSecondary }}
          />
        </div>
        <div className="sidebar-footer" style={{ borderTop: `1px solid ${token.colorBorderSecondary}` }}>
          <Tooltip title={sidebarCollapsed ? (isDark ? '切换到亮色模式' : '切换到暗色模式') : undefined} placement="right">
            <Button
              className="sidebar-action"
              type="text"
              icon={isDark ? <BulbFilled /> : <BulbOutlined />}
              onClick={toggleTheme}
              aria-label="切换主题"
              style={{ color: token.colorTextSecondary }}
            >
              {sidebarCollapsed ? null : (isDark ? '亮色模式' : '暗色模式')}
            </Button>
          </Tooltip>
          <Tooltip title={sidebarCollapsed ? sidebarToggleLabel : undefined} placement="right">
            <Button
              className="sidebar-action"
              type="text"
              icon={sidebarCollapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
              onClick={() => setSidebarCollapsed((collapsed) => !collapsed)}
              aria-label={sidebarToggleLabel}
              aria-expanded={!sidebarCollapsed}
              aria-controls="app-sidebar"
              style={{ color: token.colorTextSecondary }}
            >
              {sidebarCollapsed ? null : sidebarToggleLabel}
            </Button>
          </Tooltip>
          <Dropdown menu={{ items: userMenuItems }} placement="topLeft">
            <Button
              className="sidebar-action sidebar-account"
              type="text"
              icon={<UserOutlined />}
              aria-label={userLabel}
              title={sidebarCollapsed ? userLabel : undefined}
            >
              {sidebarCollapsed ? null : <span className="sidebar-account-label">{user?.username || 'User'}<span style={{ color: token.colorTextTertiary }}>{roleLabel}</span></span>}
            </Button>
          </Dropdown>
        </div>
      </div>
      <Layout style={{ marginLeft: sidebarWidth, background: token.colorBgLayout }}>
        <Content style={{ padding: 24, background: token.colorBgLayout, minHeight: '100vh' }}>
          <Suspense fallback={<Spin style={{ display: 'block', marginTop: 48 }} />}>
            {isSessionDetail ? <SessionDetail key={hashRoute.id} sessionId={hashRoute.id!} /> : contentMap[activeKey]}
          </Suspense>
        </Content>
      </Layout>
      <ChangePassword
        open={changePasswordOpen}
        onClose={() => setChangePasswordOpen(false)}
        onChanged={handleLogout}
      />
    </Layout>
  )
}

export default App
