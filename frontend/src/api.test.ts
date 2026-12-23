import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { apiFetch, canDeleteLogs, canRemoveTeamMember, getCurrentUser, getToken, isAuthenticated, setToken } from './api'

function sessionToken(username: string, role = 3, exp = Math.floor(Date.now() / 1000) + 600) {
  const bytes = new TextEncoder().encode(JSON.stringify({ sub_int: 1, username, role, team_id: 8, exp }))
  const payload = btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
  return `header.${payload}.signature`
}

beforeEach(() => {
  const storage = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
    removeItem: (key: string) => storage.delete(key),
  })
})

afterEach(() => vi.unstubAllGlobals())

describe('JWT session', () => {
  it.each(['王小明', '张三丰', '🌈 用户', 'ascii'])('decodes the UTF-8 username %s', username => {
    setToken(sessionToken(username))
    expect(isAuthenticated()).toBe(true)
    expect(getCurrentUser()).toEqual({ id: 1, username, role: 3, team_id: 8 })
  })

  it.each(['bad-token', 'header.!.signature', sessionToken('expired', 2, 1)])('discards invalid sessions', token => {
    setToken(token)
    expect(isAuthenticated()).toBe(false)
    expect(getToken()).toBeNull()
    expect(canDeleteLogs()).toBe(false)
  })

  it.each([1, 2, 3])('limits log and session deletion by role %i', role => {
    setToken(sessionToken('session', role))
    expect(canDeleteLogs()).toBe(role === 1 || role === 2)
  })

  it('ignores a late 401 from a previous login', async () => {
    setToken(sessionToken('old'))
    const current = sessionToken('new')
    vi.stubGlobal('fetch', async () => {
      setToken(current)
      return new Response(null, { status: 401 })
    })
    await apiFetch('/api/logs')
    expect(getToken()).toBe(current)
  })

  it('only grants the team removal action to admins managing other ordinary members of their own team', () => {
    const admin = { id: 1, username: 'team admin', team_id: 8, role: 2 }
    const member = { id: 2, team_id: 8, role: 3 }
    expect(canRemoveTeamMember(admin, member)).toBe(true)
    expect(canRemoveTeamMember(admin, { ...member, role: 2 })).toBe(false)
    expect(canRemoveTeamMember(admin, { ...member, role: 1 })).toBe(false)
    expect(canRemoveTeamMember(admin, { ...member, team_id: 7 })).toBe(false)
    expect(canRemoveTeamMember(admin, { ...member, team_id: null })).toBe(false)
    expect(canRemoveTeamMember({ ...admin, team_id: null }, { ...member, team_id: null })).toBe(false)
    expect(canRemoveTeamMember({ ...admin, role: 3 }, member)).toBe(false)
    expect(canRemoveTeamMember(null, member)).toBe(false)
  })
})
