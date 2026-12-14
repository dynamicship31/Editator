package main

// Selection and clipboard.
//
// The selection goes from sel_anchor to cursor_pos (charwise, the cursor end is
// exclusive, like in most GUI editors). It's started by Shift+arrows in normal
// mode or by entering visual mode (Ctrl+V), and any plain cursor move or edit
// clears it.
//
// Copy writes to three places so paste works everywhere:
//   1. an internal register (remembers whether it was a whole-line copy),
//   2. the terminal clipboard through OSC 52 (works over SSH and in most modern
//      terminals: kitty, alacritty, wezterm, foot, iTerm2, tmux with set-clipboard on),
//   3. the desktop clipboard via wl-copy / xclip / xsel / pbcopy, when available.
// Paste reads the desktop clipboard first, so text copied in another app comes in;
// if it's the same text we copied, the internal register is used so a whole-line
// copy is still pasted as lines.

import (
    "context"
    "encoding/base64"
    "fmt"
    "os"
    "os/exec"
    "strings"
    "time"
)

var sel_active bool
var sel_anchor [2]int
var sel_bg string = "\x1b[48;2;38;79;120m" // Changeable from plugins: set_color("selection_bg", {r,g,b})

type Clipboard struct {
    text     string
    linewise bool // copied as whole lines: pasted below the current line
}

var clipboard Clipboard

// Escape sequences for the terminal (OSC 52) that showFile writes out together
// with the next frame, so they never interleave with a half written screen.
var pendingTermOut string

func startSelection() {
    if !sel_active {
        sel_active = true
        sel_anchor = cursor_pos
    }
}

func clearSelection() { sel_active = false }

func hasSelection() bool { return sel_active && clampPos(sel_anchor) != clampPos(cursor_pos) }

// selectionBounds returns the selection ordered: start (inclusive), end (exclusive).
func selectionBounds() ([2]int, [2]int) {
    a, c := clampPos(sel_anchor), clampPos(cursor_pos)
    if posLess(c, a) { return c, a }
    return a, c
}

func selectAll() {
    sel_active = true
    sel_anchor = [2]int{1, 1}
    cursor_pos[1] = len(loadedFile)
    cursor_pos[0] = runeLen(loadedFile[len(loadedFile)-1]) + 1
    sticky_column = cursor_pos[0]
}

func deleteSelection() {
    if hasSelection() {
        s, e := selectionBounds()
        replaceRange(s, e, "")
    }
    clearSelection()
}

// selectionOnLine returns which visible runes of line idx (0 based) are selected:
// [from, to), with to == -1 meaning "to the end, newline included". ok is false
// when nothing on the line is selected.
func selectionOnLine(idx int, s, e [2]int) (from int, to int, ok bool) {
    l := idx + 1
    if l < s[1] || l > e[1] { return 0, 0, false }
    from, to = 0, -1
    if l == s[1] { from = s[0] - 1 }
    if l == e[1] { to = e[0] - 1 }
    if to >= 0 && to <= from { return 0, 0, false }
    return from, to, true
}

// overlaySelection paints visible runes [from, to) of a (maybe ANSI colored) line
// with the selection background. Syntax colors are kept; the background is
// reapplied after every escape sequence so a reset inside the line can't cancel it.
// to == -1 selects to the end of the line plus one extra cell for the newline.
func overlaySelection(s string, from, to int) string {
    runes := []rune(s)
    var out strings.Builder
    vis := 0
    inSel := false
    for i := 0; i < len(runes); i++ {
        if runes[i] == '\x1b' {
            j := i + 1
            if j < len(runes) && runes[j] == '[' {
                j++
                for j < len(runes) && !(runes[j] >= '@' && runes[j] <= '~') { j++ }
                if j < len(runes) { j++ }
            }
            out.WriteString(string(runes[i:j]))
            if inSel { out.WriteString(sel_bg) }
            i = j - 1
            continue
        }
        if !inSel && vis >= from && (to < 0 || vis < to) {
            out.WriteString(sel_bg)
            inSel = true
        } else if inSel && to >= 0 && vis >= to {
            out.WriteString(bg_color)
            inSel = false
        }
        out.WriteRune(runes[i])
        vis++
    }
    if to < 0 {
        if !inSel { out.WriteString(sel_bg) }
        out.WriteString(" ")
        inSel = true
    }
    if inSel { out.WriteString(bg_color) }
    return out.String()
}

// -------------------------------------------------------------------------
// Cut copy and paste commands
// -------------------------------------------------------------------------

func setClipboard(text string, linewise bool) {
    clipboard = Clipboard{text: text, linewise: linewise}
    if linewise { text += "\n" }
    systemCopy(text)
}

// copyCmd copies the selection, or the current line (as a whole line) if nothing is selected.
func copyCmd() {
    if hasSelection() {
        s, e := selectionBounds()
        setClipboard(textBetween(s, e), false)
        globalPrompt = fmt.Sprintf("Copied %d line(s).", e[1]-s[1]+1)
    } else {
        setClipboard(loadedFile[cursor_pos[1]-1], true)
        globalPrompt = "Copied line."
    }
}

// copyLinesCmd copies every selected line whole (or the current line).
func copyLinesCmd() {
    first, last := targetLineRange()
    setClipboard(strings.Join(loadedFile[first:last+1], "\n"), true)
    globalPrompt = fmt.Sprintf("Copied %d line(s).", last-first+1)
}

// cutCmd is copy + delete: the selection, or the whole current line.
func cutCmd() {
    if hasSelection() {
        copyCmd()
        deleteSelection()
    } else {
        copyLinesCmd()
        deleteTargetLines()
    }
}

// pasteCmd pastes the clipboard. Replaces the selection if there is one.
// A whole-line copy is pasted below the current line. One undo step.
func pasteCmd() {
    text, linewise := clipboardContents()
    if text == "" && !linewise { return }

    mark := len(undo_stack)
    if hasSelection() {
        deleteSelection()
        linewise = false
    }
    clearSelection()

    if linewise {
        lines := strings.Split(text, "\n")
        at := cursor_pos[1] // index right after the current line
        indent := len(lines[0]) - len(strings.TrimLeft(lines[0], " "))
        replaceLines(at, at, lines, cursor_pos, [2]int{indent + 1, at + 1})
    } else {
        replaceRange(cursor_pos, cursor_pos, text)
    }
    squashUndoSince(mark)
}

func clipboardContents() (string, bool) {
    if sys, ok := systemPaste(); ok {
        sys = strings.ReplaceAll(sys, "\r\n", "\n")
        if sys != "" && sys != clipboard.text && sys != clipboard.text+"\n" {
            return sys, false // something copied in another program
        }
    }
    return clipboard.text, clipboard.linewise
}

// ------------------------------------------------
// System clipboard
// ------------------------------------------------

func haveCmd(name string) bool {
    _, err := exec.LookPath(name)
    return err == nil
}

// clipboardTool picks the command for the desktop clipboard, "" if there's none.
func clipboardTool(copy bool) (string, []string) {
    switch {
    case os.Getenv("WAYLAND_DISPLAY") != "" && haveCmd("wl-copy"):
        if copy { return "wl-copy", nil }
        return "wl-paste", []string{"-n"}
    case os.Getenv("DISPLAY") != "" && haveCmd("xclip"):
        if copy { return "xclip", []string{"-selection", "clipboard", "-i"} }
        return "xclip", []string{"-selection", "clipboard", "-o"}
    case os.Getenv("DISPLAY") != "" && haveCmd("xsel"):
        if copy { return "xsel", []string{"-b", "-i"} }
        return "xsel", []string{"-b", "-o"}
    case haveCmd("pbcopy"):
        if copy { return "pbcopy", nil }
        return "pbpaste", nil
    }
    return "", nil
}

func systemCopy(text string) {
    pendingTermOut += "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07"

    name, args := clipboardTool(true)
    if name == "" { return }
    go func() { // don't hold mu while the clipboard tool starts
        ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
        defer cancel()
        cmd := exec.CommandContext(ctx, name, args...)
        cmd.Stdin = strings.NewReader(text)
        cmd.Run()
    }()
}

func systemPaste() (string, bool) {
    name, args := clipboardTool(false)
    if name == "" { return "", false }
    ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
    defer cancel()
    out, err := exec.CommandContext(ctx, name, args...).Output()
    if err != nil { return "", false }
    return string(out), true
}
