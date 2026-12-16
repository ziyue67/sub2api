package handler

import "testing"

func TestModelPlazaLegacyKeepsVisiblePrices(t *testing.T) {
	rate := 0.085
	group := modelPlazaGroup{ID: 9, Name: "public", RateMultiplier: 1, UserRateMultiplier: &rate,
		Models: []modelPlazaModel{{Name: "alpha"}, {Name: "beta"}}}
	rows := legacySquareEntries([]modelPlazaGroup{group})
	if len(rows) != 2 || rows[0].Group.RateMultiplier != rate || rows[1].Name != "beta" ||
		rows[0].Group.ID != 9 || rows[0].Pricing != nil || rows[0].ChannelName != group.Name {
		t.Fatalf("unexpected compatibility rows: %+v", rows)
	}
	if empty := legacySquareEntries(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("expected empty list")
	}
}
