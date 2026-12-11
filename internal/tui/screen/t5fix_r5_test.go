package screen

import (
	"strings"
	"testing"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	tea "github.com/charmbracelet/bubbletea"
)

// R5 B1: headers, bodies and credential-named flags never print in a recipe review.
func TestR5FixRedactedCommandHidesHeadersBodiesAndCredentialFlags(t *testing.T) {
	for _, toks := range [][]string{
		{"api", "get", "/x", "--header", "Authorization: Bearer S3CRET"},
		{"api", "get", "/x", "--header=Authorization:S3CRET"},
		{"api", "get", "/x", "-H", "Cookie: S3CRET"},
		{"api", "post", "/x", "-d", `{"name":"x","pass":"S3CRET"}`},
		{"api", "post", "/x", "--data", `{"config":{"wifi":"S3CRET"}}`},
		{"users", "create", "--username", "bob", "--password", "S3CRET"},
		{"users", "create", "--password=S3CRET"},
		{"x", "--cookie", "S3CRET", "--jwt", "S3CRET", "--session", "S3CRET"},
		{"x", "--mfa-code", "S3CRET", "--code=S3CRET"},
		// recheck R-a..R-c: attached short values, clusters, dash-led values, body-carrying flags
		{"api", "post", "/x", "-dS3CRET"},
		{"api", "post", "/x", "-vd", "S3CRET"},
		{"api", "post", "/x", "-fd", "S3CRET"},
		{"api", "post", "/x", "-d", "-S3CRET"},
		{"apple-mdm", "payloads", "create-policy", "x", "--values", "Password=S3CRET"},
		{"apple-mdm", "payloads", "create-policy", "x", "--values=Password=S3CRET"},
		{"windows-mdm", "oma-uri", "create-policy", "--setting", "uri=./x,value=S3CRET"},
		{"apps", "create", "--settings-json", `{"idpCertificate":"S3CRET"}`, "--config", "S3CRET"},
		{"auth-policies", "create", "--conditions", "S3CRET"},
		{"api", "get", "/x", "--param", "token=S3CRET"},
	} {
		if got := redactedCommand(toks); strings.Contains(got, "S3CRET") {
			t.Errorf("%q -> %s", toks, got)
		}
	}
	if got := redactedCommand([]string{"users", "get", "bob", "--fields", "username"}); got != "users get bob --fields username" {
		t.Errorf("ordinary command altered: %s", got)
	}
}

func TestR5FixRecipeReviewHidesVarUsedInHeaderOrBody(t *testing.T) {
	rec := t53Recipe(
		recipe.Step{Name: "call", Command: "api get /x --header 'Authorization: Bearer {{ .tok }}'"},
		recipe.Step{Name: "post", Command: `api post /y -d '{"name":"n","config":{"wifi":"{{ .tok }}"}}'`},
	)
	rec.Parameters = []recipe.Parameter{{Name: "tok", Required: true}}
	sess := matchSession("", map[string]string{"jc api get": "read-only", "jc api post": "destructive"})
	s := t53Run(t, rec, map[string]string{"tok": "S3CRETTOK"}, sess)
	if v := s.View(); strings.Contains(v, "S3CRETTOK") {
		t.Fatalf("secret in review:\n%s", v)
	}
	s.Update(guardKey("enter"))
	if v := s.View(); strings.Contains(v, "S3CRETTOK") {
		t.Fatalf("secret in confirm:\n%s", v)
	}
}

// R5 B2: the dashboard's c alias shows its migration flash on screen, not just in the log.
func TestR5FixDashboardCAliasFlashIsVisible(t *testing.T) {
	e := newUXEnv(t)
	uxRoutes(e)
	sess := t59Session(e, "org-a", "")
	app := tui.NewApp(NewHomeScreen(tui.BuildRegistry()), sess)
	app.InstallGlobal(binding.Binding{Key: tui.ContractKeyMap.Dashboard, Group: "Global", Priority: 12, Enabled: app.BrowseMode, Handler: func() tea.Cmd {
		return func() tea.Msg { return tui.PushScreenMsg{Screen: NewDashboardScreen()} }
	}})
	d := &uxDriver{t: t, env: e, app: app}
	d.add(app.Init())
	d.Resize(100, 40)
	d.Settle()
	d.Key("f2")
	d.Settle()
	d.Key("c")
	d.Settle()
	if v := d.View(); !strings.Contains(v, "Settings moved to ,") {
		t.Fatalf("flash not visible:\n%s", v)
	}
}

// R5 N1: shapes the narrow URI/name heuristic missed.
func TestR5FixWindowsSecretShapes(t *testing.T) {
	for _, u := range []string{"./Device/Vendor/MSFT/X/Auth/Pass", "./Vendor/X/Pw", "AccountPass", "Pin", "./X/DevicePin", "ConnectionString"} {
		if !secretText(u) {
			t.Errorf("%q not treated as secret", u)
		}
	}
	for _, u := range []string{"./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", "Keyboard", "Spinner", "Pinned", "Company", "./Vendor/MSFT/PassportForWork/UsePassportForWork"} {
		if secretText(u) {
			t.Errorf("%q wrongly treated as secret", u)
		}
	}
}

func TestR5FixBuiltinSortValueStaysReadable(t *testing.T) {
	toks := []string{"devices", "list", "--fields", "displayName,hostname,os,lastContact", "-t", "--sort", "-lastContact"}
	if got := redactedCommand(toks); got != "devices list --fields displayName,hostname,os,lastContact -t --sort -lastContact" {
		t.Fatalf("built-in recipe step altered: %s", got)
	}
}
