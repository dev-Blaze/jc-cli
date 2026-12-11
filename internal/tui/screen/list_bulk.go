package screen

import (
	"encoding/json"

	"github.com/TheJumpCloud/jc-cli/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
)

func (l *ListScreen) focusedID() string {
	return tui.RowID(l.table.SelectedRow(), l.entry.Schema.IDField)
}

func (l *ListScreen) clearMarks() {
	l.marks = nil
	l.anchor = ""
	l.table.Marks = nil
	l.memo.rev++
}

// syncMarks reconciles the marks with the loaded rows: a mark whose row is no
// longer loaded (deleted, or dropped by a refresh) is forgotten, so the count
// and every batch only ever cover rows that are on hand. It never adds a mark.
func (l *ListScreen) syncMarks() {
	l.memo.rev++
	if len(l.marks) > 0 {
		loaded := make(map[string]bool, len(l.all))
		for _, row := range l.all {
			loaded[tui.RowID(row, l.entry.Schema.IDField)] = true
		}
		for id := range l.marks {
			if !loaded[id] {
				delete(l.marks, id)
			}
		}
	}
	l.table.Marks = make(map[int]bool)
	for i, row := range l.table.Rows {
		if l.marks[tui.RowID(row, l.entry.Schema.IDField)] {
			l.table.Marks[i] = true
		}
	}
}

func (l *ListScreen) toggleMark() tea.Cmd {
	id := l.focusedID()
	if l.onSelect != nil || l.provisional || id == "" || l.bulk != nil {
		return nil
	}
	if l.marks == nil {
		l.marks = make(map[string]bool)
	}
	if l.marks[id] {
		delete(l.marks, id)
	} else {
		l.marks[id] = true
	}
	l.anchor = id
	l.syncMarks()
	return nil
}

// rangeIDs are the IDs from the anchor (or the focused row without one) to the
// focused row, in table order.
func (l *ListScreen) rangeIDs() []string {
	if l.focusedID() == "" {
		return nil
	}
	start := l.indexOfKey(l.table.Rows, "id:"+l.anchor)
	if start < 0 {
		start = l.table.Cursor
	}
	end := l.table.Cursor
	if start > end {
		start, end = end, start
	}
	var ids []string
	for _, row := range l.table.Rows[start : end+1] {
		if id := tui.RowID(row, l.entry.Schema.IDField); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// rangeAdds reports whether V would mark something new.
func (l *ListScreen) rangeAdds() bool {
	for _, id := range l.rangeIDs() {
		if !l.marks[id] {
			return true
		}
	}
	return false
}

func (l *ListScreen) markRange() tea.Cmd {
	if l.onSelect != nil || l.provisional || l.focusedID() == "" || l.bulk != nil {
		return nil
	}
	if l.indexOfKey(l.table.Rows, "id:"+l.anchor) < 0 {
		l.anchor = l.focusedID()
	}
	if l.marks == nil {
		l.marks = make(map[string]bool)
	}
	for _, id := range l.rangeIDs() {
		l.marks[id] = true
	}
	l.syncMarks()
	return nil
}

// clearMarksKey is esc while rows are marked.
func (l *ListScreen) clearMarksKey() tea.Cmd {
	l.clearMarks()
	l.syncMarks()
	return nil
}

func (l *ListScreen) markedRows() []json.RawMessage {
	var rows []json.RawMessage
	seen := map[string]bool{}
	for _, row := range l.all {
		if id := tui.RowID(row, l.entry.Schema.IDField); l.marks[id] && !seen[id] {
			seen[id] = true
			rows = append(rows, row)
		}
	}
	return rows
}

func (l *ListScreen) markedIDs() []string {
	rows := l.markedRows()
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, tui.RowID(row, l.entry.Schema.IDField))
	}
	return ids
}

// markCount is how many loaded rows are marked: what the header shows.
func (l *ListScreen) markCount() int { return len(l.marks) }
