package handler

// Use only fields that are public on the plaza. Keep operational data out of the response.
func legacySquareEntries(groups []modelPlazaGroup) []modelSquareEntry {
	entries := make([]modelSquareEntry, 0)
	for _, g := range groups {
		rate := g.RateMultiplier
		if g.UserRateMultiplier != nil {
			rate = *g.UserRateMultiplier
		}
		ref := userAvailableGroup{
			ID: g.ID, Name: g.Name, Platform: g.Platform, SubscriptionType: g.SubscriptionType,
			RateMultiplier: rate, IsExclusive: g.IsExclusive, PeakRateEnabled: g.PeakRateEnabled,
			PeakStart: g.PeakStart, PeakEnd: g.PeakEnd, PeakRateMultiplier: g.PeakRateMultiplier,
		}
		for _, model := range g.Models {
			entries = append(entries, modelSquareEntry{
				Name: model.Name, Platform: model.Platform, Group: ref, Pricing: model.Pricing,
				ChannelID: g.ID, ChannelName: g.Name,
			})
		}
	}
	return entries
}
