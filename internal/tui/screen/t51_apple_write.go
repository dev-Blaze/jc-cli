package screen

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/api"
	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// The reviewed create or update of one Custom MDM policy, shared by the form
// and the editor flow. Both build an appleWrite, show session.NewPlan through
// component.NewConfirm, and run it only through appleWrite.run.

// appleSecretName flags schema key names that hold secrets (Wi-Fi password,
// PSK, VPN shared secret, SCEP challenge, PKCS#12 password, tokens). It is
// applied to the vendored schema, never to tenant data.
var appleSecretName = regexp.MustCompile(`(?i)pass(word|phrase|code)|passwd|psk|ppk|preshared|sharedkey|secret|challenge|token|private|devicekey|pkcs|credential|pwd|^pin$|recovery`)

// appleKeySecret reports whether a schema key can carry a secret: anything of
// type data (certificates, PKCS#12 and PayloadContent blobs) and any string-like
// key named like a secret. Booleans and numbers cannot hold one.
func appleKeySecret(k apple_mdm.Key) bool {
	switch k.Type {
	case "boolean", "integer", "real", "date":
		return false
	case "data":
		return true
	}
	return appleSecretName.MatchString(k.Name)
}

// appleSensitivePaths lists, from the schema, where secrets land in a values
// object (dot paths, * for any array index). A dictionary or array with no
// declared subkeys is free-form, so its content cannot be classified and is
// hidden whole.
func appleSensitivePaths(prefix string, keys []apple_mdm.Key) []string {
	var out []string
	for _, k := range keys {
		p := prefix + k.Name
		switch {
		case appleKeySecret(k):
			out = append(out, p)
		case k.Type == "any", (k.Type == "dictionary" || k.Type == "array") && len(k.Subkeys) == 0:
			out = append(out, p)
		case k.Type == "dictionary":
			out = append(out, appleSensitivePaths(p+".", k.Subkeys)...)
		case k.Type == "array":
			elem := k.Subkeys[0] // Apple's convention: one subkey describes the element
			if elem.Type == "dictionary" {
				out = append(out, appleSensitivePaths(p+".*.", elem.Subkeys)...)
			} else if appleKeySecret(elem) {
				out = append(out, p+".*")
			}
		}
	}
	return out
}

// appleSensitive is every path a plan for this payload must hide.
func appleSensitive(p apple_mdm.Payload) []string {
	// "mobileconfig" carries a digest of the emitted profile, which holds every secret.
	return append([]string{"mobileconfig"}, appleSensitivePaths("values.", p.Keys)...)
}

func appleArgv(update bool) []string {
	if update {
		return []string{"jc", "policies", "update"}
	}
	return []string{"jc", "apple-mdm", "payloads", "create-policy"}
}

// appleWriteAvailable is true when this session may create (or update) a policy.
func appleWriteAvailable(s *session.Session, update bool) bool {
	path := appleArgv(update)
	class, ok := s.Class(strings.Join(path, " "))
	if !ok || (class != "mutating" && class != "destructive") {
		return false
	}
	return s.Check(session.NewAction(path, []string{"preview"}, []byte("{}"))) == nil
}

// appleWrite is one reviewed write.
type appleWrite struct {
	update            bool
	name, policyID    string
	payload           apple_mdm.Payload
	osFamily          string
	redispatch        bool
	removalDisallowed bool
	values            map[string]any
	mobileconfig      []byte
	// Update only: what the policy held when it was opened, for the diff.
	beforeName   string
	beforeValues map[string]any
}

// planBytes is the exact execution payload. The mobileconfig is bound by its
// digest: the values and envelope settings determine it, and the digest is
// redacted so no rendering of the plan can carry the profile.
func (w appleWrite) planBytes(name string, values map[string]any, mobileconfig []byte) ([]byte, error) {
	sum := ""
	if mobileconfig != nil {
		sum = fmt.Sprintf("sha256:%x", sha256.Sum256(mobileconfig))
	}
	mode, id := "create", w.policyID
	if w.update {
		mode = "update"
	}
	return json.Marshal(map[string]any{
		"name": name, "mode": mode, "policyId": id, "payloadType": w.payload.Type,
		"osFamily": w.osFamily, "redispatch": w.redispatch, "removalDisallowed": w.removalDisallowed,
		"mobileconfig": sum, "values": values,
	})
}

func (w appleWrite) action() (session.Action, error) {
	body, err := w.planBytes(w.name, w.values, w.mobileconfig)
	if err != nil {
		return session.Action{}, fmt.Errorf("the values cannot be previewed: %w", err)
	}
	target := "new-policy"
	if w.update {
		target = w.policyID
	}
	return session.NewAction(appleArgv(w.update), []string{target}, body, appleSensitive(w.payload)...), nil
}

// plan is the reviewable plan and the exact action it authorizes.
func (w appleWrite) plan(s *session.Session) (*session.Plan, session.Action, error) {
	a, err := w.action()
	if err != nil {
		return nil, a, err
	}
	before := []byte("{}")
	if w.update {
		if before, err = w.planBytes(w.beforeName, w.beforeValues, nil); err != nil {
			return nil, a, fmt.Errorf("the current values cannot be previewed: %w", err)
		}
	}
	return session.NewPlan(s, a, before, w.name, appleSensitive(w.payload)...), a, nil
}

// v2For prefers the session's own client factory (it is bound to the session's
// profile) and falls back to the package seam.
func v2For(s *session.Session, seam func() (*api.V2Client, error)) func() (*api.V2Client, error) {
	if s != nil && s.Fetcher() != nil && s.Fetcher().NewV2Client != nil {
		return s.Fetcher().NewV2Client
	}
	return seam
}

// run performs the confirmed write. a is the authorization the plan consumed;
// the command is single use and re-checks policy at the moment of the write.
func (w appleWrite) run(s *session.Session, v2 func() (*api.V2Client, error), a session.Action) tea.Cmd {
	var spent atomic.Bool
	return func() tea.Msg {
		if !spent.CompareAndSwap(false, true) {
			return applePolicyAuthorCreateMsg{err: errors.New("write already submitted")}
		}
		client, err := v2()
		if err != nil {
			return applePolicyAuthorCreateMsg{err: fmt.Errorf("building v2 client: %w", err)}
		}
		ctx := context.Background()
		tmpl, err := apple_mdm.ResolveCustomMDMTemplate(ctx, client, w.osFamily)
		if err != nil {
			return applePolicyAuthorCreateMsg{err: fmt.Errorf("resolving template: %w", err)}
		}
		if err := s.Check(a); err != nil {
			return applePolicyAuthorCreateMsg{err: err}
		}
		body := apple_mdm.BuildCustomMDMPolicyBody(w.name, tmpl, w.mobileconfig, w.redispatch)
		var raw []byte
		if w.update {
			raw, err = client.Update(ctx, "/policies/"+url.PathEscape(w.policyID), body)
		} else {
			raw, err = client.Create(ctx, "/policies", body)
		}
		if err != nil {
			return applePolicyAuthorCreateMsg{err: err}
		}
		id, name := extractPolicyIDName(raw)
		return applePolicyAuthorCreateMsg{policyID: id, policyName: name}
	}
}
