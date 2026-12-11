package screen

import (
	"errors"
	"slices"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// InsightsScopeSSO24h is the SSO-last-24h palette destination's InsightsScope.
const InsightsScopeSSO24h = "service=sso;last=24h"

// SSOLast24h is the typed Insights destination the palette's "SSO last 24h"
// action opens through the resolver.
func SSOLast24h() Destination {
	return Destination{Destination: session.Destination{Resource: "insights", InsightsScope: InsightsScopeSSO24h}, Label: "SSO last 24h"}
}

// EncodeInsightsScope is the one encoding of session.Destination.InsightsScope:
// "service=<service>;last=<preset>". Both parts are required and validated by
// ParseInsightsScope against api.ValidInsightsServices and the form's presets.
func EncodeInsightsScope(service, last string) string { return "service=" + service + ";last=" + last }

// ParseInsightsScope reads an InsightsScope. T-5.7's Insights screen consumes
// the same value; the resolver applies it to the form today.
func ParseInsightsScope(scope string) (service, last string, err error) {
	for _, part := range strings.Split(scope, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return "", "", errors.New("invalid insights scope")
		}
		switch k {
		case "service":
			service = v
		case "last":
			last = v
		default:
			return "", "", errors.New("invalid insights scope")
		}
	}
	if !slices.Contains(api.ValidInsightsServices, service) || !slices.Contains(insightsTimeRangePresets, last) {
		return "", "", errors.New("invalid insights scope")
	}
	return service, last, nil
}

// applyInsightsScope presets the form's service and time range.
func applyInsightsScope(f *InsightsFormScreen, scope string) error {
	service, last, err := ParseInsightsScope(scope)
	if err != nil {
		return err
	}
	f.serviceIdx = slices.Index(api.ValidInsightsServices, service)
	f.timeRangeIdx = slices.Index(insightsTimeRangePresets, last)
	return nil
}
