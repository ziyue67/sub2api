import { describe, expect, it } from 'vitest'
import type { ApiKeyGroupRouting } from '@/types'
import { setPrimaryRoutingGroup, validGroupRouting } from '@/utils/keyGroupRouting'

describe('setPrimaryRoutingGroup', () => {
  it('replaces the first configured group rather than sorting or replacing a different enabled route', () => {
    const policy: ApiKeyGroupRouting = {
      strategy: 'lowest_rate', failover: false,
      routes: [
        { group_id: 10, priority: 7, weight: 3, enabled: false, cooldown_seconds: 60 },
        { group_id: 20, priority: 1, weight: 9, enabled: true, cooldown_seconds: 120 },
      ],
    }
    const original = JSON.parse(JSON.stringify(policy))
    const result = setPrimaryRoutingGroup(policy, 30)
    expect(result).toEqual({ ...policy, routes: [
      { ...policy.routes[0], group_id: 30, enabled: true }, policy.routes[1],
    ] })
    expect(policy).toEqual(original)
    expect(result.routes[1]).not.toBe(policy.routes[1])
    expect(validGroupRouting(result)).toBe(true)
  })

  it('promotes an existing disabled group while retaining every other route and its group settings', () => {
    const policy: ApiKeyGroupRouting = {
      strategy: 'priority_weighted', failover: true,
      routes: [
        { group_id: 10, priority: 1, weight: 3, enabled: false, cooldown_seconds: 60 },
        { group_id: 20, priority: 2, weight: 9, enabled: false, cooldown_seconds: 120 },
        { group_id: 30, priority: 3, weight: 7, enabled: false, cooldown_seconds: 180 },
      ],
    }
    const result = setPrimaryRoutingGroup(policy, 30)
    expect(result).toEqual({ strategy: 'priority_weighted', failover: true, routes: [
      { ...policy.routes[2], priority: 1, enabled: true },
      policy.routes[1],
      { ...policy.routes[0], priority: 3 },
    ] })
    expect(new Set(result.routes.map(route => route.group_id)).size).toBe(3)
    expect(policy.routes.every(route => !route.enabled)).toBe(true)
    expect(validGroupRouting(result)).toBe(true)
  })

  it('leaves an invalid empty policy invalid for the caller to reject', () => {
    const result = setPrimaryRoutingGroup({ strategy: 'lowest_rate', failover: false, routes: [] }, 30)
    expect(validGroupRouting(result)).toBe(false)
  })
})
