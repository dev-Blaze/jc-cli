package screen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"text/template"
	"text/template/parse"
	"unicode"

	"github.com/TheJumpCloud/jc-cli/internal/recipe"
	"github.com/TheJumpCloud/jc-cli/internal/tui/safetext"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
)

// A recipe step may use a value captured from an earlier step. The plan the
// user confirms cannot contain that value, so each step is rendered once at
// confirm time with a sentinel standing where the capture goes. At run time a
// command must equal that step's tokens everywhere except inside those slots.
var capSentinelRe = regexp.MustCompile("\x00([^\x00]*)\x00")

// recipeStepSpec is the confirmed shape of one step.
type recipeStepSpec struct {
	name string
	run  bool     // the plan shows the step will run
	toks []string // arguments; a captured slot holds a sentinel
	path string   // canonical command path resolved at confirm time (sessions only)
	// class is the step's mutation class for display only ("read-only",
	// "mutating", "destructive", or "unknown"/"blocked"); never used to authorize.
	class   string
	capture string // the name this step captures its output into, if any
}

// scanTemplate counts field references to captured names and how many of them
// are a bare "{{ .name }}" substitution. unsafe is set when the template can
// reach the data map in a way the scan cannot follow ($, ., chains, templates).
func scanTemplate(src string, captured map[string]bool) (refs, slots int, unsafe bool, err error) {
	if !strings.Contains(src, "{{") {
		return 0, 0, false, nil
	}
	t, err := template.New("").Parse(src)
	if err != nil {
		return 0, 0, false, fmt.Errorf("template parse error: %w", err)
	}
	var walk func(n parse.Node)
	walkPipe := func(p *parse.PipeNode) {
		if p == nil {
			return
		}
		for _, d := range p.Decl {
			walk(d)
		}
		for _, c := range p.Cmds {
			walk(c)
		}
	}
	walkList := func(l *parse.ListNode) {
		if l == nil {
			return
		}
		for _, c := range l.Nodes {
			walk(c)
		}
	}
	walk = func(n parse.Node) {
		switch n := n.(type) {
		case *parse.ListNode:
			walkList(n)
		case *parse.ActionNode:
			p := n.Pipe
			if len(p.Decl) == 0 && len(p.Cmds) == 1 && len(p.Cmds[0].Args) == 1 {
				if f, ok := p.Cmds[0].Args[0].(*parse.FieldNode); ok && len(f.Ident) == 1 && captured[f.Ident[0]] {
					slots++
				}
			}
			walkPipe(p)
		case *parse.CommandNode:
			for _, a := range n.Args {
				walk(a)
			}
		case *parse.IfNode:
			walkPipe(n.Pipe)
			walkList(n.List)
			walkList(n.ElseList)
		case *parse.RangeNode:
			walkPipe(n.Pipe)
			walkList(n.List)
			walkList(n.ElseList)
		case *parse.WithNode:
			walkPipe(n.Pipe)
			walkList(n.List)
			walkList(n.ElseList)
		case *parse.FieldNode:
			if len(n.Ident) > 0 && captured[n.Ident[0]] {
				refs++
			}
		case *parse.PipeNode:
			// A parenthesized pipeline, "(.cap)": its fields count as references
			// but never as a bare slot, so a capture inside one is refused.
			walkPipe(n)
		case *parse.DotNode, *parse.VariableNode, *parse.ChainNode, *parse.TemplateNode:
			unsafe = unsafe || len(captured) > 0
		}
	}
	walk(t.Tree.Root)
	return refs, slots, unsafe, nil
}

func renderRecipeTemplate(src string, data map[string]string) (string, error) {
	if !strings.Contains(src, "{{") {
		return src, nil
	}
	t, err := template.New("").Parse(src)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// buildRecipeSpecs renders every step with captures as sentinels. It refuses,
// before anything runs, any recipe whose captures it cannot confine to a
// single argument slot.
func buildRecipeSpecs(r *recipe.Recipe, params map[string]string, plans []recipe.StepPlan) ([]recipeStepSpec, []recipe.StepPlan, error) {
	resolved, err := r.ResolveParams(params)
	if err != nil {
		return nil, nil, err
	}
	for k, v := range resolved {
		if strings.ContainsRune(v, 0) {
			return nil, nil, fmt.Errorf("parameter %q contains a control character", k)
		}
	}
	captured := map[string]bool{}
	specs := make([]recipeStepSpec, len(r.Steps))
	outPlans := append([]recipe.StepPlan(nil), plans...)
	for i, st := range r.Steps {
		fail := func(format string, a ...any) error {
			return fmt.Errorf("recipe cannot be run safely from the TUI: step %d (%s) %s", i+1, st.Name, fmt.Sprintf(format, a...))
		}
		if refs, _, unsafe, err := scanTemplate(st.When, captured); err != nil || refs > 0 || unsafe {
			if err != nil {
				return nil, nil, fail("%v", err)
			}
			return nil, nil, fail("has a when condition that depends on captured output")
		}
		refs, slots, unsafe, err := scanTemplate(st.Command, captured)
		if err != nil {
			return nil, nil, fail("%v", err)
		}
		if unsafe || refs != slots {
			return nil, nil, fail("uses captured output in a way that cannot be confirmed in advance")
		}
		data := make(map[string]string, len(resolved)+len(captured))
		for k, v := range resolved {
			data[k] = v
		}
		for name := range captured {
			data[name] = "\x00" + name + "\x00"
		}
		rendered, err := renderRecipeTemplate(st.Command, data)
		if err != nil {
			return nil, nil, fail("%v", err)
		}
		toks := recipe.ParseCommandArgs(rendered)
		for _, tok := range toks {
			locs := capSentinelRe.FindAllStringIndex(tok, -1)
			if len(locs) > 1 {
				return nil, nil, fail("puts two captured values in one argument")
			}
			if len(locs) == 1 && strings.HasPrefix(tok, "-") && !strings.Contains(tok[:locs[0][0]], "=") {
				return nil, nil, fail("uses captured output inside a flag name")
			}
		}
		if st.Capture != "" {
			if _, isParam := resolved[st.Capture]; isParam {
				return nil, nil, fail("captures into %q, which is also a parameter", st.Capture)
			}
			captured[st.Capture] = true
		}
		specs[i] = recipeStepSpec{name: st.Name, run: plans[i].WouldRun, toks: toks, capture: st.Capture}
		outPlans[i].Command = capSentinelRe.ReplaceAllString(rendered, "{$1}")
	}
	return specs, outPlans, nil
}

// match reports whether args are exactly the confirmed step, with captured
// values only in captured slots.
func (sp recipeStepSpec) match(args []string) error {
	if len(args) != len(sp.toks) {
		return fmt.Errorf("recipe step does not match the confirmed plan")
	}
	for i, tok := range sp.toks {
		loc := capSentinelRe.FindStringIndex(tok)
		if loc == nil {
			if args[i] != tok {
				return fmt.Errorf("recipe step does not match the confirmed plan")
			}
			continue
		}
		prefix, suffix := tok[:loc[0]], tok[loc[1]:]
		a := args[i]
		if len(a) <= len(prefix)+len(suffix) || !strings.HasPrefix(a, prefix) || !strings.HasSuffix(a, suffix) {
			return fmt.Errorf("recipe step does not match the confirmed plan")
		}
		val := a[len(prefix) : len(a)-len(suffix)]
		if strings.Contains(val, "<no value>") || unsafeCaptured(val) ||
			(prefix == "" && strings.HasPrefix(val, "-")) {
			return fmt.Errorf("captured value is not acceptable in the confirmed plan")
		}
	}
	return nil
}

// hiddenCaptures returns the runtime values of captured slots the plan review
// does not show (the redactor hides them), so display can mask them wherever
// they are echoed. Call it only after match succeeded.
func (sp recipeStepSpec) hiddenCaptures(args []string) []string {
	shown := redactedTokens(sp.toks)
	var out []string
	for i, tok := range sp.toks {
		loc := capSentinelRe.FindStringSubmatchIndex(tok)
		if loc == nil || i >= len(args) {
			continue
		}
		name := tok[loc[2]:loc[3]]
		if strings.Contains(hideURLSecrets(shown[i]), "{"+name+"}") {
			continue
		}
		out = append(out, args[i][loc[0]:len(args[i])-(len(tok)-loc[1])])
	}
	return out
}

// unsafeCaptured reports a captured value that is not plain visible text:
// control, format (bidi, zero-width), line and paragraph separator characters.
func unsafeCaptured(val string) bool {
	return strings.IndexFunc(val, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) >= 0 || safetext.Text(val) != val
}

// classifyRecipeSteps records each step's class for display. A step the session
// would refuse is "blocked"; with no session every class is "unknown". Authorization
// never reads this.
func classifyRecipeSteps(sess *session.Session, specs []recipeStepSpec) {
	for i := range specs {
		sp := &specs[i]
		sp.class = "unknown"
		if sess == nil {
			continue
		}
		path, err := RecipeStepPolicy(sess, sp.toks)
		if err != nil {
			sp.class = "blocked"
			continue
		}
		if c, ok := sess.Class(path); ok {
			sp.class = c
		}
	}
}

// captureWarnings names every step that captures output while a later step that
// runs may write. If the captured value is then refused, the run stops after the
// earlier step has already changed the tenant.
func captureWarnings(specs []recipeStepSpec) []string {
	var out []string
	for i, sp := range specs {
		if sp.capture == "" || !sp.run {
			continue
		}
		for j := i + 1; j < len(specs); j++ {
			if !specs[j].run || specs[j].class == "read-only" {
				continue
			}
			out = append(out, fmt.Sprintf("step %d (%s) captures output that step %d (%s) may write with; if the captured value is refused the run stops after step %d has already run",
				i+1, sp.name, j+1, specs[j].name, i+1))
			break
		}
	}
	return out
}

// checkRecipePolicy applies RecipeStepPolicy to every step that will run. It
// returns whether all of them are read-only, and records each step's path.
func checkRecipePolicy(sess *session.Session, specs []recipeStepSpec) (readOnly bool, err error) {
	ran := 0
	readOnly = true
	for i := range specs {
		sp := &specs[i]
		if !sp.run {
			continue
		}
		ran++
		path, err := RecipeStepPolicy(sess, sp.toks)
		if err != nil {
			return false, fmt.Errorf("step %d (%s): %w", i+1, sp.name, err)
		}
		for _, tok := range sp.toks[:len(strings.Fields(path))-1] {
			if capSentinelRe.MatchString(tok) {
				return false, fmt.Errorf("step %d (%s): captured output cannot be part of the command", i+1, sp.name)
			}
		}
		sp.path = path
		if class, _ := sess.Class(path); class != "read-only" {
			readOnly = false
		}
	}
	return readOnly && ran > 0, nil
}

// planStepLines renders "N. name: command args" with secret values redacted by
// the session's redaction (session.NewAction), and captured slots shown as {name}.
func planStepLines(specs []recipeStepSpec) string {
	var b strings.Builder
	for i, sp := range specs {
		line := fmt.Sprintf("  %d. %s: %s", i+1, sp.name, redactedCommand(sp.toks))
		if !sp.run {
			line += " (skipped: when condition is false)"
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// recipeHiddenFlag reports a flag whose value is never shown in a recipe review:
// request bodies and headers (they carry tokens and nested secrets the key-name
// redactor cannot see) and any flag named like a credential.
func recipeHiddenFlag(flag string) bool {
	name := strings.ToLower(strings.TrimLeft(flag, "-"))
	switch name {
	case "h", "header", "d", "data", "data-raw", "body", "b",
		"values", "setting", "settings", "settings-json", "config", "conditions", "param":
		return true
	}
	for _, w := range []string{"pass", "pwd", "cookie", "jwt", "session", "signature", "code", "token", "secret", "auth", "key", "cred", "otp"} {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

// recipeValueFlag names flags whose next argument is a plain value, so a dash-led
// value ("--sort -lastContact") is not mistaken for a short-flag cluster.
func recipeValueFlag(flag string) bool {
	switch strings.ToLower(strings.TrimLeft(flag, "-")) {
	case "sort", "fields", "exclude", "filter", "query", "limit", "skip", "order":
		return true
	}
	return false
}

// hideURLSecrets blanks what a URL can carry besides its path: user:pass@,
// every query value and the fragment. "[?" is a JMESPath filter, not a query.
func hideURLSecrets(s string) string {
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+3:]
		end := strings.IndexAny(rest, "/?#")
		if end < 0 {
			end = len(rest)
		}
		if at := strings.LastIndex(rest[:end], "@"); at >= 0 {
			s = s[:i+3] + "[redacted]" + rest[at:]
		}
	}
	q := strings.IndexAny(s, "?#")
	for q > 0 && s[q] == '?' && s[q-1] == '[' {
		n := strings.IndexAny(s[q+1:], "?#")
		if n < 0 {
			return s
		}
		q += 1 + n
	}
	if q < 0 {
		return s
	}
	head, tail := s[:q], s[q:]
	if tail[0] == '?' {
		query, frag, hasFrag := strings.Cut(tail[1:], "#")
		parts := strings.Split(query, "&")
		for i, p := range parts {
			if k, _, ok := strings.Cut(p, "="); ok {
				parts[i] = k + "=[redacted]"
			} else if p != "" {
				parts[i] = "[redacted]"
			}
		}
		tail = "?" + strings.Join(parts, "&")
		if hasFrag && frag != "" {
			tail += "#[redacted]"
		}
	} else if len(tail) > 1 {
		tail = "#[redacted]"
	}
	return head + tail
}

func redactedCommand(toks []string) string {
	out := redactedTokens(toks)
	for i := range out {
		out[i] = hideURLSecrets(out[i])
	}
	return strings.Join(out, " ")
}

func redactedTokens(toks []string) []string {
	type slot struct{ key, prefix string }
	fields := map[string]any{}
	out := make([]string, len(toks))
	slots := map[int]slot{}
	flag := ""
	for i, tok := range toks {
		tok = capSentinelRe.ReplaceAllString(tok, "{$1}")
		// A value for a known value-taking flag, or a number like "-1", is not a flag cluster.
		isVal := flag != "" && tok != "" && !strings.HasPrefix(tok, "--") && (recipeValueFlag(flag) || strings.Trim(tok[1:], "0123456789") == "")
		switch {
		case flag != "" && recipeHiddenFlag(flag): // even a value that starts with "-"
			out[i], flag = "[redacted]", ""
		case !isVal && strings.HasPrefix(tok, "-") && !strings.HasPrefix(tok, "--") && len(tok) > 2:
			// -dVALUE or a cluster like -vd VALUE: the attached tail and the next
			// argument may be a body; show only its first letter and hide the next argument too.
			// Also after a bare boolean flag ("-t -dVALUE"). shortcut: only the flags in
			// recipeValueFlag keep a dash-led value readable ("--sort -lastContact"); any
			// other value-taking flag with such a value is hidden. Replace with a
			// per-command flag table from the cobra manifest when this matters.
			out[i], flag = tok[:2]+"[redacted]", "-d"
		case !isVal && strings.HasPrefix(tok, "-") && len(tok) > 1:
			name, val, hasEq := strings.Cut(tok, "=")
			if hasEq && recipeHiddenFlag(name) {
				out[i], flag = name+"=[redacted]", ""
			} else if hasEq {
				k := fmt.Sprintf("%03d %s", i, name)
				fields[k], slots[i] = val, slot{k, name + "="}
				flag = ""
			} else {
				out[i], flag = tok, tok
			}
		default:
			label := "arg"
			if flag != "" {
				label = flag
			}
			k := fmt.Sprintf("%03d %s", i, label)
			fields[k], slots[i] = tok, slot{k, ""}
			flag = ""
		}
	}
	payload, _ := json.Marshal(fields)
	preview := session.NewAction([]string{"jc", "recipe", "run"}, nil, payload).Preview
	var red map[string]any
	if _, rest, ok := strings.Cut(preview, "\nFields: "); ok {
		body, _, _ := strings.Cut(rest, "\nSHA-256: ")
		_ = json.Unmarshal([]byte(body), &red)
	}
	idx := make([]int, 0, len(slots))
	for i := range slots {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		sl := slots[i]
		v, ok := red[sl.key]
		if !ok {
			v = "[hidden]" // never show a value the redactor did not return
		}
		out[i] = sl.prefix + fmt.Sprint(v)
	}
	return out
}
