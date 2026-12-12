package screen

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
	"github.com/TheJumpCloud/jc-cli/internal/windows_mdm"
)

// WindowsMDMCSPShowScreen renders one Policy CSP setting in full, the TUI face
// of `jc windows-mdm csp show`. a adds it to the shared policy draft; ADMX-backed
// and {instance} settings refuse loudly. The body wraps to the width in cells
// (a long OMA path is shown whole) and scrolls when it does not fit.
type WindowsMDMCSPShowScreen struct {
	setting windows_mdm.Setting
	draft   *windowsMDMDraft
	session *session.Session

	// note is the feedback line after an add attempt.
	note      string
	noteIsErr bool

	scroll        int
	width, height int
}

func NewWindowsMDMCSPShowScreen(setting windows_mdm.Setting, draft *windowsMDMDraft) *WindowsMDMCSPShowScreen {
	return &WindowsMDMCSPShowScreen{setting: setting, draft: draft}
}

func (s *WindowsMDMCSPShowScreen) SetSession(v *session.Session) { s.session = v }

func (s *WindowsMDMCSPShowScreen) Title() string {
	return "CSP setting: " + safe(s.setting.Area+"/"+s.setting.Name)
}

func (s *WindowsMDMCSPShowScreen) Init() tea.Cmd { return nil }

// Dirty: the draft is shared with the list below; leaving this screen keeps it.
func (s *WindowsMDMCSPShowScreen) Dirty() bool { return false }

func (s *WindowsMDMCSPShowScreen) writeOK() bool { return windowsWriteOK(s.session, omaCreateArgv...) }

func (s *WindowsMDMCSPShowScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
		return s, nil
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
	}
	return s, nil
}

// body and budget: the wrapped lines and how many fit above the note and rule.
func (s *WindowsMDMCSPShowScreen) lines() []string {
	w := s.width
	if w <= 0 {
		w = 80
	}
	st := s.setting
	secret := windowsSettingSecret(st)
	var out []string
	add := func(text string, indent int) {
		pad := strings.Repeat(" ", indent)
		for _, l := range strings.Split(ansi.Hardwrap(ansi.Wordwrap(text, max(w-indent, 10), ""), max(w-indent, 10), true), "\n") {
			out = append(out, pad+l)
		}
	}
	out = append(out, style.Subtitle.Render(ansi.Truncate(safe(st.Area+"/"+st.Name), w, ellipsis())), "")
	add("OMA-URI: "+safe(st.URI), 2)
	add("Format:  "+safe(st.Format), 2)
	add("Scope:   "+safe(st.Scope), 2)
	switch {
	case st.DefaultValue != "" && secret:
		add("Default: hidden (sensitive setting)", 2)
	case st.DefaultValue != "":
		add("Default: "+safe(st.DefaultValue), 2)
	}
	if st.MinOSBuild != "" {
		add("Min OS:  "+safe(st.MinOSBuild), 2)
	}
	if st.Kind == windows_mdm.KindStandaloneCSP {
		add("Kind:    standalone CSP", 2)
	}
	if secret {
		add("Sensitive: its value is hidden in every plan and preview", 2)
	}
	if st.RequiresInstance {
		add("URI contains {instance}: substitute the real node name before creating", 2)
	}
	if st.ADMXBacked {
		add("ADMX-backed: the value must be ADMX-style XML; browse-only here", 2)
	}
	if st.Deprecated {
		add("Deprecated by Microsoft", 2)
	}
	if st.Description != "" {
		out = append(out, "")
		add(safe(st.Description), 2)
	}
	if av := st.AllowedValues; av != nil {
		switch {
		case len(av.Enum) > 0:
			out = append(out, "", style.SectionHeader.Render(ansi.Truncate(fmt.Sprintf("Allowed values (%s)", safe(av.Type)), w, ellipsis())))
			for _, e := range av.Enum {
				add(fmt.Sprintf("%-8s %s", safe(e.Value), safe(e.Description)), 4)
			}
		case av.Value != "":
			out = append(out, "")
			add(fmt.Sprintf("Allowed values (%s): %s", safe(av.Type), safe(av.Value)), 2)
		}
	}
	return out
}

// budget is how many body lines fit above the feedback line.
func (s *WindowsMDMCSPShowScreen) budget() int {
	h := s.height
	if h <= 0 {
		h = 24
	}
	b := h
	if s.note != "" {
		b -= len(s.noteLines())
	}
	return max(b, 1)
}

func (s *WindowsMDMCSPShowScreen) noteLines() []string {
	w := s.width
	if w <= 0 {
		w = 80
	}
	st := style.Success
	if s.noteIsErr {
		st = style.Error
	}
	var out []string
	for _, l := range strings.Split(ansi.Hardwrap(ansi.Wordwrap(s.note, w, ""), w, true), "\n") {
		out = append(out, st.Render(l))
	}
	return out
}

func (s *WindowsMDMCSPShowScreen) maxScroll() int { return max(len(s.lines())-s.budget(), 0) }

func (s *WindowsMDMCSPShowScreen) scrollBy(d int) tea.Cmd {
	s.scroll = max(0, min(s.scroll+d, s.maxScroll()))
	return nil
}

// Bindings are the keys that act now: scrolling only when the body overflows,
// draft keys only when the session can write.
func (s *WindowsMDMCSPShowScreen) Bindings() []binding.Binding {
	overflow := func() bool { return s.maxScroll() > 0 }
	return []binding.Binding{
		adv(groupAct, 90, "a", "add to draft", []string{"a"}, s.addToDraft, s.writeOK),
		adv(groupAct, 80, "c", "author", []string{"c"}, s.author, func() bool { return len(s.draft.settings) > 0 && s.writeOK() }),
		hid(teach("Draft is empty: press a to add this setting first"), func() bool { return len(s.draft.settings) == 0 && s.writeOK() }, "c"),
		hid(func() tea.Cmd { return writeBlockedFlash(s.session, "") }, func() bool { return !s.writeOK() }, "a", "c"),
		adv(groupNav, 70, "j/k", "scroll", []string{"j", "down"}, func() tea.Cmd { return s.scrollBy(1) }, overflow),
		hid(func() tea.Cmd { return s.scrollBy(-1) }, overflow, "k", "up"),
		hid(func() tea.Cmd { return s.scrollBy(s.budget()) }, overflow, "pgdown", " "),
		hid(func() tea.Cmd { return s.scrollBy(-s.budget()) }, overflow, "pgup"),
		adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, nil),
	}
}

func (s *WindowsMDMCSPShowScreen) author() tea.Cmd {
	draft := s.draft
	return func() tea.Msg { return tui.PushScreenMsg{Screen: NewWindowsMDMOMAURIFormScreen(draft)} }
}

// addToDraft enforces the v1 authoring boundary shared with the list.
func (s *WindowsMDMCSPShowScreen) addToDraft() tea.Cmd {
	if note, refused := draftRefusal(s.setting); refused {
		s.note, s.noteIsErr = note, true
		return nil
	}
	if !s.draft.add(s.setting) {
		s.note, s.noteIsErr = "Already in the draft.", false
		return nil
	}
	s.note, s.noteIsErr = fmt.Sprintf("Added: draft has %d setting(s). Press c to author the policy.", len(s.draft.settings)), false
	if s.setting.Scope == "user" {
		s.note += " This setting is user-scoped; JumpCloud's template is device-scoped and may not apply it."
	}
	s.scroll = min(s.scroll, s.maxScroll())
	return nil
}

func (s *WindowsMDMCSPShowScreen) View() string {
	lines := s.lines()
	b := s.budget()
	s.scroll = max(0, min(s.scroll, max(len(lines)-b, 0)))
	end := min(len(lines), s.scroll+b)
	out := append([]string(nil), lines[s.scroll:end]...)
	if s.note != "" {
		out = append(out, s.noteLines()...)
	}
	return strings.Join(out, "\n")
}

// wrapTUIText soft-wraps prose to the given width, preserving words. It is kept
// for the bundle screens, which call it; new code wraps with ansi.Wordwrap.
func wrapTUIText(text string, width int) string {
	if width < 20 {
		width = 76
	}
	words := strings.Fields(text)
	var lines []string
	var cur strings.Builder
	for _, w := range words {
		if cur.Len() > 0 && cur.Len()+1+len(w) > width {
			lines = append(lines, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(w)
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return strings.Join(lines, "\n  ")
}
