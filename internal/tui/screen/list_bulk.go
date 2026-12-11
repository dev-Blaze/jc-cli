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
}

func (l *ListScreen) syncMarks() {
	l.table.Marks = make(map[int]bool)
	for i, row := range l.table.Rows {
		if l.marks[tui.RowID(row, l.entry.Schema.IDField)] {
			l.table.Marks[i] = true
		}
	}
}

func (l *ListScreen) toggleMark() tea.Cmd {
	id := l.focusedID()
	if l.onSelect != nil || l.provisional || id == "" {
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

func (l *ListScreen) markRange() tea.Cmd {
	if l.onSelect != nil || l.provisional || l.focusedID() == "" {
		return nil
	}
	start := l.indexOfKey(l.table.Rows, "id:"+l.anchor)
	if start < 0 {
		start = l.table.Cursor
		l.anchor = l.focusedID()
	}
	end := l.table.Cursor
	if start > end {
		start, end = end, start
	}
	if l.marks == nil {
		l.marks = make(map[string]bool)
	}
	for _, row := range l.table.Rows[start : end+1] {
		if id := tui.RowID(row, l.entry.Schema.IDField); id != "" {
			l.marks[id] = true
		}
	}
	l.syncMarks()
	return nil
}

func (l *ListScreen) markedRows() []json.RawMessage {
	var rows []json.RawMessage
	for _, row := range l.all {
		if l.marks[tui.RowID(row, l.entry.Schema.IDField)] {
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
