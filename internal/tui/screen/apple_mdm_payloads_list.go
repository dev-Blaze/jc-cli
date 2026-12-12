package screen

import (
	"encoding/json"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/TheJumpCloud/jc-cli/internal/apple_mdm"
	"github.com/TheJumpCloud/jc-cli/internal/tui"
	"github.com/TheJumpCloud/jc-cli/internal/tui/binding"
	"github.com/TheJumpCloud/jc-cli/internal/tui/component"
	"github.com/TheJumpCloud/jc-cli/internal/tui/session"
	"github.com/TheJumpCloud/jc-cli/internal/tui/style"
)

// applePayloadCatalogLoader is overridable for tests. Defaults to the
// real embedded catalog from internal/apple_mdm/catalog.go.
var applePayloadCatalogLoader = func() (*apple_mdm.Catalog, error) {
	return apple_mdm.Default()
}

// AppleMDMPayloadsListScreen browses the vendored Apple Configuration
// Profile catalog. It is a PickList over the embedded schemas, so it works
// offline and needs no session beyond the write gate on the screens it opens.
type AppleMDMPayloadsListScreen struct {
	session       *session.Session
	list          *component.PickList[apple_mdm.Payload]
	all           []apple_mdm.Payload
	width, height int
	err           string
	loaded        bool
	release       string
}

// NewAppleMDMPayloadsListScreen builds a fresh list screen. The
// catalog load happens in Init so tests can inject a stub via
// applePayloadCatalogLoader.
func NewAppleMDMPayloadsListScreen() *AppleMDMPayloadsListScreen {
	s := &AppleMDMPayloadsListScreen{width: 80}
	pl := component.NewPickList(component.PickListOptions[apple_mdm.Payload]{
		ID:     func(p apple_mdm.Payload) string { return p.ID },
		Search: func(p apple_mdm.Payload) string { return p.Type + " " + p.Title + " " + p.Description },
		Row:    s.row,
		Noun:   "Apple payloads",
	})
	s.list = pl
	s.fit()
	pl.Loading = true
	return s
}

// platformsWideAt is the width from which the PLATFORMS column fits beside the others.
const platformsWideAt = 100

// colWidths splits the row among TYPE, TITLE and (when it fits) PLATFORMS so
// the table never needs horizontal scrolling: the cells are cut here, by cell
// width, before the table measures them.
func (s *AppleMDMPayloadsListScreen) colWidths() (typeW, titleW, platW int) {
	avail := max(s.width-tableChrome(2), 20)
	if s.width >= platformsWideAt {
		platW = 31
		avail = max(s.width-tableChrome(3)-platW, 20)
	}
	typeW = avail * 55 / 100
	return typeW, avail - typeW, platW
}

func (s *AppleMDMPayloadsListScreen) row(p apple_mdm.Payload) json.RawMessage {
	typeW, titleW, platW := s.colWidths()
	title := p.Title
	if title == "" {
		title = t51Dash()
	}
	b, _ := json.Marshal(map[string]string{
		"type":      cellTrunc(safe(p.Type), typeW),
		"title":     cellTrunc(safe(title), titleW),
		"platforms": cellTrunc(safe(strings.Join(availablePlatformsForList(p.SupportedOS), ",")), platW),
	})
	return b
}

// fit chooses the columns for the current width and rebuilds the rows.
func (s *AppleMDMPayloadsListScreen) fit() {
	specs := []component.Column{{Key: "type", Title: "TYPE", MinWidth: 10, Flex: 1}, {Key: "title", Title: "TITLE", MinWidth: 8, Flex: 1}}
	if _, _, platW := s.colWidths(); platW > 0 {
		specs = append(specs, component.Column{Key: "platforms", Title: "PLATFORMS", MinWidth: platW + 1}) // the last column loses a cell to the scrollbar
	}
	s.list.Options.Specs = specs
	s.list.SetItems(s.all)
}

// SetSession attaches the session; it decides whether the screens this one
// opens offer to create a policy.
func (s *AppleMDMPayloadsListScreen) SetSession(v *session.Session) { s.session = v }

// Title matches the Home label.
func (s *AppleMDMPayloadsListScreen) Title() string { return "Apple MDM Payloads" }

// TextInputActive keeps q, ? and the other shell keys out of the filter.
func (s *AppleMDMPayloadsListScreen) TextInputActive() bool { return s.list.Filtering() }

// HelpKeys is the legacy hint string, derived from Bindings.
func (s *AppleMDMPayloadsListScreen) HelpKeys() string { return hints(s.Bindings()) }

func (s *AppleMDMPayloadsListScreen) Init() tea.Cmd {
	s.loadCatalog()
	return nil
}

func (s *AppleMDMPayloadsListScreen) loadCatalog() {
	cat, err := applePayloadCatalogLoader()
	if err != nil {
		s.err = err.Error()
		s.list.Loading, s.list.Err = false, fmt.Errorf("Error loading catalog: %w", err)
		return
	}
	s.err = ""
	s.all = cat.All()
	s.release = cat.Release
	s.list.Loading, s.list.Err = false, nil
	s.list.SetItems(s.all)
	s.loaded = true
}

func (s *AppleMDMPayloadsListScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		if m.Width != s.width {
			s.width = m.Width
			s.fit()
		}
		s.height = m.Height
	case tea.MouseMsg:
		if s.err == "" {
			top := 0
			if s.loaded { // the count line
				top = 1
			}
			t62PickMouse(s.list, m, top)
		}
	case tea.KeyMsg:
		if cmd, ok := tui.BindingMap(s.Bindings()).Dispatch(m); ok {
			return s, cmd
		}
		if s.err == "" {
			return s, s.list.Update(m) // filter text
		}
	}
	return s, nil
}

// Bindings are the keys of the current state; footer, help and dispatch share them.
func (s *AppleMDMPayloadsListScreen) Bindings() []binding.Binding {
	back := adv(groupNav, 50, "esc", "back", []string{"esc"}, popCmd, func() bool { return s.list.Filter() == "" })
	switch {
	case s.err != "":
		return []binding.Binding{adv(groupAct, 90, "r", "reload", []string{"r"}, s.reload, nil), back}
	case s.list.Filtering():
		return t51PickBindings(s.list, "", nil)
	}
	selected := func() bool { _, ok := s.list.Selected(); return ok }
	bs := t51PickBindings(s.list, "open", s.openRow)
	return append(bs,
		adv(groupAct, 50, "r", "reload", []string{"r"}, s.reload, nil),
		adv(groupAct, 40, "y", "copy type", []string{"y"}, func() tea.Cmd {
			if p, ok := s.list.Selected(); ok {
				return copyCLI(p.Type)
			}
			return nil
		}, selected),
		back)
}

func (s *AppleMDMPayloadsListScreen) reload() tea.Cmd {
	s.loadCatalog()
	if s.err != "" {
		return nil
	}
	return flashCmd("Catalog reloaded", component.Info)
}

func (s *AppleMDMPayloadsListScreen) openRow(p apple_mdm.Payload) tea.Cmd {
	return func() tea.Msg {
		return tui.PushScreenMsg{Screen: NewAppleMDMPayloadsShowScreen(p)}
	}
}

// View renders the catalog count line and the table.
func (s *AppleMDMPayloadsListScreen) View() string {
	w, h := s.width, s.height
	if w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	head := ""
	if s.loaded {
		head = style.Subtitle.Render(cellTrunc(fmt.Sprintf("%d payloads %s release %s", len(s.all), style.Glyphs().Sep, safe(s.release)), w))
	}
	chrome := 0
	if head != "" {
		chrome = 1
	}
	t51Sized(s.list, w, h, chrome)
	if head == "" {
		return s.list.View()
	}
	return head + "\n" + s.list.View()
}

// applePlatforms is the display order for the PLATFORMS column. Matches
// the CLI's `apple-mdm payloads list` table for consistency across
// surfaces. Stripped to the values that actually appear in Apple's
// vendored schemas (Release-v26.4).
var appleListPlatforms = []string{"iOS", "macOS", "tvOS", "visionOS", "watchOS"}

func availablePlatformsForList(s apple_mdm.SupportedOS) []string {
	out := make([]string, 0, len(appleListPlatforms))
	for _, plat := range appleListPlatforms {
		if sup, ok := s[plat]; ok && sup.Available() {
			out = append(out, plat)
		}
	}
	return out
}

// truncateTUI clips a string to n terminal cells, ending with an ellipsis.
// It is the compatibility wrapper other screens still call: cell-safe (wide
// and combining characters), and it strips terminal controls first.
func truncateTUI(s string, n int) string { return cellTrunc(safe(s), n) }

// t51Dash is the placeholder for an empty value, ASCII-safe.
func t51Dash() string {
	if style.Glyphs().Focus == ">" {
		return "-"
	}
	return style.Glyphs().Dash
}
