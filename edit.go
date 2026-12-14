package main

/* Editing primitives.

Every edit bigger than "type one char" goes through the same three layers:

spliceLines   - swaps a range of lines for new ones, keeping highlightedFile aligned with loadedFile (no flash of uncolored text).
replaceLines  - spliceLines + ONE undo step + cursor placement.
replaceRange  - replaces the text between two positions (charwise, can span lines, text can contain '\n'). Built on replaceLines.

Line commands (Tab, Shift+Tab, Ctrl+Backspace, Ctrl+\ ...) are just a
func(line string) string handed to applyToLines, which runs it on the selected
lines, or on the cursor line when nothing is selected. Writing a new line
command is writing one small function.
*/

import (
    "strings"
    "unicode"
)

// Above this many new lines, spliceLines doesn't recolor them one by one and lets the background highlighter do it (it only colors the viewport anyway).
const recolorLimit = 300

func runeLen(s string) int { return len([]rune(s)) }

func clampPos(p [2]int) [2]int {
    if p[1] < 1 { p[1] = 1 }
    if p[1] > len(loadedFile) { p[1] = len(loadedFile) }
    if p[0] < 1 { p[0] = 1 }
    if max := runeLen(loadedFile[p[1]-1]) + 1; p[0] > max { p[0] = max }
    return p
}

func posLess(a, b [2]int) bool { return a[1] < b[1] || (a[1] == b[1] && a[0] < b[0]) }

func clampCursor() { cursor_pos = clampPos(cursor_pos) }

func spliceLines(start, end int, newLines []string) {
    if start < 0 { start = 0 }
    if start > len(loadedFile) { start = len(loadedFile) }
    if end > len(loadedFile) { end = len(loadedFile) }
    if end < start { end = start }

    hlAligned := highlightedFile != nil && len(highlightedFile) == len(loadedFile)

    tail := append([]string{}, loadedFile[end:]...)
    loadedFile = append(append(loadedFile[:start], newLines...), tail...)
    if len(loadedFile) == 0 { loadedFile = []string{""} }

    if hlAligned {
        colored := make([]string, len(newLines))
        for i, l := range newLines {
            if highlighting && len(newLines) <= recolorLimit {
                colored[i] = colorupLine(l, fileType)
            } else {
                colored[i] = l
            }
        }
        htail := append([]string{}, highlightedFile[end:]...)
        highlightedFile = append(append(highlightedFile[:start], colored...), htail...)
        if len(highlightedFile) != len(loadedFile) { highlightedFile = nil }
    }
    markChanged()
}

func sameLines(a, b []string) bool {
    if len(a) != len(b) { return false }
    for i := range a {
        if a[i] != b[i] { return false }
    }
    return true
}

// replaceLines replaces loadedFile[start:end] (0 based, end exclusive) with newLines,
// moves the cursor to after and records it as one undo step that restores before.
func replaceLines(start, end int, newLines []string, before [2]int, after [2]int) {
    if start < 0 { start = 0 }
    if end > len(loadedFile) { end = len(loadedFile) }
    if end < start { end = start }
    // Never let the file become empty, spliceLines would add a "" line that the undo record doesn't know about.
    if start == 0 && end == len(loadedFile) && len(newLines) == 0 { newLines = []string{""} }

    old := append([]string{}, loadedFile[start:end]...)
    nl := append([]string{}, newLines...)

    if !sameLines(old, nl) {
        spliceLines(start, end, nl)
    }
    cursor_pos = after
    clampCursor()
    sticky_column = cursor_pos[0]

    if !sameLines(old, nl) {
        saveForUndo([]UndoAction{{kind: undoReplace, line_num: start, old_lines: old, new_lines: nl}}, before)
    }
    updateScroll()
}

func replaceRange(s, e [2]int, text string) {
    s, e = clampPos(s), clampPos(e)
    if posLess(e, s) { s, e = e, s }
    before := cursor_pos

    first := []rune(loadedFile[s[1]-1])
    last := []rune(loadedFile[e[1]-1])
    prefix := string(first[:s[0]-1])
    suffix := string(last[e[0]-1:])

    parts := strings.Split(text, "\n")
    n := len(parts) - 1
    newLines := append([]string{}, parts...)
    newLines[0] = prefix + newLines[0]

    var after [2]int
    if n == 0 {
        after = [2]int{runeLen(prefix) + runeLen(parts[0]) + 1, s[1]}
    } else {
        after = [2]int{runeLen(parts[n]) + 1, s[1] + n}
    }
    newLines[n] += suffix

    replaceLines(s[1]-1, e[1], newLines, before, after)
}

// textBetween returns the text in [s, e), lines joined with '\n'.
func textBetween(s, e [2]int) string {
    s, e = clampPos(s), clampPos(e)
    if posLess(e, s) { s, e = e, s }
    if s[1] == e[1] {
        r := []rune(loadedFile[s[1]-1])
        return string(r[s[0]-1 : e[0]-1])
    }
    var b strings.Builder
    b.WriteString(string([]rune(loadedFile[s[1]-1])[s[0]-1:]))
    for l := s[1] + 1; l < e[1]; l++ {
        b.WriteString("\n" + loadedFile[l-1])
    }
    b.WriteString("\n" + string([]rune(loadedFile[e[1]-1])[:e[0]-1]))
    return b.String()
}

// squashUndoSince merges every undo group pushed after 'mark' (a len(undo_stack)
// taken earlier) into one, so a compound command (delete selection + type a char,
// delete selection + paste...) is undone with a single Ctrl+U.
func squashUndoSince(mark int) {
    if mark < 0 || mark >= len(undo_stack)-1 { return }
    g := undo_stack[mark]
    g.actions = append([]UndoAction{}, g.actions...)
    for _, h := range undo_stack[mark+1:] {
        g.actions = append(g.actions, h.actions...)
        g.after_cursor = h.after_cursor
    }
    undo_stack = append(undo_stack[:mark], g)
}

// ---------------------------------------------------------------------------
// Line commands
// ---------------------------------------------------------------------------

// targetLineRange returns the 0 based inclusive range of lines a line command
// acts on: the selected lines, or the cursor line. A selection that ends at
// column 1 of a line doesn't include that line (that's how "whole line"
// selections made with Shift+Down look).
func targetLineRange() (int, int) {
    if !hasSelection() {
        return cursor_pos[1] - 1, cursor_pos[1] - 1
    }
    s, e := selectionBounds()
    first, last := s[1]-1, e[1]-1
    if e[0] == 1 && last > first { last-- }
    return first, last
}

// applyToLines runs fn on every target line as one undo step. The cursor and the
// selection anchor move together with the text of their line (so indenting a line
// keeps the cursor on the same character).
func applyToLines(fn func(string) string) {
    first, last := targetLineRange()
    before := cursor_pos

    newLines := make([]string, 0, last-first+1)
    for i := first; i <= last; i++ {
        newLines = append(newLines, fn(loadedFile[i]))
    }

    shift := func(p [2]int) [2]int {
        idx := p[1] - 1
        if idx < first || idx > last { return p }
        newLen := runeLen(newLines[idx-first])
        d := newLen - runeLen(loadedFile[idx])
        if p[0] == 1 && d > 0 { return p } // keep whole line selections whole
        orig := p[0]
        p[0] += d
        if p[0] < 1 { p[0] = 1 }
        // Don't let a selection end slide to column 1: that would drop its line
        // from the selection (see targetLineRange) and the next command would skip it.
        if hasSelection() && orig > 1 && p[0] == 1 && newLen > 0 { p[0] = 2 }
        if p[0] > newLen+1 { p[0] = newLen + 1 }
        return p
    }
    newCursor := shift(cursor_pos)
    newAnchor := shift(sel_anchor)

    replaceLines(first, last+1, newLines, before, newCursor)
    if sel_active { sel_anchor = newAnchor }
}

func indentLine(l string) string {
    if l == "" { return l } // Don't fill empty lines with trailing spaces.
    return "    " + l
}

func dedentLine(l string) string {
    n := 0
    for n < 4 && n < len(l) && l[n] == ' ' { n++ }
    return l[n:]
}

func trimIndentLine(l string) string { return strings.TrimLeft(l, " \t") }

func clearLine(string) string { return "" }

func cmdIndent()     { applyToLines(indentLine) }
func cmdDedent()     { applyToLines(dedentLine) }
func cmdTrimIndent() { applyToLines(trimIndentLine) }
func cmdClearLines() { applyToLines(clearLine) }

// moveLines moves the target lines one line up (dir = -1) or down (dir = 1).
func moveLines(dir int) {
    first, last := targetLineRange()
    if (dir < 0 && first == 0) || (dir > 0 && last >= len(loadedFile)-1) { return }
    before := cursor_pos
    block := append([]string{}, loadedFile[first:last+1]...)
    if dir < 0 {
        block = append(block, loadedFile[first-1])
        replaceLines(first-1, last+1, block, before, [2]int{cursor_pos[0], cursor_pos[1] - 1})
    } else {
        block = append([]string{loadedFile[last+1]}, block...)
        replaceLines(first, last+2, block, before, [2]int{cursor_pos[0], cursor_pos[1] + 1})
    }
    if sel_active { sel_anchor[1] += dir }
}

// DuplicateLines inserts a copy of the target lines right below them.
func duplicateLines() {
    first, last := targetLineRange()
    n := last - first + 1
    block := append([]string{}, loadedFile[first:last+1]...)
    replaceLines(last+1, last+1, block, cursor_pos, [2]int{cursor_pos[0], cursor_pos[1] + n})
    if sel_active { sel_anchor[1] += n }
}

// DeleteTargetLines removes the target lines entirely.
func deleteTargetLines() {
    first, last := targetLineRange()
    replaceLines(first, last+1, nil, cursor_pos, [2]int{1, first + 1})
    clearSelection()
}

// -----------------------------------------
// Word commands
// -----------------------------------------

// insertText inserts text at the cursor, replacing the selection if there is one.
// One undo step.
func insertText(text string) {
    mark := len(undo_stack)
    if hasSelection() {
        deleteSelection()
    }
    clearSelection()
    replaceRange(cursor_pos, cursor_pos, text)
    squashUndoSince(mark)
}

func cmdBackspace() {
    if hasSelection() {
        deleteSelection()
        return
    }
    clearSelection()
    if cursor_pos[0] > 1 {
        replaceRange([2]int{cursor_pos[0] - 1, cursor_pos[1]}, cursor_pos, "")
    } else if cursor_pos[1] > 1 { // join with the previous line
        prev := cursor_pos[1] - 1
        replaceRange([2]int{runeLen(loadedFile[prev-1]) + 1, prev}, cursor_pos, "")
    }
}

func cmdNewline() {
    mark := len(undo_stack)
    if hasSelection() {
        deleteSelection()
    }
    clearSelection()
    before := cursor_pos
    line := []rune(loadedFile[cursor_pos[1]-1])
    left := string(line[:cursor_pos[0]-1])
    right := string(line[cursor_pos[0]-1:])
    indent := ""
    if auto_indenting {
        indent = left[:len(left)-len(strings.TrimLeft(left, " "))]
    }
    after := [2]int{len(indent) + 1, cursor_pos[1] + 1}
    replaceLines(cursor_pos[1]-1, cursor_pos[1], []string{left, indent + right}, before, after)
    squashUndoSince(mark)
}

var wordDelimiters = " \t.[]{}-#@/\\^?!()$%*+£:;,<>|&=\"'`~"

func isWordRune(r rune) bool { return !strings.ContainsRune(wordDelimiters, r) }

// wordBounds returns the 1 based [start, end) columns of the word under (or just
// before) the cursor. start == end means there's no word there.
func wordBounds() (int, int) {
    line := []rune(loadedFile[cursor_pos[1]-1])
    i := cursor_pos[0] - 1
    if i >= len(line) || (i < len(line) && !isWordRune(line[i])) {
        i-- // Cursor at the end of a word, use the char before it.
    }
    if i < 0 || i >= len(line) || !isWordRune(line[i]) {
        return cursor_pos[0], cursor_pos[0]
    }
    s, e := i, i+1
    for s > 0 && isWordRune(line[s-1]) { s-- }
    for e < len(line) && isWordRune(line[e]) { e++ }
    return s + 1, e + 1
}

func toggleCase(s string) string {
    for _, r := range s {
        if unicode.IsLower(r) { return strings.ToUpper(s) }
    }
    return strings.ToLower(s)
}

// cmdToggleCase toggles the case of the selection, or of the word under the cursor.
// The cursor (and selection) stay where they were.
func cmdToggleCase() {
    keep := cursor_pos
    var s, e [2]int
    if hasSelection() {
        s, e = selectionBounds()
    } else {
        ws, we := wordBounds()
        s, e = [2]int{ws, cursor_pos[1]}, [2]int{we, cursor_pos[1]}
    }
    if s == e { return }
    anchor := sel_anchor
    replaceRange(s, e, toggleCase(textBetween(s, e)))
    cursor_pos = clampPos(keep)
    sel_anchor = anchor
}

// cmdDeleteWord deletes the selection, or the word under the cursor.
func cmdDeleteWord() {
    if hasSelection() {
        deleteSelection()
        return
    }
    ws, we := wordBounds()
    if ws == we { return }
    replaceRange([2]int{ws, cursor_pos[1]}, [2]int{we, cursor_pos[1]}, "")
}

// resetBuffers is called when loadedFile is swapped for a different file:
// the old undo history, selection and highlights don't apply anymore.
func resetBuffers() {
    undo_stack = undo_stack[:0]
    redo_stack = redo_stack[:0]
    clearSelection()
    highlightedFile = nil
    markChanged()
}
