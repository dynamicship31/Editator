/*
    COLORUP v1
    ----------


> What is colorup??? <

Colorup is a syntax highlighting system designed to occupy a small amount of space compared to
more advanced systems like treesitter at the cost of highlighting less.

> Why colorup??? <

I made colorup mainly just to put into an actual software my tokenizing knowledge, but I think
that if you are into minimal and small systems you will appreciate colorup atleast a bit!

> CHANGELOG <

With the release of colorup v1 here is what's new:
- Multiline comments are finally supported
- Easier to install syntax packages (now found in .config/editator/syntax directory)
- Instead of golang it now uses lua so it's easier to mod without recompiling
*/

package main

import lua "github.com/yuin/gopher-lua"

var langCache = map[string]*lua.LTable{}

func loadLang(filetype string) *lua.LTable {
    // langCache is shared between the key thread and the highlighter thread,
    // so it is only touched while holding luaMu.
    luaMu.Lock()
    defer luaMu.Unlock()

    if t, ok := langCache[filetype]; ok {
        return t
    }
    path := homedir + "/.config/editator/syntax/" + filetype + ".lua"
    if err := L.DoFile(path); err != nil {
        return nil
    }
    ret := L.Get(-1) // The file .lua needs to have "return { ... }"
    L.Pop(1)
    t, ok := ret.(*lua.LTable)
    if !ok {
        return nil
    }
    langCache[filetype] = t
    return t
}

func colorupFile(txt string, filetype string) []string {
    lang := loadLang(filetype)
    if lang == nil {
        return nil
    }

    luaMu.Lock()
    defer luaMu.Unlock()

    fn := L.GetGlobal("highlight")
    err := L.CallByParam(lua.P{
        Fn:      fn,
        NRet:    1,
        Protect: true,
    }, lua.LString(txt), lang)
    if err != nil {
        panic(err)
    }

    ret := L.Get(-1)
    L.Pop(1)
    tbl, ok := ret.(*lua.LTable)
    if !ok {
        return nil
    }

    var result []string
    n := tbl.Len()
    for i := 1; i <= n; i++ {
        result = append(result, tbl.RawGetInt(i).String())
    }

    return result
}

func colorupViewport(txt string, filetype string, startLine int, endLine int) []string {
    lang := loadLang(filetype)
    if lang == nil {
        return nil
    }

    luaMu.Lock()
    defer luaMu.Unlock()

    fn := L.GetGlobal("highlight_viewport")
    if fn.Type() != lua.LTFunction {
        // colorupFile locks luaMu itself, so release it first (it isn't reentrant).
        luaMu.Unlock()
        res := colorupFile(txt, filetype)
        luaMu.Lock() // re-acquired for the deferred Unlock
        return res
    }

    err := L.CallByParam(lua.P{
        Fn:      fn,
        NRet:    1,
        Protect: true,
    }, lua.LString(txt), lang, lua.LNumber(startLine), lua.LNumber(endLine))
    if err != nil {
        return nil
    }

    ret := L.Get(-1)
    L.Pop(1)
    tbl, ok := ret.(*lua.LTable)
    if !ok {
        return nil
    }

    var result []string
    n := tbl.Len()
    for i := 1; i <= n; i++ {
        result = append(result, tbl.RawGetInt(i).String())
    }

    return result
}

func colorupLine(line string, filetype string) string {
    lang := loadLang(filetype)
    if lang == nil {
        return line
    }
    luaMu.Lock()
    defer luaMu.Unlock()

    fn := L.GetGlobal("highlight")
    err := L.CallByParam(lua.P{Fn: fn, NRet: 1, Protect: true}, lua.LString(line), lang)
    if err != nil {
        return line
    }
    ret := L.Get(-1)
    L.Pop(1)
    tbl, ok := ret.(*lua.LTable)
    if !ok || tbl.Len() < 1 {
        return line
    }
    return tbl.RawGetInt(1).String()
}