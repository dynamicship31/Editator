package main

import (
    "bufio"
    "os"
    "strings"
    "time"

    "golang.org/x/term"
)

type Key int

const (
    KeyNone Key = iota
    KeyRune
    KeyEnter
    KeyTab
    KeyEsc
    KeyBackspace
    KeyDelete
    KeyInsert
    KeyUp
    KeyDown
    KeyLeft
    KeyRight
    KeyHome
    KeyEnd
    KeyPgUp
    KeyPgDn
    KeyCtrlA
    KeyCtrlB = KeyCtrlA + 1
    KeyCtrlC = KeyCtrlA + 2
    KeyCtrlD = KeyCtrlA + 3
    KeyCtrlE = KeyCtrlA + 4
    KeyCtrlF = KeyCtrlA + 5
    KeyCtrlG = KeyCtrlA + 6
    KeyCtrlH = KeyCtrlA + 7
    KeyCtrlI = KeyCtrlA + 8
    KeyCtrlJ = KeyCtrlA + 9
    KeyCtrlK = KeyCtrlA + 10
    KeyCtrlL = KeyCtrlA + 11
    KeyCtrlM = KeyCtrlA + 12
    KeyCtrlN = KeyCtrlA + 13
    KeyCtrlO = KeyCtrlA + 14
    KeyCtrlP = KeyCtrlA + 15
    KeyCtrlQ = KeyCtrlA + 16
    KeyCtrlR = KeyCtrlA + 17
    KeyCtrlS = KeyCtrlA + 18
    KeyCtrlT = KeyCtrlA + 19
    KeyCtrlU = KeyCtrlA + 20
    KeyCtrlV = KeyCtrlA + 21
    KeyCtrlW = KeyCtrlA + 22
    KeyCtrlX = KeyCtrlA + 23
    KeyCtrlY = KeyCtrlA + 24
    KeyCtrlZ = KeyCtrlA + 25
)

// Added after KeyCtrlZ so the numbers of the old keys (visible to plugins through get_attribute("last_key")) don't change.
const (
    KeyShiftUp Key = KeyCtrlZ + 1 + iota
    KeyShiftDown
    KeyShiftLeft
    KeyShiftRight
    KeyShiftHome
    KeyShiftEnd
    KeyShiftTab
    KeyAltUp
    KeyAltDown
    KeyPaste
    KeyCtrlTab
)

var (
    oldState *term.State
    seqMap   map[string]Key
    in       *bufio.Reader

    pastedText string
)

func Open() error {
    st, err := term.MakeRaw(int(os.Stdin.Fd()))
    if err != nil {
        return err
    }
    oldState = st

    seqMap = map[string]Key{
        "\x1b[A": KeyUp,
        "\x1bOA": KeyUp,
        "\x1b[B": KeyDown,
        "\x1bOB": KeyDown,
        "\x1b[C": KeyRight,
        "\x1bOC": KeyRight,
        "\x1b[D": KeyLeft,
        "\x1bOD": KeyLeft,

        "\x1b[H":  KeyHome,
        "\x1bOH":  KeyHome,
        "\x1b[1~": KeyHome,
        "\x1b[7~": KeyHome,
        "\x1b[F":  KeyEnd,
        "\x1bOF":  KeyEnd,
        "\x1b[4~": KeyEnd,
        "\x1b[8~": KeyEnd,

        "\x1b[5~": KeyPgUp,
        "\x1b[6~": KeyPgDn,
        "\x1b[2~": KeyInsert,
        "\x1b[3~": KeyDelete,

        "\x1b\x7f":  KeyCtrlH,
        "\x1b[3;5~": KeyCtrlH,
        "\x1b\b":    KeyCtrlH,

        "\x1b[1;2A": KeyShiftUp,
        "\x1b[1;2B": KeyShiftDown,
        "\x1b[1;2C": KeyShiftRight,
        "\x1b[1;2D": KeyShiftLeft,
        "\x1b[1;2H": KeyShiftHome,
        "\x1b[1;2F": KeyShiftEnd,
        "\x1b[Z":    KeyShiftTab,

        "\x1b[1;3A": KeyAltUp,
        "\x1b[1;3B": KeyAltDown,

        "\x1b[27;5;9~": KeyCtrlTab,
        "\x1b[9;5u":    KeyCtrlTab,

        "\x1b[200~": KeyPaste,
    }

    in = bufio.NewReader(os.Stdin)
    return nil
}

func Close() {
    if oldState != nil {
        term.Restore(int(os.Stdin.Fd()), oldState)
    }
}

func GetKey() (rune, Key, error) {
    b, err := in.ReadByte()
    if err != nil {
        return 0, KeyNone, err
    }

    switch {
    case b == '\r':
        return 0, KeyEnter, nil
    case b == '\t':
        return 0, KeyTab, nil
    case b == 127:
        return 0, KeyBackspace, nil
    case b >= 1 && b <= 26:
        return 0, KeyCtrlA + Key(b-1), nil
    case b == 0x1b:
        return readEscapeSeq()
    case b < 0x80:
        return rune(b), KeyRune, nil
    default:
        return readUTF8Rest(b)
    }
}

func readEscapeSeq() (rune, Key, error) {
    seq := []byte{0x1b}
    for {
        if k, ok := seqMap[string(seq)]; ok {
            if k == KeyPaste {
                return readBracketedPaste()
            }
            return 0, k, nil
        }
        if !anyHasPrefix(seqMap, string(seq)) {
            if len(seq) == 1 {
                return 0, KeyEsc, nil
            }
            return 0, KeyNone, nil
        }

        if in.Buffered() == 0 {
            time.Sleep(10 * time.Millisecond)
            if in.Buffered() == 0 {
                if len(seq) == 1 {
                    return 0, KeyEsc, nil
                }
                return 0, KeyNone, nil
            }
        }

        c, err := in.ReadByte()
        if err != nil {
            return 0, KeyEsc, nil
        }
        seq = append(seq, c)
    }
}

// readBracketedPaste reads everything up to the paste terminator ESC[201~.
// Getting the paste as ->ONE<- event (instead of one key per char) means no auto
// indent cascade, no plugin hook per char, and a single undo step.
func readBracketedPaste() (rune, Key, error) {
    const end = "\x1b[201~"
    var buf []byte
    for {
        c, err := in.ReadByte()
        if err != nil {
            break
        }
        buf = append(buf, c)
        if len(buf) >= len(end) && string(buf[len(buf)-len(end):]) == end {
            buf = buf[:len(buf)-len(end)]
            break
        }
    }
    s := strings.ReplaceAll(string(buf), "\r\n", "\n")
    pastedText = strings.ReplaceAll(s, "\r", "\n")
    return 0, KeyPaste, nil
}

func anyHasPrefix(m map[string]Key, prefix string) bool {
    for k := range m {
        if len(k) > len(prefix) && k[:len(prefix)] == prefix {
            return true
        }
    }
    return false
}

func readUTF8Rest(first byte) (rune, Key, error) {
    var n int
    switch {
    case first&0xE0 == 0xC0:
        n = 1
    case first&0xF0 == 0xE0:
        n = 2
    case first&0xF8 == 0xF0:
        n = 3
    default:
        return rune(first), KeyRune, nil
    }
    buf := []byte{first}
    for i := 0; i < n; i++ {
        b, err := in.ReadByte()
        if err != nil {
            return rune(first), KeyRune, nil
        }
        buf = append(buf, b)
    }
    r := []rune(string(buf))
    if len(r) == 0 {
        return rune(first), KeyRune, nil
    }
    return r[0], KeyRune, nil
}
