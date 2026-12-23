import { describe, expect, it } from 'vitest'
import { isRoutePriority, isRouteTimeout, routeEditValues } from './routeForm'

describe('route form', () => {
  it('clears optional fields omitted by the next route', () => {
    const previous = routeEditValues({ provider_id: 41, target_model: 'model-a' })
    const current = { ...previous, ...routeEditValues({}) }
    expect(current.provider_id).toBeUndefined()
    expect(current.target_model).toBe('')
    expect(routeEditValues({ provider_id: 42, target_model: 'model-b' }))
      .toEqual({ provider_id: 42, target_model: 'model-b' })
  })

  it('accepts only -1 or positive integer seconds', () => {
    for (const n of [-1, 1, 600, 2147483647]) expect(isRouteTimeout(n)).toBe(true)
    for (const n of [-2, 0, 1.5, 2147483648, '', null, undefined]) expect(isRouteTimeout(n)).toBe(false)
  })

  it('validates priority as a PostgreSQL signed integer', () => {
    for (const n of [-2147483648, -1, 0, 1, 2147483647]) expect(isRoutePriority(n)).toBe(true)
    for (const n of [-2147483649, 1.5, 2147483648, '', null, undefined]) expect(isRoutePriority(n)).toBe(false)
  })
})
