package workbench

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
)

func lookupLocation(ctx context.Context, client *http.Client, address net.IP, options exitpolicy.LookupOptions) (Location, error) {
	loc, err := exitpolicy.LookupWithOptions(ctx, client, address, options)
	if err != nil {
		return Location{}, err
	}
	locale, browser := languageSuggestion(loc.CountryCode)
	return Location{
		IP: loc.IP, Source: loc.Source, Country: loc.Country, CountryCode: loc.CountryCode,
		Region: loc.Region, RegionCode: loc.RegionCode, City: loc.City,
		Timezone: loc.Timezone, CheckedAt: loc.CheckedAt, Network: loc.Network,
		SuggestedLocale: locale, SuggestedBrowserLanguage: browser,
	}, nil
}

// Only compare verified country codes and the provider names chosen by the
// lookup code. Addresses, free-form provider text and network details are
// deliberately excluded from failures and logs.
func locationDisagreement(preview *Location, live Location) string {
	if preview == nil || preview.IP == "" || preview.IP != live.IP ||
		preview.CountryCode == "" || live.CountryCode == "" || preview.CountryCode == live.CountryCode ||
		preview.Source == "" || live.Source == "" || preview.CheckedAt.IsZero() || live.CheckedAt.IsZero() {
		return ""
	}
	return fmt.Sprintf("同一出口 IP 的定位结果不同（设置检测 %s · %s · %s，联网检查 %s · %s · %s）",
		preview.Source, preview.CountryCode, preview.CheckedAt.Format(time.RFC3339),
		live.Source, live.CountryCode, live.CheckedAt.Format(time.RFC3339))
}
