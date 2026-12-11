package screen

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// Windows MDM rows are {uri, value} and {customLocation, customValueName,
// customData} pairs, so a secret hides in a value whose key says nothing.
// Name heuristics inside session.NewAction only see the JSON key; these
// helpers decide from the URI / registry name and the catalog definition and
// hand the exact payload paths to every NewAction / NewPlan.

// secretWords are matched anywhere in a lower-cased URI, key or name.
var secretWords = regexp.MustCompile(`pass($|[^a-z])|passw|passphrase|passcode|passwd|pwd|secret|credential|psk|preshared|pre-shared|recovery|private|token|certificate|pfx|p12|wpa|otp|bearer|apikey|api_key|encryptionkey|signingkey|connectionstring|cookie|jwt`)

// secretKeyWord matches the word "key" where it is a word of its own
// (RecoveryKey, KeyProtector, Product_Key) but not inside "Keyboard".
var secretKeyWord = regexp.MustCompile(`(?i:(^|[^a-z])(pw|pin)($|[^a-z]))|[a-z](Pw|Pin)($|[^a-z])|(?i:(^|[^a-z])key($|[^a-z]))|[a-z]Key($|[^a-z])|(^|[^A-Za-z])Key[A-Z]`)

// secretDescription is the catalog-definition backstop: Microsoft's prose
// says the node carries a secret even when its URI does not.
var secretDescription = regexp.MustCompile(`(?i)password|passphrase|secret|credential|recovery (key|password)|pre-?shared|private key|encryption key`)

// secretText reports whether a URI, registry key or value name looks secret.
func secretText(s string) bool {
	return secretWords.MatchString(strings.ToLower(s)) || secretKeyWord.MatchString(s)
}

// windowsSettingSecret is true when the URI, the wire format or the catalog
// definition of an OMA-URI node says its value is secret. A base64 blob is
// always hidden: it is a certificate or key unless proven otherwise.
func windowsSettingSecret(s windows_mdm.Setting) bool {
	return secretText(s.URI) || secretText(s.Area+"/"+s.Name) || secretDescription.MatchString(s.Description) || strings.EqualFold(s.Format, "b64")
}

// windowsRegistrySecret is true when the key path or value name looks secret.
// The data type alone never decides: a DWORD under a secret name is hidden too.
func windowsRegistrySecret(k windows_mdm.RegistryKey) bool {
	return secretText(k.Location) || secretText(k.ValueName)
}

// t52RowKeys names a row in the plan payload by the short tail of its URI or
// key path, so a diff line reads "settings.Camera/AllowCamera.value". Dots are
// the sensitive-path separator and are never part of a key; a clash gets a
// numeric suffix. The same function builds the payload and the paths.
func t52RowKeys(labels []string) []string {
	seen := map[string]int{}
	out := make([]string, len(labels))
	for i, l := range labels {
		k := strings.ReplaceAll(strings.TrimSpace(l), ".", "_")
		if k == "" {
			k = fmt.Sprintf("row %d", i+1)
		}
		low := strings.ToLower(k)
		seen[low]++
		if n := seen[low]; n > 1 {
			k = fmt.Sprintf("%s #%d", k, n)
		}
		out[i] = k
	}
	return out
}

// tailOf keeps the last n non-empty segments of a path.
func tailOf(path string, n int) string {
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) > n {
		parts = parts[len(parts)-n:]
	}
	return strings.Join(parts, "/")
}

// t52Payload is the reviewed plan payload and the paths that must be hidden.
type t52Payload struct {
	JSON      []byte
	Sensitive []string
}

// omaPayload builds {name, settings:{key:{uri,format,value}}}. secret[i] marks
// row i; a row is hidden when either the new or the previous rows mark it.
func omaPayload(name string, rows []windows_mdm.OMAURISetting, secret []bool) t52Payload {
	labels := make([]string, len(rows))
	for i, r := range rows {
		labels[i] = tailOf(r.URI, 2)
	}
	keys := t52RowKeys(labels)
	settings := map[string]any{}
	var sens []string
	for i, r := range rows {
		settings[keys[i]] = map[string]string{"uri": r.URI, "format": r.Format, "value": r.Value}
		if i < len(secret) && secret[i] || secretText(r.URI) || strings.EqualFold(r.Format, "b64") {
			sens = append(sens, "settings."+keys[i]+".value")
		}
	}
	b, _ := json.Marshal(map[string]any{"name": name, "settings": settings})
	return t52Payload{b, sens}
}

// registryPayload builds {name, rows:{key:{customLocation,...,customData}}}. The
// top-level key is "rows", not "keys": the session hides any value under a key
// whose name contains "key".
func registryPayload(name string, rows []windows_mdm.RegistryKey) t52Payload {
	labels := make([]string, len(rows))
	for i, r := range rows {
		labels[i] = tailOf(r.Location, 1) + "/" + r.ValueName
	}
	keys := t52RowKeys(labels)
	table := map[string]any{}
	var sens []string
	for i, r := range rows {
		table[keys[i]] = r
		if windowsRegistrySecret(r) {
			sens = append(sens, "rows."+keys[i]+".customData")
		}
	}
	b, _ := json.Marshal(map[string]any{"name": name, "rows": table})
	return t52Payload{b, sens}
}

// union merges sensitive paths from the before and after payloads: a row that
// is secret on either side stays hidden on both.
func union(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range append(append([]string(nil), a...), b...) {
		if k := strings.ToLower(p); !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	return out
}
