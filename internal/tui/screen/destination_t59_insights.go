package screen

import "github.com/TheJumpCloud/jc-cli/internal/tui/session"

// InsightsScopeSSO24h is the SSO-last-24h palette destination's InsightsScope.
var InsightsScopeSSO24h = EncodeInsightsScope(InsightsScopeSpec{Service: "sso", Last: "24h"})

// SSOLast24h is the typed Insights destination the palette's "SSO last 24h"
// action opens through the resolver.
func SSOLast24h() Destination {
	return Destination{Destination: session.Destination{Resource: "insights", InsightsScope: InsightsScopeSSO24h}, Label: "SSO last 24h"}
}
