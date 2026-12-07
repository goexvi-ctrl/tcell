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
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTty is a Tty that records what is written and never produces input.
type fakeTty struct {
	mu   sync.Mutex
	out  bytes.Buffer
	size WindowSize
	stop chan struct{} // closed by Stop; Read blocks until then
}

func newFakeTty() *fakeTty {
	return &fakeTty{stop: make(chan struct{}), size: WindowSize{Width: 20, Height: 5}}
}

// Start arms a fresh stop channel, so a tty stopped by Suspend and started
// again by Resume can be read again.
func (f *fakeTty) Start() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stop = make(chan struct{})
	return nil
}

// Stop releases any blocked Read, as a real tty does when its input is torn
// down; without it the input loop never exits and Fini hangs.
func (f *fakeTty) Stop() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stop != nil {
		close(f.stop)
		f.stop = nil
	}
	return nil
}

// Drain releases a blocked Read too: disengage closes stopQ and waits for the
// input loop before it calls Stop, so the reader must be woken here.
func (f *fakeTty) Drain() error        { return f.Stop() }
func (f *fakeTty) NotifyResize(func()) {}
func (f *fakeTty) Close() error        { return f.Stop() }
func (f *fakeTty) WindowSize() (WindowSize, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.size, nil
}

// setSize changes the size the fake reports, as a terminal resize would.
func (f *fakeTty) setSize(w, h int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.size = WindowSize{Width: w, Height: h}
}

func (f *fakeTty) Read([]byte) (int, error) {
	f.mu.Lock()
	ch := f.stop
	f.mu.Unlock()
	if ch == nil {
		// Stopped and not yet restarted: pause instead of returning at once,
		// so the input loop does not spin until its stop channel closes.
		time.Sleep(time.Millisecond)
		return 0, nil
	}
	<-ch
	return 0, nil
}
func (f *fakeTty) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out.Write(b)
}

// take returns what was written since the last call.
func (f *fakeTty) take() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.out.String()
	f.out.Reset()
	return s
}

func newCursorTestScreen(t *testing.T) (Screen, *fakeTty) {
	t.Helper()
	t.Setenv("TERM", "xterm-256color")
	tty := newFakeTty()
	s, err := NewTerminfoScreenFromTty(tty)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Fini)
	s.SetContent(0, 0, 'a', nil, StyleDefault)
	s.SetContent(2, 1, '世', nil, StyleDefault) // wide: its second column stays dirty
	s.ShowCursor(0, 0)
	s.Show()
	tty.take()
	return s, tty
}

func TestCursorOnlyFrame(t *testing.T) {
	s, tty := newCursorTestScreen(t)

	s.ShowCursor(3, 2)
	s.Show()
	if got, want := tty.take(), "\x1b[3;4H"; got != want {
		t.Errorf("cursor move wrote %q, want %q", got, want)
	}

	s.Show()
	if got := tty.take(); got != "" {
		t.Errorf("frame with nothing changed wrote %q", got)
	}
}

func TestCursorFrameFallsBackToFullDraw(t *testing.T) {
	const sync = "\x1b[?2026h"
	cases := []struct {
		name string
		do   func(s Screen, tty *fakeTty)
		want string // must appear, after the synchronized-update start
	}{
		{"cell change", func(s Screen, _ *fakeTty) { s.SetContent(1, 0, 'b', nil, StyleDefault); s.ShowCursor(1, 0) }, "b"},
		{"hide", func(s Screen, _ *fakeTty) { s.HideCursor() }, "\x1b[?25l"},
		{"style", func(s Screen, _ *fakeTty) { s.SetCursorStyle(CursorStyleSteadyBar) }, "\x1b[6 q"},
		{"color", func(s Screen, _ *fakeTty) { s.SetCursorStyle(CursorStyleDefault, ColorRed) }, ""},
		{"resize", func(_ Screen, tty *fakeTty) { tty.setSize(21, 5) }, "a"},
		{"sync", func(s Screen, _ *fakeTty) { s.Sync() }, "a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, tty := newCursorTestScreen(t)
			c.do(s, tty)
			s.Show()
			got := tty.take()
			if !strings.HasPrefix(got, sync) || !strings.Contains(got, c.want) {
				t.Errorf("wrote %q, want a full frame containing %q", got, c.want)
			}
		})
	}
}

// A cursor that was hidden and is shown again needs the full frame, and so does
// the first frame after the terminal was handed to someone else.
func TestCursorFrameAfterHideAndSuspend(t *testing.T) {
	s, tty := newCursorTestScreen(t)

	s.HideCursor()
	s.Show()
	tty.take()
	s.Show()
	if got := tty.take(); got != "" {
		t.Errorf("hidden cursor, nothing changed: wrote %q", got)
	}
	s.ShowCursor(1, 1)
	s.Show()
	if got := tty.take(); !strings.Contains(got, "\x1b[?25h") {
		t.Errorf("showing a hidden cursor wrote %q, want cursor-visible", got)
	}

	if err := s.Suspend(); err != nil {
		t.Fatal(err)
	}
	if err := s.Resume(); err != nil {
		t.Fatal(err)
	}
	tty.take()
	s.ShowCursor(2, 2)
	s.Show()
	if got := tty.take(); !strings.Contains(got, "\x1b[?25h") {
		t.Errorf("first frame after resume wrote %q, want a full frame", got)
	}
}
