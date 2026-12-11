package screen

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/api"
)

// InsightsScopeSpec is the typed form of session.Destination.InsightsScope: the
// object to scope Directory Insights to (a user or a device) and optionally a
// service and a time preset to open it with. The zero value means unscoped.
type InsightsScopeSpec struct {
	User    string // username
	Device  string // system ID
	Service string // one of api.ValidInsightsServices
	Last    string // a form time preset such as 24h
}

const insightsScopeValueMax = 256

// EncodeInsightsScope is the one way to build a destination's InsightsScope:
// ';'-separated key=value pairs (user, device, service, last) with
// url.QueryEscape'd values, e.g. "user=alice;service=sso;last=7d".
func EncodeInsightsScope(s InsightsScopeSpec) string {
	var parts []string
	for _, kv := range [][2]string{{"user", s.User}, {"device", s.Device}, {"service", s.Service}, {"last", s.Last}} {
		if kv[1] != "" {
			parts = append(parts, kv[0]+"="+url.QueryEscape(kv[1]))
		}
	}
	return strings.Join(parts, ";")
}

// ParseInsightsScope reads EncodeInsightsScope's form (keys in any order). An
// empty string is the empty spec. An unknown or repeated key, an empty or
// malformed value, a bad service or preset, or both user and device is an
// error, and every problem is reported together.
func ParseInsightsScope(scope string) (InsightsScopeSpec, error) {
	var s InsightsScopeSpec
	if strings.TrimSpace(scope) == "" {
		return s, nil
	}
	var errs []string
	seen := map[string]bool{}
	for _, pair := range strings.Split(scope, ";") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		k, raw, found := strings.Cut(pair, "=")
		k = strings.TrimSpace(k)
		if !found {
			errs = append(errs, fmt.Sprintf("%q is not key=value", safe(pair)))
			continue
		}
		v, err := url.QueryUnescape(raw)
		switch {
		case k != "user" && k != "device" && k != "service" && k != "last":
			errs = append(errs, fmt.Sprintf("unknown scope key %q", safe(k)))
			continue
		case seen[k]:
			errs = append(errs, k+" is given twice")
			continue
		case err != nil:
			errs = append(errs, k+" value is not valid URL escaping")
			continue
		case v == "":
			errs = append(errs, k+" has no value")
			continue
		case len(v) > insightsScopeValueMax:
			errs = append(errs, k+" value is too long")
			continue
		case safe(v) != v:
			errs = append(errs, k+" value has control or invisible characters")
			continue
		}
		seen[k] = true
		switch k {
		case "user":
			s.User = v
		case "device":
			s.Device = v
		case "service":
			if api.ValidateService(v) != nil || strings.Contains(v, ",") {
				errs = append(errs, fmt.Sprintf("invalid service %q", safe(v)))
			} else {
				s.Service = v
			}
		case "last":
			ok := false
			for _, p := range insightsTimeRangePresets {
				ok = ok || p == v
			}
			if !ok {
				errs = append(errs, fmt.Sprintf("invalid time preset %q (use %s)", safe(v), strings.Join(insightsTimeRangePresets, ", ")))
			} else {
				s.Last = v
			}
		}
	}
	if s.User != "" && s.Device != "" {
		errs = append(errs, "choose user or device, not both")
	}
	if len(errs) > 0 {
		return InsightsScopeSpec{}, errors.New("insights scope: " + strings.Join(errs, "; "))
	}
	return s, nil
}
