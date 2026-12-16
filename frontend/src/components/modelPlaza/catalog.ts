import type { ModelPlazaGroup, PlazaModel } from '@/api/modelPlaza'
import { BILLING_MODE_IMAGE, BILLING_MODE_VIDEO } from '@/constants/channel'

export function modelRate(group: ModelPlazaGroup, model: PlazaModel) {
  const mode = model.pricing?.billing_mode
  if (mode === BILLING_MODE_IMAGE && group.image_rate_independent) return group.image_rate_multiplier ?? 1
  if (mode === BILLING_MODE_VIDEO && group.video_rate_independent) return Math.max(0, group.video_rate_multiplier ?? 1)
  return group.user_rate_multiplier ?? group.rate_multiplier
}

interface Offer {
  group: ModelPlazaGroup
  model: PlazaModel
  rate: number
}

interface Listing {
  name: string
  offers: Offer[]
}

export function collectModels(groups: ModelPlazaGroup[]) {
  const index = new Map<string, Listing>()
  for (const group of groups) {
    for (const model of group.models) {
      // A name has a single search result, but each protocol keeps its own prices and units.
      let listing = index.get(model.name)
      if (!listing) {
        listing = { name: model.name, offers: [] }
        index.set(model.name, listing)
      }
      listing.offers.push({ group, model, rate: modelRate(group, model) })
    }
  }
  return [...index.values()].sort((a, b) => a.name.localeCompare(b.name, 'en', { numeric: true }))
}
