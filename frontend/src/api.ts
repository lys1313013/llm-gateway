const TOKEN_KEY = 'llm_gateway_token'

export function getToken(): string | null {
  return localStorage.getItem(TOKEN_KEY)
}

export function setToken(token: string): void {
  localStorage.setItem(TOKEN_KEY, token)
}

export function removeToken(): void {
  localStorage.removeItem(TOKEN_KEY)
}

function readSession() {
  const token = getToken()
  if (!token) return null

  // JWT payloads are UTF-8 JSON encoded as unpadded base64url.
  try {
    const parts = token.split('.')
    if (parts.length !== 3) throw new Error('Invalid token')
    const binary = atob(parts[1].replace(/-/g, '+').replace(/_/g, '/'))
    const bytes = Uint8Array.from(binary, c => c.charCodeAt(0))
    const payload = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes))
    if (!Number.isFinite(payload.exp) || payload.exp * 1000 <= Date.now()) throw new Error('Expired token')
    return {
      id: Number(payload.sub_int || payload.sub),
      username: payload.username,
      role: Number(payload.role) || 3,
      team_id: payload.team_id ?? null,
    }
  } catch {
    removeToken()
    return null
  }
}

export function isAuthenticated(): boolean {
  return readSession() !== null
}

export function getCurrentUser(): { id: number; username: string; role: number; team_id: number | null } | null {
  return readSession()
}

export function canDeleteLogs(): boolean {
  const role = getCurrentUser()?.role
  return role === 1 || role === 2
}

export function canRemoveTeamMember(
  actor: ReturnType<typeof getCurrentUser>,
  target: { id: number; role: number; team_id?: number | null },
): boolean {
  return actor?.role === 2 && actor.team_id != null && actor.team_id === target.team_id &&
    actor.id !== target.id && target.role === 3
}

export async function apiFetch(
  url: string,
  options?: RequestInit,
): Promise<Response> {
  const token = getToken()
  const headers = new Headers(options?.headers)

  if (token) {
    headers.set('Authorization', `Bearer ${token}`)
  }

  const response = await fetch(url, { ...options, headers })

  if (response.status === 401 && token === getToken() && !url.startsWith('/api/test/') && !url.startsWith('/api/provider/test/')) {
    removeToken()
    window.dispatchEvent(new CustomEvent('auth:expired'))
    window.location.hash = '#/login'
  }

  return response
}
