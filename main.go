package main

// 0.5 IS HERE BOYYYYYSSSSS!!!!
// And its worst than ever!!!!

// Also: idk how to fix forever the lag on large files with lua highlighting system so if anyone has a solution he is free to suggest it.

import (
    "fmt"
    "time"
    "strings"
    "strconv"
    "golang.org/x/term"
    "os"
    "os/exec"
    "sync"

    lua "github.com/yuin/gopher-lua"
)

type KeyState struct {
    Char rune
    Key  Key
}

// Kind values for UndoAction.
const undoEdit   int8 = 0 // A line's text changed in place (old_str -> new_str).
const undoInsert int8 = 1 // A brand new line was inserted at line_num (undo must delete it).
const undoDelete int8 = 2 // A line was removed from line_num (undo must re-insert old_str there).
const undoReplace int8 = 3 // Lines [line_num, line_num+len(old_lines)) were replaced by new_lines (multi line edits).

type UndoAction struct {
    kind      int8
    line_num  int
    old_str   string
    new_str   string
    old_lines []string // Only for undoReplace.
    new_lines []string // Only for undoReplace.
}

// UndoGroup is a set of UndoActions.
type UndoGroup struct {
    actions      []UndoAction
    cursor_pos   [2]int // Cursor position BEFORE the edit, restored on undo.
    after_cursor [2]int // Cursor position AFTER the edit, restored on redo.
}

const normalMode       int8 = 0
const commandMode      int8 = 1
const wordMode         int8 = 2
const pluginMode       int8 = 3 // COMING SOON (maybe)
const visualMode       int8 = 4

var cursor_pos         [2]int
var show_pos           [2]int
var sticky_column      int = 1
var scroll             int = 0
var scroll_x           int = 0
var globalKey          KeyState
var loadedFile         []string
var nameFile           string
var fileType           string
var mode               int8
var globalAsk          string
var globalPrompt       string

var cursor_line_count_bg      string = "\x1b[48;2;65;65;65m"
var cursor_line_count_fg      string = "\x1b[1;33m"
var line_count_bg             string = "\x1b[48;2;34;34;34m"
var line_count_fg             string = ""
var bg_color                  string = "\x1b[48;2;31;31;31m"
var bottom_bar_bg             string = "\x1b[48;2;24;24;24m"
var bottom_bar_fg             string = ""
var cursor_type               string = "\x1b[2 q"
var fg_color                  string = "\x1b[38;2;220;220;220m"

var auto_indenting      bool   = true
var highlighting        bool   = true
var toggle_mode_after   bool   = false
var line_count          bool   = true

var undo_stack          = []UndoGroup{} // History of applied edits, most recent last.
var redo_stack          = []UndoGroup{} // Groups popped off undo_stack by undo(), most recent last.
const undo_max_size     int = 1000      // Cap so memory doesn't grow forever on long sessions.

var changed             = true // Variable that checks if the file is changed.

var mu sync.Mutex

var highlightedFile []string
var fileVersion int

var lastScroll  int = -1
var lastHeight  int = -1
var lastVersion int = -1

func markChanged() {
    changed = true
    fileVersion++
    if highlightedFile != nil && len(highlightedFile) != len(loadedFile) {
        highlightedFile = nil // Reset
    }
}

func markLineChanged(lineIdx int) {
    markChanged()
    if highlightedFile != nil && lineIdx >= 0 && lineIdx < len(highlightedFile) && lineIdx < len(loadedFile) {
        if highlighting {
            highlightedFile[lineIdx] = colorupLine(loadedFile[lineIdx], fileType)
        } else {
            highlightedFile[lineIdx] = loadedFile[lineIdx]
        }
    }
}

func syntaxHighlighter() {
    for {
        time.Sleep(20 * time.Millisecond)

        mu.Lock()
        termSize := returnTermSize()
        height := termSize[1] - 2
        if height < 1 { height = 1 }

        s := scroll
        v := fileVersion

        if highlightedFile == nil || len(highlightedFile) != len(loadedFile) {
            highlightedFile = make([]string, len(loadedFile))
        }

        startLine := s + 1
        endLine := s + height
        if endLine > len(loadedFile) {
            endLine = len(loadedFile)
        }

        needsHighlight := changed || lastVersion != v || lastScroll != s || lastHeight != height
        if !needsHighlight {
            mu.Unlock()
            continue
        }

        text := strings.Join(loadedFile, "\n")
        ft := fileType
        lastVersion = v
        lastScroll = s
        lastHeight = height
        changed = false
        mu.Unlock()

        result := colorupViewport(text, ft, startLine, endLine)

        mu.Lock()
        if fileVersion == v && scroll == s {
            for i := 0; i < len(result); i++ {
                lineIdx := (startLine - 1) + i
                if lineIdx >= 0 && lineIdx < len(highlightedFile) {
                    highlightedFile[lineIdx] = result[i]
                }
            }
        }
        mu.Unlock()
    }
}

func insertLine(index int) { loadedFile = append(loadedFile[:index], append([]string{""}, loadedFile[index:]...)...) }

func contains(arr []string, target string) bool { // Helper function to see if a element is in an array.
    for _, v := range arr {
        if v == target {
            return true
        }
    }
    return false
}

func insertAtLine(lineIndex int, charIndex int, value string) {
    runes := []rune(loadedFile[lineIndex])
    loadedFile[lineIndex] = string(runes[:charIndex]) + value + string(runes[charIndex:])
}

func undo() {
    if len(undo_stack) == 0 { return }

    group := undo_stack[len(undo_stack)-1]
    undo_stack = undo_stack[:len(undo_stack)-1]

    // Apply the group's actions in reverse order so multiline groups.
    // (Ex. an Enter split, which touches two lines) unwind cleanly.
    // All changes go through spliceLines so highlightedFile stays aligned.
    for i := len(group.actions) - 1; i >= 0; i-- {
        a := group.actions[i]
        switch a.kind {
        case undoEdit:
            if a.line_num >= 0 && a.line_num < len(loadedFile) {
                spliceLines(a.line_num, a.line_num+1, []string{a.old_str})
            }
        case undoInsert:
            // This action recorded the insertion of a new line at line_num.
            // Undoing it means deleting that line now.
            if a.line_num >= 0 && a.line_num < len(loadedFile) {
                spliceLines(a.line_num, a.line_num+1, nil)
            }
        case undoDelete:
            // This action recorded the removal of a line at line_num.
            // Undoing it means re-inserting old_str back at that position.
            spliceLines(a.line_num, a.line_num, []string{a.old_str})
        case undoReplace:
            spliceLines(a.line_num, a.line_num+len(a.new_lines), a.old_lines)
        }
    }

    cursor_pos = group.cursor_pos
    clampCursor()
    sticky_column = cursor_pos[0]

    redo_stack = append(redo_stack, group)
}

// Redo reapplies the most recent undone action group.
func redo() {
    if len(redo_stack) == 0 { return }

    group := redo_stack[len(redo_stack)-1]
    redo_stack = redo_stack[:len(redo_stack)-1]

    for _, a := range group.actions {
        switch a.kind {
        case undoEdit:
            if a.line_num >= 0 && a.line_num < len(loadedFile) {
                spliceLines(a.line_num, a.line_num+1, []string{a.new_str})
            }
        case undoInsert:
            spliceLines(a.line_num, a.line_num, []string{a.new_str})
        case undoDelete:
            if a.line_num >= 0 && a.line_num < len(loadedFile) {
                spliceLines(a.line_num, a.line_num+1, nil)
            }
        case undoReplace:
            spliceLines(a.line_num, a.line_num+len(a.old_lines), a.new_lines)
        }
    }

    cursor_pos = group.after_cursor
    clampCursor()
    sticky_column = cursor_pos[0]

    undo_stack = append(undo_stack, group)
}

// saveForUndo records a group of actions, call it AFTER moving the cursor.
// The current cursor_pos is stored as the position to restore on redo.
func saveForUndo(actions []UndoAction, before_cursor [2]int) {
    if len(actions) == 0 { return }

    undo_stack = append(undo_stack, UndoGroup{actions: actions, cursor_pos: before_cursor, after_cursor: cursor_pos})
    redo_stack = redo_stack[:0]

    if len(undo_stack) > undo_max_size {
        undo_stack = undo_stack[len(undo_stack)-undo_max_size:]
    }
}

func saveEditForUndo(line_num int, old_str string, new_str string, before_cursor [2]int) {
    if old_str == new_str { return } // No op edits shouldn't pollute history.
    saveForUndo([]UndoAction{{kind: undoEdit, line_num: line_num, old_str: old_str, new_str: new_str}}, before_cursor)
}

func updateScroll() {
        termSize := returnTermSize()
        termWidth := termSize[0] - 8
        termHeight := termSize[1] - 2

        show_pos = [2]int{cursor_pos[0], cursor_pos[1] - scroll}

        if show_pos[1] > termHeight {
            scroll += show_pos[1] - termHeight
            show_pos[1] = termHeight
        } else if show_pos[1] < 1 {
            scroll += show_pos[1] - 1
            if scroll < 0 { scroll = 0 }
            show_pos[1] = 1
        }

        if cursor_pos[0]-scroll_x > termWidth {
            scroll_x = cursor_pos[0] - termWidth
        } else if cursor_pos[0]-scroll_x < 1 {
            scroll_x = cursor_pos[0] - 1
        }
}

// Helper function to find every match in a string of a string.
// Like strings.Index but it returns the index of each match in that string.
func findAll(string1 string, string2 string) []int {
    if len(string2) != 0 {

    matches := []int{}
    for point := 0; point < len(string1); {
        temp := strings.Index(string1[point:], string2)
        if temp != -1 {
            matches = append(matches, point+temp)
            point = point + temp + len(string2)
        } else {
            break
        }
    }
    return matches

    } else { return []int{} }
}

func hscroll(s string, offset int) string {
    runes := []rune(s)
    if offset >= len(runes) { return "" }
    return string(runes[offset:])
}

// Yet another helper function.
func ask() string {
    for {
        char, key, err := GetKey()
        if err != nil {
            panic(err)
        }
        if key == KeyEnter {
            break
        } else if key == KeyBackspace {
            if r := []rune(globalAsk); len(r) > 0 {
                globalAsk = string(r[:len(r)-1])
            }
        } else if key == KeyPaste {
            globalAsk += strings.SplitN(pastedText, "\n", 2)[0]
        } else if key == KeyRune {
            globalAsk += string(char)
        }
    }
    defer func() { globalAsk, globalPrompt = "", "" }()
    return globalAsk
}

// Yet another helper function.
func yesNoQuestion(msg string) bool {
    globalPrompt = msg
    for {
        char, _, err := GetKey()
        if err != nil {
            panic(err)
        }
        if char == 'y' {
            globalPrompt = ""
            return true
        }
        if char == 'n' {
            globalPrompt = ""
            return false
        }
    }
}

func moveCursor(direction string) {
    switch direction {
    case "up":
        if cursor_pos[1] > 1 {
            cursor_pos[1] -= 1
            if sticky_column > len([]rune(loadedFile[cursor_pos[1]-1])) {
                cursor_pos[0] = len([]rune(loadedFile[cursor_pos[1]-1])) + 1
            } else {
                cursor_pos[0] = sticky_column
            }
        }
    case "left":
        if cursor_pos[0] > 1 { cursor_pos[0] -= 1; sticky_column = cursor_pos[0] }
    case "right":
        if cursor_pos[0] <= len([]rune(loadedFile[cursor_pos[1]-1])) { cursor_pos[0] += 1; sticky_column = cursor_pos[0] }
    case "down":
        if cursor_pos[1] < len(loadedFile) {
            cursor_pos[1] += 1
            if sticky_column > len([]rune(loadedFile[cursor_pos[1]-1])) {
                cursor_pos[0] = len([]rune(loadedFile[cursor_pos[1]-1])) + 1
            } else {
                cursor_pos[0] = sticky_column
            }
        }
    case "home":
        cursor_pos[0] = 1
        sticky_column = 1
    case "end":
        cursor_pos[0] = len([]rune(loadedFile[cursor_pos[1]-1])) + 1
        sticky_column = cursor_pos[0]
    }
    updateScroll()
}

// arrowDirection maps arrow keys (plain or with Shift) and hjkl to a moveCursor direction.
func arrowDirection(key Key, char rune, vimKeys bool) string {
    switch key {
    case KeyUp, KeyShiftUp:       return "up"
    case KeyDown, KeyShiftDown:   return "down"
    case KeyLeft, KeyShiftLeft:   return "left"
    case KeyRight, KeyShiftRight: return "right"
    case KeyHome, KeyShiftHome:   return "home"
    case KeyEnd, KeyShiftEnd:     return "end"
    }
    if vimKeys && key == KeyRune {
        switch char {
        case 'h': return "left"
        case 'j': return "down"
        case 'k': return "up"
        case 'l': return "right"
        }
    }
    return ""
}

func isShiftMove(key Key) bool {
    switch key {
    case KeyShiftUp, KeyShiftDown, KeyShiftLeft, KeyShiftRight, KeyShiftHome, KeyShiftEnd:
        return true
    }
    return false
}

func openFile(file_name string) {
    if len(file_name) != 0 {
        data, err := os.ReadFile(file_name)
        if err != nil {
            loadedFile = []string{""}
        } else {
            loadedFile = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
        }
        nameFile = file_name
        tmptype := strings.Split(nameFile, ".")
        fileType = tmptype[len(tmptype)-1]
        changed = true

        cursor_pos, show_pos, scroll, scroll_x = [2]int{1, 1}, [2]int{1, 1}, 0, 0
        resetBuffers()
    }
}

func keyPressSystem() {
    if err := Open(); err != nil {
        panic(err)
    }
    defer Close()

    for {
        char, key, err := GetKey()
        if err != nil {
            panic(err)
        }
        mu.Lock()

        globalKey = KeyState{Char: char, Key: key}

        // Every key drops the ghost text, typing and Backspace compute a new one.
        ghost := suggestion
        suggestion = ""

        // Exit with Ctrl+A.
        if globalKey.Key == KeyCtrlA {
            fmt.Printf("\x1b[0 q\x1b[?7h\x1b[?2004l\x1b[0;0m\x1b[2J\x1b[H")
            Close()
            L.Close()
            os.Exit(0)
        }

        if mode == normalMode {
            // Shift+arrows select, plain arrows move and drop the selection.
            if dir := arrowDirection(key, char, false); dir != "" {
                if isShiftMove(key) { startSelection() } else { clearSelection() }
                moveCursor(dir)
                mu.Unlock()
                continue
            }

            switch globalKey.Key {
            case KeyCtrlB, KeyCtrlC:
                mode = commandMode
            case KeyEsc:
                clearSelection()
            case KeyCtrlE:
                clearSelection()
                if cursor_pos[0] > len([]rune(loadedFile[cursor_pos[1]-1])) {
                    cursor_pos[0] = 1
                } else {
                    cursor_pos[0] = len([]rune(loadedFile[cursor_pos[1]-1])) + 1
                }
                sticky_column = cursor_pos[0]
            case KeyCtrlH: // Ctrl+Backspace / Ctrl+H: clear the line(s)
                cmdClearLines()
            case KeyTab:
                if hasSelection() {
                    cmdIndent() // Indent every selected line.
                } else {
                    insertText("    ")
                }
            case KeyShiftTab:
                cmdDedent()
            case KeyCtrlF, KeyCtrlTab: // Accept the autocompletion.
                if ghost != "" && suggestion_pos == cursor_pos {
                    insertText(ghost)
                }
            case KeyAltUp:
                moveLines(-1)
            case KeyAltDown:
                moveLines(1)
            case KeyEnter:
                cmdNewline()
            case KeyCtrlR:
                clearSelection()
                redo()
            case KeyCtrlO:
                openFile(loadedFile[cursor_pos[1]-1])
            case KeyCtrlU:
                clearSelection()
                undo()
            case KeyCtrlV:
                mode = visualMode
                startSelection()
            case KeyCtrlW:
                mode = wordMode
            case KeyCtrlY:
                copyCmd()
            case KeyCtrlX:
                cutCmd()
            case KeyCtrlP:
                pasteCmd()
            case KeyCtrlL:
                selectAll()
            case KeyPaste:
                insertText(pastedText)
            case KeyBackspace:
                cmdBackspace()
                updateSuggestion()
            default:
                if key == KeyRune {
                    if char == '\x1c' { // Ctrl+\ (byte 28)
                        cmdTrimIndent()
                    } else if char >= ' ' {
                        mark := len(undo_stack)
                        if hasSelection() { deleteSelection() } // typing replaces the selection
                        clearSelection()
                        before_cursor := cursor_pos
                        old_line := loadedFile[cursor_pos[1]-1]
                        insertAtLine(cursor_pos[1]-1, cursor_pos[0]-1, string(globalKey.Char))
                        cursor_pos[0] += 1
                        sticky_column = cursor_pos[0]
                        // Plugins react here (auto pairs...). Runs before the undo snapshot,
                        // so the typed char + whatever the plugin inserted is ONE undo step.
                        fireHook("char", lua.LString(string(globalKey.Char)))
                        saveEditForUndo(cursor_pos[1]-1, old_line, loadedFile[cursor_pos[1]-1], before_cursor)
                        squashUndoSince(mark)
                        markLineChanged(cursor_pos[1]-1)
                        updateSuggestion()
                    }
                }
            }
            updateScroll()
        } else if mode == commandMode {
            switch globalKey.Key {
            case KeyEnter:
                mode = normalMode
            case KeyBackspace:
                globalPrompt = "lines to delete? (fmt: startLine...endLine) leave blank to cancel>"
                mu.Unlock()
                x := ask()
                mu.Lock()
                if x != "" {
                    parts := strings.Split(x, "...")
                    if len(parts) == 2 {
                        n1, err1 := strconv.Atoi(parts[0])
                        n2, err2 := strconv.Atoi(parts[1])
                        if err1 == nil && err2 == nil {
                            if n2 > len(loadedFile) { n2 = len(loadedFile) }
                            if n1 < 1 { n1 = 1 }
                            if n1 <= n2 {
                                after := cursor_pos
                                if cursor_pos[1] > n2 {
                                    after = [2]int{1, cursor_pos[1] - (n2 - n1 + 1)}
                                } else if cursor_pos[1] >= n1 {
                                    after = [2]int{1, n1}
                                }
                                clearSelection()
                                replaceLines(n1-1, n2, nil, cursor_pos, after) // Now undoable.
                            }
                        } else {
                            globalPrompt = "Error converting arguments to integers."
                        }
                    }
                }
            default:
                if key == KeyRune {
                    switch globalKey.Char {
                    case 'h': moveCursor("left")
                    case 'l': moveCursor("right")
                    case 'j': moveCursor("down")
                    case 'k': moveCursor("up")
                    case 'R':
                        mu.Unlock()
                        globalPrompt = "Insert the string you want to replace>"
                        str1 := ask()
                        globalPrompt = "Insert the string you want to replace it with>"
                        str2 := ask()
                        mu.Lock()
                        if str1 != "" {
                            // Only inside the selected lines if there is a selection.
                            first, last := 0, len(loadedFile)-1
                            if hasSelection() { first, last = targetLineRange() }
                            newLines := make([]string, 0, last-first+1)
                            for i := first; i <= last; i++ {
                                newLines = append(newLines, strings.ReplaceAll(loadedFile[i], str1, str2))
                            }
                            replaceLines(first, last+1, newLines, cursor_pos, cursor_pos) // one undo step
                        }
                    case ':':
                        mu.Unlock()
                        globalPrompt = ":"
                        cmd := ask()
                        mu.Lock()
                        if cmd != "" {
                            if cmd == "guide" || cmd == "man" || cmd == "manual" {
                                mu.Unlock()
                                if yesNoQuestion("Are you sure you want to open the manual? This action will erase any non saved changes. (y/n)") {
                                    mu.Lock()
                                    cursor_pos, show_pos, scroll = [2]int{1, 1}, [2]int{1, 1}, 0
                                    nameFile = "manual.txt"

                                    loadedFile = strings.Split(`
        THE MANUAL OF EDITATOR
        ----------------------

(use arrows to move)

Modes:
- Normal mode  | {NRM}  -  The mode were you type in, if you come from vim/neovim think of this like insert mode.
- Command mode | {CMD}  -  The mode that has all the general shortcuts like 'w' for write and 'o' for open.
- Word mode    | {WRD}  -  The mode were you perform actions on the current word (the word under the cursor).
- Visual mode  | {VSL}  -  A mode were you perform actions on the current line and also do copy and paste actions.

(THESE SHORTCUTS ONLY WORK IN NORMAL MODE, TO EXIT A MODE PRESS ENTER OR ESC)
Command mode = Ctrl+b
Word mode    = Ctrl+w
Visual mode  = Ctrl+v


Selection:
Hold Shift with the arrows (or Home/End) to select text, in any mode. Visual mode
selects with the arrows or hjkl without holding Shift, and wasd move the selected block.
Line commands (Tab, Shift+Tab, Ctrl+Backspace, Ctrl+\, Alt+Up/Down, duplicate, replace)
work on every selected line, or on the current line if nothing is selected.
Every command, even on many lines, is undone with a single Ctrl+u.


Normal mode shortcuts:
- Ctrl+e                -  Puts the cursor on the end of the line, if the cursor is already at the end it will put it at the start instead.
- Ctrl+Backspace        -  Deletes the contents of the current line (or of every selected line).
- Ctrl+\                -  Remove any whitespaces before the text begins (current/selected lines).
- Tab / Shift+Tab       -  Indent / dedent. With a selection, indents every selected line.
- Alt+Up / Alt+Down     -  Move the current line (or the selected lines) up/down.
- Ctrl+y                -  Copy the selection (no selection: copy the whole line).
- Ctrl+x                -  Cut the selection (no selection: cut the whole line).
- Ctrl+p                -  Paste (replaces the selection). Whole lines are pasted below the cursor.
- Ctrl+l                -  Select all.
- Esc                   -  Drop the selection.
- Ctrl+u                -  Undo.
- Ctrl+r                -  Redo.
- Ctrl+f / Ctrl+Tab     -  Accept the autocompletion (the colored text after the cursor).
                           Needs highlighting on. Disable with set_autocomplete(false) in plugins.elua.
Typing, Backspace or Enter with a selection replace it. Pasting in the terminal
(Ctrl+Shift+v) is inserted as-is, without auto indenting, as one undo step.


Command mode shortcuts:
- w                     -  Write to the file.
- e                     -  Go to the end of the file.
- r                     -  Rename the current file.
- R                     -  Replace a string with another one in the whole file (or in the selected lines).
- f                     -  Find a string in the file (use the up and down arrows to go to the next finding and enter to stop).
- d                     -  Duplicate the current line (or the selected lines).
- H                     -  Toggle on/off syntax  highlighting.
- -                     -  Toggle 'toggle_mode_after' on/off, when on it automatically goes back to normal mode after doing a command in another mode.
- c                     -  Clear the entire file's contents.
- i                     -  Toggle on/off auto indenting.
- I                     -  Reinitialize the lua plugin system (not reccomended since it's pretty broken).
- :                     -  Open command prompt and output will replace the file content.
- Backspace             -  Delete a range of lines (Ex. 2...7 will delete from line 2 to line 7).


Visual mode (the selection starts where you entered it):
- Arrows / hjkl         -  Extend the selection.
- w / s                 -  Move the selected lines (the whole block) up / down.
- a / d                 -  Dedent / indent the selected lines.
- y or c                -  Copy the selection (no selection: the whole line).
- C                     -  Copy the selected lines as whole lines.
- x                     -  Cut.
- Backspace             -  Delete the selection (no selection: the whole line).
- D                     -  Delete the selected lines entirely.
- p                     -  Paste over the selection.
- > / Tab, < / Shift+Tab-  Indent / dedent the selected lines (stays in visual mode).
- u                     -  Toggle upper/lower case of the selection.
- W                     -  Select the word under the cursor.
- A                     -  Select all (Ctrl+l works too).


Word mode (acts on the selection if there is one):
- c                     -  Toggle upper/lower case on the current word.
- y                     -  Copy the current word.
- Backspace             -  Remove the current word


I hope you found this guide helpfull!
`, "\n")
                                    resetBuffers()
                                } else {
                                    mu.Lock()
                                }
                            } else {
                                var err error
                                var out []byte
                                parts := strings.Split(cmd, " ")
                                if len(parts) == 1 {
                                    out, err = exec.Command(cmd).Output()
                                } else {
                                    out, err = exec.Command(parts[0], parts[1:]...).Output()
                                }
                                if err != nil {
                                    globalPrompt = "Error."
                                    break
                                }
                                clearSelection()
                                replaceLines(0, len(loadedFile), strings.Split(string(out), "\n"), cursor_pos, [2]int{1, 1}) // Undoable.
                                show_pos, scroll = [2]int{1, 1}, 0
                            }
                        }
                    case '-':
                        toggle_mode_after = !toggle_mode_after
                    case 'f':
                        mu.Unlock()
                        globalPrompt = "string to match>"
                        globalAsk = ask()
                        matches := [][2]int{}

                        for i := 0; i < len(loadedFile); i++ {
                            l := findAll(loadedFile[i], globalAsk)
                            for k := 0; k < len(l); k++ {
                                matches = append(matches, [2]int{l[k] + 1, i + 1})
                            }
                        }

                        if len(matches) > 0 {
                            matches_count := 0
                            for {
                                mu.Lock()
                                cursor_pos = matches[matches_count]
                                scroll = cursor_pos[1] - (returnTermSize()[1] - 2)
                                if scroll < 0 { scroll = 0 }
                                show_pos = [2]int{cursor_pos[0], cursor_pos[1] - scroll}
                                mu.Unlock()

                                char, kKey, err := GetKey()
                                if err != nil { panic(err) }
                                if kKey == KeyEnter {
                                    break
                                } else if kKey == KeyUp || char == 'b' {
                                    if matches_count > 0 { matches_count-- }
                                } else if kKey == KeyDown || char == 'n' {
                                    if matches_count < len(matches)-1 { matches_count++ }
                                }
                            }
                        }
                        globalPrompt = ""
                        globalAsk = ""
                        mu.Lock()
                    case 'i':
                        auto_indenting = !auto_indenting
                    case 'w':
                        mu.Unlock()
                        globalPrompt = fmt.Sprintf("Do you want to write this text to '%v'? (y/anything else)", nameFile)
                        char, _, err := GetKey()
                        if err != nil { panic(err) }
                        if char == 'y' {
                            os.WriteFile(nameFile, []byte(strings.Join(loadedFile, "\n")), 0644)
                        }
                        globalPrompt = ""
                        mu.Lock()
                    case 'r':
                        mu.Unlock()
                        globalPrompt = "name>"
                        globalAsk = ask()
                        mu.Lock()
                        if len(globalAsk) != 0 {
                            nameFile = globalAsk
                            tmptype := strings.Split(nameFile, ".")
                            fileType = tmptype[len(tmptype)-1]
                            changed = true
                        }
                        globalAsk = ""
                        globalPrompt = ""
                    case 'o':
                        mu.Unlock()
                        globalPrompt = "file>"
                        globalAsk = ask()
                        mu.Lock()
                        if len(globalAsk) != 0 {
                            if globalAsk == "**conf" {
                                nameFile = homedir + "/.config/editator/plugins.elua"
                            } else {
                                nameFile = globalAsk
                            }
                            data, err := os.ReadFile(nameFile)
                            if err != nil {
                                loadedFile = []string{""}
                            } else {
                                loadedFile = strings.Split(string(data), "\n")
                            }
                            tmptype := strings.Split(nameFile, ".")
                            fileType = tmptype[len(tmptype)-1]
                            changed = true
                            cursor_pos, show_pos, scroll, scroll_x = [2]int{1, 1}, [2]int{1, 1}, 0, 0
                            resetBuffers()
                        }
                        globalAsk = ""
                        globalPrompt = ""
                    case 'c':
                        mu.Unlock()
                        globalPrompt = "Are you sure you want to clear the contents of this file? (y/n)"
                        for {
                            char, _, err := GetKey()
                            if err != nil { panic(err) }
                            if char == 'y' {
                                mu.Lock()
                                clearSelection()
                                replaceLines(0, len(loadedFile), nil, cursor_pos, [2]int{1, 1}) // undoable
                                show_pos, scroll, scroll_x = [2]int{1, 1}, 0, 0
                                break
                            } else if char == 'n' {
                                mu.Lock()
                                break
                            }
                        }
                        globalPrompt = ""
                    case 'e':
                        cursor_pos[1] = len(loadedFile)
                        cursor_pos[0] = len([]rune(loadedFile[cursor_pos[1]-1])) + 1
                        termHeight := returnTermSize()[1] - 2
                        scroll = cursor_pos[1] - termHeight
                        if scroll < 0 { scroll = 0 }
                        scroll_x = 0
                        show_pos = [2]int{cursor_pos[0], cursor_pos[1] - scroll}
                    case 'g':
                        mu.Unlock()
                        globalPrompt = "Line>"
                        globalAsk = ask()
                        mu.Lock()
                        n, err := strconv.Atoi(globalAsk)
                        if err == nil && 0 < n && n <= len(loadedFile) {
                            cursor_pos[1] = n
                            cursor_pos[0] = len([]rune(loadedFile[cursor_pos[1]-1])) + 1
                            termHeight := returnTermSize()[1] - 2
                            scroll = cursor_pos[1] - termHeight
                            if scroll < 0 { scroll = 0 }
                            scroll_x = 0
                            show_pos = [2]int{cursor_pos[0], cursor_pos[1] - scroll}
                        }
                        globalAsk = ""
                        globalPrompt = ""
                    case 'd':
                        duplicateLines()
                    case 'I':
                        initPlugins()
                    case 'H':
                        highlighting = !highlighting
                    case 't':
                        char, _, err := GetKey()
                        if err != nil { panic(err) }
                        idx := strings.Index(loadedFile[cursor_pos[1]-1], string(char))
                        if idx != -1 {
                            cursor_pos[0] = idx + 1
                            sticky_column = cursor_pos[0]
                        }
                    }
                }
            }
            if toggle_mode_after { mode = normalMode }
        } else if mode == wordMode {
            // Acts on the selection if there is one, otherwise on the word under the cursor.
            switch {
            case key == KeyEnter || key == KeyEsc:
                mode = normalMode
            case key == KeyBackspace:
                cmdDeleteWord()
            case key == KeyRune && char == 'c':
                cmdToggleCase()
            case key == KeyRune && char == 'y':
                if !hasSelection() {
                    ws, we := wordBounds()
                    sel_active, sel_anchor = true, [2]int{ws, cursor_pos[1]}
                    cursor_pos[0] = we
                }
                copyCmd()
                clearSelection()
            }
            if toggle_mode_after { mode = normalMode }
            updateScroll()
        } else if mode == visualMode {
            startSelection()
            exitVisual := func() { mode = normalMode; clearSelection() }

            if dir := arrowDirection(key, char, true); dir != "" {
                moveCursor(dir) // arrows and hjkl extend the selection
            } else {
                switch key {
                case KeyEnter, KeyEsc:
                    exitVisual()
                case KeyTab:
                    cmdIndent()
                case KeyShiftTab:
                    cmdDedent()
                case KeyAltUp:
                    moveLines(-1)
                case KeyAltDown:
                    moveLines(1)
                case KeyBackspace, KeyCtrlH:
                    if hasSelection() { deleteSelection() } else { deleteTargetLines() }
                case KeyCtrlY:
                    copyCmd()
                case KeyCtrlX:
                    cutCmd()
                case KeyCtrlP:
                    pasteCmd()
                case KeyCtrlU:
                    exitVisual(); undo()
                case KeyCtrlR:
                    exitVisual(); redo()
                case KeyRune:
                    switch char {
                    case 'y', 'c': copyCmd()
                    case 'C':      copyLinesCmd()
                    case 'x':      cutCmd()
                    case 'D':      deleteTargetLines()
                    case 'p':      pasteCmd()
                    case '>':      cmdIndent()
                    case '<':      cmdDedent()
                    // WASD move the selected block: w and s is up and down, a and d is dedent and indent.
                    case 'w':      moveLines(-1)
                    case 's':      moveLines(1)
                    case 'a':      cmdDedent()
                    case 'd':      cmdIndent()
                    case 'u':      cmdToggleCase()
                    case 'A':      selectAll()
                    case 'W':      // Select the word under the cursor.
                        ws, we := wordBounds()
                        sel_anchor = [2]int{ws, cursor_pos[1]}
                        cursor_pos[0] = we
                    case '\x1c':   cmdTrimIndent()
                    }
                }
            }
            updateScroll()
        }
        mu.Unlock()
    }
}

func returnTermSize() [2]int {
    width, height, err := term.GetSize(0)
    if err != nil { panic(err) }
    return [2]int{width, height} // Im not returning like width, height but instead in a array because yes.
}

func showFile() {
    for {
        cursorVisible(false)
        width, height, err := term.GetSize(0)
        if err != nil {
            panic(err)
        }

        for i := 0; i < height; i++ {
            printAt(0, i+1, fmt.Sprintf("%v%v", bg_color, strings.Repeat(" ", width)))
        }
        var k string
        visibleWidth := width - 7

        mu.Lock()
        end := height - 2 + scroll
        if end > len(loadedFile) {
            end = len(loadedFile)
        }
        start := scroll
        if start > end { start = end }

        selOn := hasSelection()
        var selS, selE [2]int
        if selOn { selS, selE = selectionBounds() }

        for i := 0; i < end-start; i++ {
            targetLineIdx := i + start
            useHighlight := highlighting && highlightedFile != nil && targetLineIdx < len(highlightedFile) && highlightedFile[targetLineIdx] != ""

            src := loadedFile[targetLineIdx]
            if useHighlight { src = highlightedFile[targetLineIdx] }
            // Ghost text of the autocompletion, only drawn, never part of the file.
            if suggestion != "" && highlighting && mode == normalMode && suggestion_pos == cursor_pos && targetLineIdx == cursor_pos[1]-1 {
                src = overlaySuggestion(src, cursor_pos[0]-1, suggestion)
            }
            if selOn {
                if from, to, ok := selectionOnLine(targetLineIdx, selS, selE); ok {
                    src = overlaySelection(src, from, to)
                }
            }
            k = fg_color + hscrollAnsi(src, scroll_x, visibleWidth)

            if i == show_pos[1]-1 {
                if useHighlight && len(strings.TrimLeft(loadedFile[targetLineIdx], " ")) == 0 {
                    k = strings.ReplaceAll(k, " ", "\x1b[38;5;8m•")
                }
                printAt(0, i+1, fmt.Sprintf("%v%v%v%v \x1b[0m%v %v", cursor_line_count_bg, cursor_line_count_fg, strings.Repeat(" ", 5-len(strconv.Itoa(i+1+scroll))), i+1+scroll, bg_color, k))
            } else {
                printAt(0, i+1, fmt.Sprintf("\x1b[0;0m%v%v%v%v \x1b[0m%v %v", line_count_bg, line_count_fg, strings.Repeat(" ", 5-len(strconv.Itoa(i+1+scroll))), i+1+scroll, bg_color, k))
            }
        }

        // OSC 52 clipboard writes queued by copy, sent with this frame.
        if pendingTermOut != "" {
            screenBuffer.WriteString(pendingTermOut)
            pendingTermOut = ""
        }

        printAt(0, height-1, (fmt.Sprintf("%v%v%v%v", "\x1b[0;0m", bottom_bar_bg, strings.Repeat(" ", width), bottom_bar_fg)))
        printAt(2, height-1, "Editator v0.5")
        printAt(17, height-1, fmt.Sprintf("%v:%v", cursor_pos[1], cursor_pos[0]))
        printAt(34, height-1, fmt.Sprintf("char=%q key=%v", globalKey.Char, globalKey.Key))
        printAt(66, height-1, nameFile)
        if mode == normalMode {
            printAt(56, height-1, "\x1b[1;34m{NRM}")
        } else if mode == commandMode {
            printAt(56, height-1, "\x1b[1;33m{CMD}")
        } else if mode == visualMode {
            printAt(56, height-1, "\x1b[1;32m{VSL}")
        } else if mode == wordMode {
            printAt(56, height-1, "\x1b[1;35m{WRD}")
        }
        printAt(0, height, (fmt.Sprintf("%v%v", "\x1b[48;2;54;54;54m", strings.Repeat(" ", width))))

        printAt(0, height, globalPrompt)

        if globalAsk != "" {
            printAt(len(globalPrompt)+1, height, fmt.Sprintf("%v|", globalAsk))
        } else {
            printAt(len(globalPrompt)+1, height, globalAsk)
        }

        printAt(show_pos[0]-scroll_x+7, show_pos[1], "\x1b[0;0m")

        cursorVisible(true)
        mu.Unlock()

        flushBuffer()
        time.Sleep(16 * time.Millisecond)
    }
}

func main() {
    printAt(0,0,"\x1b[2J\x1b[?7l\x1b[?2004h") // Clear the screen and stuff (?2004h turns on bracketed paste).
    fmt.Printf(cursor_type)
    mode = 0
    cursor_pos = [2]int{1,1}
    show_pos   = [2]int{1,1}
    if len(os.Args) > 2 { fmt.Printf("\x1b[1;31mToo many arguements, can only accept one file.\x1b[0;0m\n") ; os.Exit(-1) }
    if len(os.Args) == 2 { nameFile = os.Args[1] } else { nameFile = "test.txt" }
    tmptype := strings.Split(nameFile,".")
    fileType = tmptype[len(tmptype)-1]
    data, err := os.ReadFile(nameFile)
    if err != nil {
        loadedFile = []string{""}
    } else {
        loadedFile = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
    }

    initPlugins()

    go keyPressSystem()
    go syntaxHighlighter()
    go showFile()

    // Block main so the program doesn't exit immediately.
    select {}
}
