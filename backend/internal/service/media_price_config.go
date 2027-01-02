package service

import "context"

// imageCountBillingEnabled 表示分组启用了图片端点按张计费。
func imageCountBillingEnabled(apiKey *APIKey) bool {
	return apiKey != nil && apiKey.Group != nil && apiKey.Group.ImageCountBilling
}

// imageCountBillingApplies 判断分组按张计费开关是否作用于本次请求。
// 开关只影响专用图片端点；混合的 Responses/Chat/WS 请求即使带图片工具，
// 也必须保留 token 计费，避免整条请求被按图片单价结算而丢失文本 token 费用。
func imageCountBillingApplies(apiKey *APIKey, imageEndpoint bool) bool {
	return imageEndpoint && imageCountBillingEnabled(apiKey)
}

// 专用图片端点开启按张计费时，分组对应尺寸的单价（含显式零价）优先。
// 未配置该档时，有可计量用量的显式 token 卡优先于默认图片价。
func imageBillingUsesTokenCard(apiKey *APIKey, imageEndpoint bool, imageSize string, resolved *ResolvedPricing, tokens UsageTokens) bool {
	if resolved == nil || resolved.Mode != BillingModeToken {
		return false
	}
	if !imageCountBillingApplies(apiKey, imageEndpoint) {
		return true
	}
	return !apiKeyHasConfiguredImagePrice(apiKey, NormalizeImageBillingTierOrDefault(imageSize)) &&
		hasExplicitChannelOrGroupRate(resolved) && usageTokensHaveBillableUnits(tokens)
}

func imagePriceConfigFromAPIKey(apiKey *APIKey) *ImagePriceConfig {
	if apiKey == nil || apiKey.Group == nil {
		return nil
	}
	return &ImagePriceConfig{
		Price1K: apiKey.Group.ImagePrice1K,
		Price2K: apiKey.Group.ImagePrice2K,
		Price4K: apiKey.Group.ImagePrice4K,
		Price8K: apiKey.Group.ImagePrice8K,
	}
}

func apiKeyHasConfiguredImagePrice(apiKey *APIKey, imageSize string) bool {
	return apiKey != nil && apiKey.Group != nil && apiKey.Group.GetImagePrice(imageSize) != nil
}

func videoPriceConfigFromAPIKey(apiKey *APIKey) *VideoPriceConfig {
	if apiKey == nil || apiKey.Group == nil {
		return nil
	}
	return &VideoPriceConfig{
		Price480P:   apiKey.Group.VideoPrice480P,
		Price720P:   apiKey.Group.VideoPrice720P,
		Price1080P:  apiKey.Group.VideoPrice1080P,
		ModelPrices: apiKey.Group.VideoModelPrices,
	}
}

func apiKeyHasConfiguredVideoPrice(apiKey *APIKey, model, resolution string) bool {
	return apiKey != nil && apiKey.Group != nil && apiKey.Group.GetVideoPriceForModel(model, resolution) != nil
}

func webSearchPricePerCallFromAPIKey(apiKey *APIKey) *float64 {
	if apiKey == nil || apiKey.Group == nil {
		return nil
	}
	return apiKey.Group.WebSearchPricePerCall
}

// buildWebSearchToolSurcharge keeps the persisted detail and the charged
// amount on the same pricing path for OpenAI Responses and Anthropic Messages.
func buildWebSearchToolSurcharge(ctx context.Context, billingService *BillingService, callCount int, apiKey *APIKey, multiplier float64) (ToolSurcharge, bool) {
	if billingService == nil || callCount <= 0 {
		return ToolSurcharge{}, false
	}
	accountPrice := billingService.SettlePrice(ctx, defaultWebSearchPricePerCall, "USD")
	pricePerCall := accountPrice
	configured := webSearchPricePerCallFromAPIKey(apiKey)
	if configured != nil && *configured >= 0 {
		pricePerCall = *configured
	}
	cost := billingService.calculateWebSearchCost(ctx, callCount, configured, multiplier)
	if cost == nil {
		return ToolSurcharge{}, false
	}
	return ToolSurcharge{
		Name:           "web_search",
		Count:          callCount,
		Price:          pricePerCall * 1000,
		RateMultiplier: multiplier,
		Cost:           cost.ActualCost,
		AccountCost:    accountPrice * float64(callCount),
	}, true
}

func groupSearchPricePer1kFromAPIKey(apiKey *APIKey) *float64 {
	if apiKey == nil || apiKey.Group == nil {
		return nil
	}
	return apiKey.Group.GetSearchPricePer1k()
}

func groupAudioPriceConfigFromAPIKey(apiKey *APIKey) *audioPriceConfig {
	if apiKey == nil || apiKey.Group == nil {
		return nil
	}
	g := apiKey.Group
	return &audioPriceConfig{
		RealtimePerMin: g.AudioRealtimePricePerMin,
		TTSPerMChars:   g.AudioTTSPricePerMillionChars,
		STTPerHour:     g.AudioSTTPricePerHour,
	}
}
