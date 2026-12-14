package main

// Plugin system.
//
// Plugins (plugins.elua) run ONCE at startup. They register callbacks with
// on("event", function(...) ... end) and Go calls those callbacks synchronously
// from the key-handling goroutine through fireHook().
//
// Locking rules (this is what keeps it deadlock free):
//   - Lock order is always: mu, then luaMu. Never the other way around.
//   - fireHook() is always called with mu already held (it runs inside keyPressSystem).
//   - Lua API functions (get_current_line, set_line, insert_at_cursor...) are only
//     reachable from inside a hook (or from plugins.elua at init), so they must NOT
//     take mu or luaMu themselves: the caller already owns the state.
//   - Hooks must never call markLineChanged directly (it re-locks luaMu through
//     colorupLine). set_line only records the line, fireHook flushes it AFTER luaMu
//     is released.

import (
    "fmt"
    "os"
    "sync"

    "github.com/yuin/gopher-lua"
)

var L *lua.LState

var luaMu sync.Mutex

var homedir string

// hooks maps an event name to the Lua callbacks registered for it.
var hooks = map[string][]*lua.LFunction{}

// Lines modified by plugins through set_line, re-highlighted once the hooks are done.
var pluginDirty []int

func registerHook(L *lua.LState) int {
    name := L.CheckString(1)
    fn := L.CheckFunction(2)
    hooks[name] = append(hooks[name], fn)
    return 0
}

// fireHook calls every callback registered for `name`.
// Caller must hold mu. Returns true if any callback returned true
// (convention: "I handled this, skip the default action").
func fireHook(name string, args ...lua.LValue) bool {
    fns := hooks[name]
    if len(fns) == 0 {
        return false
    }

    consumed := false
    func() {
        luaMu.Lock()
        defer luaMu.Unlock()
        for _, fn := range fns {
            err := L.CallByParam(lua.P{Fn: fn, NRet: 1, Protect: true}, args...)
            if err != nil {
                globalPrompt = "plugin error: " + err.Error()
                continue
            }
            if L.Get(-1) == lua.LTrue {
                consumed = true
            }
            L.Pop(1)
        }
    }() // luaMu released here

    for _, idx := range pluginDirty {
        markLineChanged(idx)
    }
    pluginDirty = pluginDirty[:0]

    return consumed
}

func getCursorPos(L *lua.LState) int {
    L.Push(lua.LNumber(cursor_pos[0]))
    L.Push(lua.LNumber(cursor_pos[1]))
    return 2
}

func setColor(L *lua.LState) int {
    name := L.ToString(1)
    rgb  := L.CheckTable(2)

    num1 := rgb.RawGetInt(1)
    num2 := rgb.RawGetInt(2)
    num3 := rgb.RawGetInt(3)

    theString := fmt.Sprintf("\x1b[38;2;%v;%v;%vm", num1, num2, num3)

    switch name {
    case "keyword":
        L.SetGlobal("keywordsColor", lua.LString(theString))
    case "type":
        L.SetGlobal("typesColor", lua.LString(theString))
    case "built_in_function":
        L.SetGlobal("builtInFunctionsColor", lua.LString(theString))
    case "reset_color":
        resetColor := fmt.Sprintf("\x1b[48;2;%v;%v;%vm", num1, num2, num3)
        bg_color = resetColor
        L.SetGlobal("resetColor", lua.LString(resetColor))
    case "loop_and_if":
        L.SetGlobal("loopsAndIfsColor", lua.LString(theString))
    case "special_keyword":
        L.SetGlobal("specialKeywordsColor", lua.LString(theString))
    case "string":
        L.SetGlobal("stringsColor", lua.LString(theString))
    case "comment":
        L.SetGlobal("commentsColor", lua.LString(theString))
    case "default_color":
        fg_color = theString
        L.SetGlobal("defaultColor", lua.LString(theString))
    case "line_count_fg":
        line_count_fg = theString
    case "line_count_bg":
        line_count_bg = fmt.Sprintf("\x1b[48;2;%v;%v;%vm", num1, num2, num3)
    case "cursor_line_count_fg":
        cursor_line_count_fg = theString
    case "cursor_line_count_bg":
        cursor_line_count_bg = fmt.Sprintf("\x1b[48;2;%v;%v;%vm", num1, num2, num3)
    case "bottom_bar_bg":
        bottom_bar_bg = fmt.Sprintf("\x1b[48;2;%v;%v;%vm", num1, num2, num3)
    case "autocomplete":
        autocomplete_color = theString
    case "selection_bg":
        sel_bg = fmt.Sprintf("\x1b[48;2;%v;%v;%vm", num1, num2, num3)
    case "bottom_bar_fg":
        bottom_bar_fg = fmt.Sprintf("\x1b[38;2;%v;%v;%vm", num1, num2, num3)
    default:
        // Was fmt.Printf("No"), which scribbled over the screen.
        globalPrompt = "set_color: unknown color name '" + name + "'"
    }

    return 0
}

// API available to plugins (only called while mu and luaMu are held).

func getCurrentLine(L *lua.LState) int {
    L.Push(lua.LString(loadedFile[cursor_pos[1]-1]))
    return 1
}

func setLine(L *lua.LState) int {
    line_num := L.ToInt(1)
    str      := L.ToString(2)
    if 0 < line_num && line_num <= len(loadedFile) {
        loadedFile[line_num-1] = str
        pluginDirty = append(pluginDirty, line_num-1) // re-highlighted by fireHook
    }
    return 0
}

// Inserts text at the cursor WITHOUT moving the cursor (rune safe).
func insertAtCursor(L *lua.LState) int {
    insertAtLine(cursor_pos[1]-1, cursor_pos[0]-1, L.CheckString(1))
    return 0
}

func getAttribute(L *lua.LState) int {
    str := L.ToString(1)

    switch str {
    case "file_name":
        L.Push(lua.LString(nameFile))
    case "last_char":
        if globalKey.Char == 0 {
            L.Push(lua.LString(""))
        } else {
            L.Push(lua.LString(string(globalKey.Char)))
        }
    case "last_key":
        L.Push(lua.LNumber(globalKey.Key))
    default:
        L.Push(lua.LNil)
    }

    return 1
}

func setAttribute(L *lua.LState) int {
    str1 := L.ToString(1)
    str2 := L.ToString(2)

    switch str1 {
    case "file_name":
        nameFile = str2
    case "cursor_type":
        if str2 == "block" {
            fmt.Printf("\x1b[2 q")
        } else if str2 == "blinking_block" {
            fmt.Printf("\x1b[1 q")
        } else if str2 == "vertical_line" {
            fmt.Printf("\x1b[6 q")
        } else if str2 == "blinking_vertical_line" {
            fmt.Printf("\x1b[5 q")
        } else if str2 == "horizontal_line" {
            fmt.Printf("\x1b[4 q")
        } else if str2 == "blinking_horizontal_line" {
            fmt.Printf("\x1b[3 q")
        }
    }

    return 0
}

// get_selection() -> selected text, or nil when nothing is selected.
func getSelection(L *lua.LState) int {
    if !hasSelection() {
        L.Push(lua.LNil)
        return 1
    }
    s, e := selectionBounds()
    L.Push(lua.LString(textBetween(s, e)))
    return 1
}

// get_clipboard() -> clipboard text (desktop clipboard if available).
func getClipboard(L *lua.LState) int {
    text, _ := clipboardContents()
    L.Push(lua.LString(text))
    return 1
}

// set_clipboard(text)
func setClipboardLua(L *lua.LState) int {
    setClipboard(L.CheckString(1), false)
    return 0
}

func appendLineAt(L *lua.LState) int {
    index := L.ToInt(1)
    if index < 0 { index = 0 }
    if index > len(loadedFile) { index = len(loadedFile) }
    insertLine(index)
    markChanged()
    return 0
}

// initPlugins (re)creates the Lua state and runs colorup.lua + plugins.elua once.
// Safe to call with mu held (command 'I') or with nothing held (startup).
func initPlugins() {
    luaMu.Lock()
    defer luaMu.Unlock()

    if L != nil {
        L.Close()
    }
    L = lua.NewState()
    hooks = map[string][]*lua.LFunction{}      // old callbacks belong to the old state
    langCache = map[string]*lua.LTable{}       // same for cached syntax tables
    pluginDirty = pluginDirty[:0]
    completionCache = map[string][]string{}
    extraWords = map[string][]string{}
    autocomplete_enabled = true                // plugins.elua can turn it off again
    suggestion = ""

    var err error
    homedir, err = os.UserHomeDir()
    if err != nil { globalPrompt = "Error finding the home directory" ; return }

    if err := L.DoFile(homedir + "/.config/editator/colorup.lua"); err != nil {
        //panic(err)
    }

    L.SetGlobal("get_cursor_pos",    L.NewFunction(getCursorPos))
    L.SetGlobal("set_color",         L.NewFunction(setColor))
    L.SetGlobal("set_line",          L.NewFunction(setLine))
    L.SetGlobal("get_current_line",  L.NewFunction(getCurrentLine))
    L.SetGlobal("get_attribute",     L.NewFunction(getAttribute))
    L.SetGlobal("set_attribute",     L.NewFunction(setAttribute))
    L.SetGlobal("append_line_at",    L.NewFunction(appendLineAt))
    L.SetGlobal("insert_at_cursor",  L.NewFunction(insertAtCursor))
    L.SetGlobal("get_selection",     L.NewFunction(getSelection))
    L.SetGlobal("get_clipboard",     L.NewFunction(getClipboard))
    L.SetGlobal("set_clipboard",     L.NewFunction(setClipboardLua))
    L.SetGlobal("on",                L.NewFunction(registerHook))
    L.SetGlobal("set_autocomplete",  L.NewFunction(setAutocompleteLua))
    L.SetGlobal("add_completions",   L.NewFunction(addCompletionsLua))

    // plugins.elua runs synchronously and only registers hooks / sets colors, then returns.
    if _, err := os.Stat(homedir + "/.config/editator/plugins.elua"); err == nil {
        if err := L.DoFile(homedir + "/.config/editator/plugins.elua"); err != nil {
            globalPrompt = "plugin error: " + err.Error()
        }
    }
}
