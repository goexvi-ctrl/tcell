package tcell

import (
	"fmt"
	"slices"
	"testing"
	"time"
	"unicode/utf8"
)

// keysOf feeds chunks to a new input processor, waiting gap after each, and
// returns the names of the events that come out, up to idle without one.
func keysOf(chunks []string, gap, idle time.Duration) []string {
	evch := make(chan Event, 100)
	ip := NewInputProcessor(evch)
	for i, c := range chunks {
		if i > 0 {
			time.Sleep(gap)
		}
		ip.ScanUTF8([]byte(c))
	}
	var got []string
	for {
		select {
		case ev := <-evch:
			switch ev := ev.(type) {
			case *EventKey:
				got = append(got, ev.Name())
			case *EventPaste:
				got = append(got, fmt.Sprintf("paste %v", ev.Start()))
			case *EventClipboard:
				got = append(got, fmt.Sprintf("clipboard %s", ev.Data()))
			default:
				got = append(got, fmt.Sprintf("%T", ev))
			}
		case <-time.After(idle):
			return got
		}
	}
}

func runes(s string) (names []string) {
	for _, r := range s {
		names = append(names, NewEventKey(KeyRune, r, ModNone).Name())
	}
	return names
}

// TestEscDuringSequence verifies that an ESC received inside a CSI or SS3
// sequence starts a new one (ECMA-48 5.3.1), and that the keys of the first
// are not lost.
func TestEscDuringSequence(t *testing.T) {
	for in, want := range map[string][]string{
		"\x1b[\x1b[B": {"Alt+Rune[[]", "Down"},
		"\x1bO\x1b[B": {"Alt+Rune[O]", "Down"},
	} {
		if got := keysOf([]string{in}, 0, 100*time.Millisecond); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// TestTypedEscNotSwallowed: text right after an Esc key is not taken for a
// control sequence it only begins like.  All of it used to be lost, for the
// control strings (X ] ^ _) with every key typed after them.
func TestTypedEscNotSwallowed(t *testing.T) {
	alt := func(r rune, rest string) []string {
		return append([]string{fmt.Sprintf("Alt+Rune[%c]", r)}, runes(rest)...)
	}
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"\x1bXab", alt('X', "ab")},
		{"\x1b^ab", alt('^', "ab")},
		{"\x1b_ab", alt('_', "ab")},
		{"\x1bNab", alt('N', "ab")},
		{"\x1b\\ab", alt('\\', "ab")},
		{"\x1bPab", alt('P', "ab")},
		{"\x1b]", alt(']', "")},
		{"\x1b]]x", alt(']', "]x")},
		{"\x1b]5", alt(']', "5")},
		{"\x1b];", alt(']', ";")},
		{"\x1b]5;x", alt(']', "5;x")},
		{"\x1b]5;x\r", append(alt(']', "5;x"), "Enter")},
		{"\x1b]5;\x1bx", append(alt(']', "5;"), "Alt+Rune[x]")},
		{"\x1b]5;\x1b", append(alt(']', "5;"), "Esc")},
		{"\x1b]5;\x1b\x1b[A", append(alt(']', "5;"), "Esc", "Up")},
		{"\x1b]5;é", alt(']', "5;é")},
		{"\x1bO", alt('O', "")},
		{"\x1bOnew", alt('O', "new")},
		{"\x1bOthe", alt('O', "the")},
		{"\x1bOEach", alt('O', "Each")},
		{"\x1bO\r", append(alt('O', ""), "Enter")},
		{"\x1bOé", alt('O', "é")},
		{"\x1b[", alt('[', "")},
		{"\x1b[2", alt('[', "2")},
		{"\x1b[2\r", append(alt('[', "2"), "Enter")},
		{"\x1b[x", alt('[', "x")},
		{"\x1b[[", alt('[', "[")},
		{"\x1b[[x", alt('[', "[x")},
		{"\x1b[é", alt('[', "é")},
		{"\x1bé", alt('é', "")},
		{"\x1b", []string{"Esc"}},
		{"\x1b\x1b", []string{"Esc", "Esc"}},
		{"\x1b\tx", []string{"Alt+Ctrl+Rune[i]", "Rune[x]"}},
		{"\x1b\x1b\x1b", []string{"Esc", "Esc", "Esc"}},
		{"\x1b\x1b:s", append([]string{"Esc"}, alt(':', "s")...)},
		{"\x1b\x1b^x", append([]string{"Esc"}, alt('^', "x")...)},
		{"\x1b\x1bOn.", append([]string{"Esc"}, alt('O', "n.")...)},
	} {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			if got := keysOf([]string{c.in}, 0, 700*time.Millisecond); !slices.Equal(got, c.want) {
				t.Errorf("%q: got %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestSequencesStillDecode: keys, bracketed paste and reports are recognized,
// also cut anywhere into two reads within the time allowed.
func TestSequencesStillDecode(t *testing.T) {
	for in, want := range map[string][]string{
		"\x1b[A":                {"Up"},
		"\x1bOA":                {"Up"},
		"\x1bOP":                {"F1"},
		"\x1bOt":                {"F5"},
		"\x1bOt\x1bOt":          {"F5", "F5"},
		"\x1bOn":                nil, // the keypad's '.', no key for it
		"\x1b[E":                nil, // the keypad's 5
		"\x1b[15~":              {"F5"},
		"\x1b[1;2A":             {"Shift+Up"},
		"\x1b[3;5~":             {"Ctrl+Delete"},
		"\x1b[Z":                {"Backtab"},
		"\x1b[[A":               {"F1"},
		"\x1b[99;99y":           nil, // unknown
		"\x1b[200~é\x1b[201~":   {"paste true", "Rune[é]", "paste false"},
		"\x1b[I":                {"*tcell.EventFocus"},
		"\x1b\x1b[A":            {"Esc", "Up"},
		"\x1b\x1b[200~":         {"Esc", "paste true"},
		"\x1b]52;c;aGk=\x07":    {"clipboard hi"},
		"\x1b]52;c;aGk=\x1b\\":  {"clipboard hi"},
		"\x1b]11;rgb:0/0/0\x07": nil, // an answer another program asked for
	} {
		for cut := 0; cut < len(in); cut++ {
			if cut > 0 && (in == "\x1bOt\x1bOt" || !utf8.ValidString(in[:cut])) {
				continue
			}
			t.Run("", func(t *testing.T) {
				t.Parallel()
				chunks := []string{in}
				if cut > 0 {
					chunks = []string{in[:cut], in[cut:]}
				}
				if got := keysOf(chunks, 10*time.Millisecond, 700*time.Millisecond); !slices.Equal(got, want) {
					t.Errorf("%q: got %q, want %q", chunks, got, want)
				}
			})
		}
	}
	// With its number read a sequence may take longer to come.
	if got := keysOf([]string{"\x1b[20", "0~"}, 150*time.Millisecond, 700*time.Millisecond); !slices.Equal(got, []string{"paste true"}) {
		t.Errorf("slow paste start: got %q", got)
	}
}

// firstKey drains the event channel and returns the first EventKey received,
// or nil if none arrives within 100ms.
func firstKey(evch chan Event) *EventKey {
	var got *EventKey
	for {
		select {
		case ev := <-evch:
			if got == nil {
				if kev, ok := ev.(*EventKey); ok {
					got = kev
				}
			}
			continue
		case <-time.After(100 * time.Millisecond):
		}
		break
	}
	return got
}

// TestBackspaceAndDelAreDistinct verifies that ^H (0x08) and DEL (0x7F) are
// reported as different keys: KeyBackspace and KeyBackspace2.  Editors such
// as vi treat them differently (^H moves left; DEL is the erase character).
func TestBackspaceAndDelAreDistinct(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want Key
	}{
		{"ctrl-h", "\x08", KeyBackspace},
		{"del", "\x7f", KeyBackspace2},
		{"kitty backspace", "\x1b[127u", KeyBackspace2},
		{"modifyOtherKeys ctrl-h", "\x1b[27;5;8~", KeyBackspace},
		{"modifyOtherKeys del", "\x1b[27;5;127~", KeyBackspace2},
		{"win32 backspace", "\x1b[8;14;8;1;0;1_", KeyBackspace2},
	}
	for _, c := range cases {
		evch := make(chan Event, 10)
		ip := NewInputProcessor(evch)
		ip.ScanUTF8([]byte(c.in))
		got := firstKey(evch)
		if got == nil {
			t.Errorf("%s: expected a key event, got none", c.name)
			continue
		}
		if got.Key() != c.want {
			t.Errorf("%s: got key=%v (%q), want %v", c.name, got.Key(), got.Name(), c.want)
		}
	}
}
