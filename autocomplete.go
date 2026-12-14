package main

// Ctrl+F
//
// The words come from the language table in syntax/<filetype>.lua, plus whatever
// plugins add with add_completions().
//
// plugins.elua:
// set_autocomplete(false)                      <- turn it off (default on)
// set_color("autocomplete", {90, 200, 90})     <- change the text color
// add_completions("go", {"Println", "Sprintf"})
//
// Everything here runs with mu held (or at init).

import (
    "regexp"
    "sort"
    "strings"
    "unicode"

    lua "github.com/yuin/gopher-lua"
)

const completionMinPrefix = 2 // Letters to type before something is suggested.

var autocomplete_enabled bool   = true
var autocomplete_color   string = "\x1b[38;2;106;190;106m"

var suggestion     string
var suggestion_pos [2]int

var completionCache = map[string][]string{} // filetype -> words from the syntax file
var extraWords      = map[string][]string{} // filetype -> words from add_completions

var completionWordRe = regexp.MustCompile(`^[#@]?([\p{L}_][\p{L}\p{N}_]*)$`) // Js discovered regex's potential :/

func isIdentRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

func collectWords(t *lua.LTable, out map[string]bool, seen map[*lua.LTable]bool) {
    if seen[t] { return }
    seen[t] = true

    add := func(v lua.LValue) {
        if s, ok := v.(lua.LString); ok {
            if m := completionWordRe.FindStringSubmatch(string(s)); m != nil {
                out[m[1]] = true
            }
        }
    }

    t.ForEach(func(k, v lua.LValue) {
// Skip settings about comments, strings and colors, they aren't words to type.
        if name, ok := k.(lua.LString); ok {
            n := strings.ToLower(string(name))
            if strings.Contains(n, "comment") || strings.Contains(n, "color") || n == "string" || n == "strings" {
                return
            }
        }
        switch val := v.(type) {
        case *lua.LTable:
            collectWords(val, out, seen)
        case lua.LString:
            add(val)
        case lua.LBool:
            add(k)
        }
    })
}

func completionWords(filetype string) []string {
    words, ok := completionCache[filetype]
    if !ok {
        set := map[string]bool{}
        if lang := loadLang(filetype); lang != nil { // loadLang locks luaMu itself.
        luaMu.Lock()
        collectWords(lang, set, map[*lua.LTable]bool{})
        luaMu.Unlock()
        }
        words = []string{}
        for w := range set { words = append(words, w) }
        sort.Strings(words)
        completionCache[filetype] = words
    }
    return append(append([]string{}, words...), extraWords[filetype]...)
}

// Returns what's missing from prefix to make the shortest matching word.
func bestCompletion(prefix string, words []string) string {
    best := ""
    for _, w := range words {
        if w == prefix { return "" }
        if strings.HasPrefix(w, prefix) && (best == "" || len(w) < len(best) || (len(w) == len(best) && w < best)) {
            best = w
        }
    }
    if best == "" { return "" }
    return best[len(prefix):]
}

// Called after typing or deleting a character.
func updateSuggestion() {
    suggestion = ""
    if !autocomplete_enabled || !highlighting || hasSelection() { return }

    line := []rune(loadedFile[cursor_pos[1]-1])
    col := cursor_pos[0] - 1
    if col > len(line) || (col < len(line) && isIdentRune(line[col])) { return } // Middle of a word.

    start := col
    for start > 0 && isIdentRune(line[start-1]) { start-- }
    if col-start < completionMinPrefix || unicode.IsDigit(line[start]) { return }

    suggestion = bestCompletion(string(line[start:col]), completionWords(fileType))
    suggestion_pos = cursor_pos
}

// inserts ghost before visible rune 'col' of a (maybe ANSI colored) line
// then restores the colors that were active at that point.
func overlaySuggestion(s string, col int, ghost string) string {
    runes := []rune(s)
    var out, active strings.Builder
    paint := func() {
        out.WriteString(autocomplete_color + ghost + bg_color + fg_color + active.String())
    }
    vis := 0
    done := false
    for i := 0; i < len(runes); i++ {
        if runes[i] == '\x1b' {
            j := i + 1
            if j < len(runes) && runes[j] == '[' {
                j++
                for j < len(runes) && !(runes[j] >= '@' && runes[j] <= '~') { j++ }
                if j < len(runes) { j++ }
            }
            seq := string(runes[i:j])
            out.WriteString(seq)
            active.WriteString(seq)
            i = j - 1
            continue
        }
        if !done && vis == col {
            paint()
            done = true
        }
        out.WriteRune(runes[i])
        vis++
    }
    if !done { paint() }
    return out.String()
}

// set_autocomplete(true/false)
func setAutocompleteLua(L *lua.LState) int {
    autocomplete_enabled = L.CheckBool(1)
    return 0
}

// add_completions(filetype, {words...})
func addCompletionsLua(L *lua.LState) int {
    filetype := L.CheckString(1)
    L.CheckTable(2).ForEach(func(_, v lua.LValue) {
        if s, ok := v.(lua.LString); ok {
            extraWords[filetype] = append(extraWords[filetype], string(s))
        }
    })
    return 0
}
