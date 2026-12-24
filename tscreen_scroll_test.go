// Copyright 2026 The TCell Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use file except in compliance with the License.
// You may obtain a copy of the license at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package tcell

import (
	"strings"
	"testing"
)

type scroller interface{ Scroll(top, bottom, n int) bool }

// scrollScreen is a 20x5 screen showing the given rows.
func scrollScreen(t *testing.T, term string, rows ...string) (Screen, *fakeTty) {
	t.Helper()
	t.Setenv("TERM", term)
	tty := newFakeTty()
	s, err := NewTerminfoScreenFromTty(tty)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Fini)
	putRows(s, rows...)
	s.ShowCursor(0, 0)
	s.Show()
	tty.take()
	return s, tty
}

func putRows(s Screen, rows ...string) {
	for y, r := range rows {
		s.PutStr(0, y, r+strings.Repeat(" ", 20-len([]rune(r))))
	}
}

func TestScrollSendsOnlyTheNewRow(t *testing.T) {
	for _, term := range []string{"xterm-256color", "screen", "linux"} {
		s, tty := scrollScreen(t, term, "one", "two", "three", "four", "status")

		if !s.(scroller).Scroll(0, 3, 1) {
			t.Fatalf("%s: Scroll up refused", term)
		}
		putRows(s, "two", "three", "four", "five", "status")
		s.Show()
		got := tty.take()
		if !strings.Contains(got, "\x1b[1;4r\x1b[1;1H\x1b[1M\x1b[r") || !strings.Contains(got, "five") {
			t.Errorf("%s: scroll up wrote %q", term, got)
		}
		for _, old := range []string{"two", "three", "four", "status"} {
			if strings.Contains(got, old) {
				t.Errorf("%s: scroll up sent %q again: %q", term, old, got)
			}
		}

		if !s.(scroller).Scroll(1, 3, -2) {
			t.Fatalf("%s: Scroll down refused", term)
		}
		putRows(s, "two", "", "new", "three", "status")
		s.Show()
		got = tty.take()
		if !strings.Contains(got, "\x1b[2;4r\x1b[2;1H\x1b[2L\x1b[r") || !strings.Contains(got, "new") ||
			strings.Contains(got, "three") {
			t.Errorf("%s: scroll down wrote %q", term, got)
		}

		s.Show()
		if got := tty.take(); got != "" {
			t.Errorf("%s: frame with nothing changed wrote %q", term, got)
		}
	}
}

// A scroll with nothing drawn after it still has to reach the terminal.
func TestScrollAloneIsSent(t *testing.T) {
	s, tty := scrollScreen(t, "xterm-256color", "one", "two")
	if !s.(scroller).Scroll(0, 1, 1) {
		t.Fatal("Scroll refused")
	}
	s.Show()
	if got := tty.take(); !strings.Contains(got, "\x1b[1M") {
		t.Errorf("wrote %q", got)
	}
	if str, _, _ := s.Get(0, 0); str != "t" {
		t.Errorf("cell 0,0 is %q, want t", str)
	}
}

func TestScrollRefused(t *testing.T) {
	cases := []struct {
		name           string
		term           string
		do             func(Screen)
		top, bottom, n int
	}{
		{"unknown terminal", "sun", nil, 0, 3, 1},
		{"zero rows", "xterm", nil, 0, 3, 0},
		{"whole region", "xterm", nil, 0, 3, 4},
		{"above the screen", "xterm", nil, -1, 3, 1},
		{"below the screen", "xterm", nil, 0, 5, 1},
		{"undrawn change", "xterm", func(s Screen) { s.PutStr(0, 1, "x") }, 0, 3, 1},
		{"screen style", "xterm", func(s Screen) { s.SetStyle(StyleDefault.Background(ColorRed)) }, 0, 3, 1},
		{"locked cell", "xterm", func(s Screen) { s.LockRegion(0, 1, 1, 1, true) }, 0, 3, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := scrollScreen(t, c.term, "one", "two", "three", "four", "status")
			if c.do != nil {
				c.do(s)
			}
			if s.(scroller).Scroll(c.top, c.bottom, c.n) {
				t.Error("Scroll accepted")
			}
			if str, _, _ := s.Get(0, 0); str != "o" {
				t.Errorf("cell 0,0 is %q after a refused scroll", str)
			}
		})
	}
}

// Sync clears the terminal, so a scroll still waiting must not be sent too.
func TestSyncDropsScroll(t *testing.T) {
	s, tty := scrollScreen(t, "xterm-256color", "one", "two", "three")
	if !s.(scroller).Scroll(0, 2, 1) {
		t.Fatal("Scroll refused")
	}
	s.Sync()
	got := tty.take()
	if strings.Contains(got, "\x1b[1M") || !strings.Contains(got, "two") || !strings.Contains(got, "three") {
		t.Errorf("Sync wrote %q", got)
	}
	s.Show()
	if got := tty.take(); got != "" {
		t.Errorf("the scroll came back: %q", got)
	}
}

// The column after a wide cell is always dirty; that must not stop a scroll.
func TestScrollWithWideCell(t *testing.T) {
	s, tty := scrollScreen(t, "xterm-256color", "one", "two", "three")
	s.Put(4, 1, "世", StyleDefault)
	s.Show()
	tty.take()
	if !s.(scroller).Scroll(0, 2, 1) {
		t.Fatal("Scroll refused")
	}
	s.Show()
	if got := tty.take(); strings.Contains(got, "世") {
		t.Errorf("the wide cell was sent again: %q", got)
	}
}

// Some terminals draw a glyph taken to be wide in one column (a lone regional
// indicator). What was in the second must go, at the right edge as elsewhere.
func TestWideCellAtEdgeClearsBothColumns(t *testing.T) {
	s, tty := scrollScreen(t, "xterm-256color", strings.Repeat("x", 20))
	s.Put(18, 0, "世", StyleDefault)
	s.Show()
	if got := tty.take(); !strings.Contains(got, "  \x1b[1;19H世") {
		t.Errorf("wrote %q", got)
	}
}
