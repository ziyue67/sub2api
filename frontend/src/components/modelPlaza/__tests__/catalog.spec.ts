import { describe, expect, it } from 'vitest'
import type { ModelPlazaGroup, PlazaModel } from '@/api/modelPlaza'
import { collectModels, modelRate } from '../catalog'

const token = { name: 'alpha', platform: 'openai', pricing: { billing_mode: 'token' } } as PlazaModel
const group = { id: 1, models: [token], rate_multiplier: 1, user_rate_multiplier: 0.085 } as ModelPlazaGroup

describe('unified model catalog', () => {
  it('compares groups without dropping platform-specific offers or inventing prices', () => {
    const groups = [group, { ...group, id: 2, models: [{ ...token, platform: 'deepseek', pricing: null }] }]
    const result = collectModels(groups)
    expect(result).toHaveLength(1)
    expect(result[0].offers.map(o => o.model.platform)).toEqual(['openai', 'deepseek'])
    expect(result[0].offers[1].model.pricing).toBeNull()
    expect(result[0].offers[0].rate).toBe(0.085)
  })

  it('keeps zero overrides and respects independent media rates', () => {
    expect(modelRate({ ...group, user_rate_multiplier: 0 }, token)).toBe(0)
    const image = { ...token, pricing: { billing_mode: 'image' } } as PlazaModel
    expect(modelRate({ ...group, image_rate_independent: true, image_rate_multiplier: 2 }, image)).toBe(2)
    expect(collectModels([])).toEqual([])
  })
})
