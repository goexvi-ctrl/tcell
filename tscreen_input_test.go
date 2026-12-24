package tcell

import (
	"bytes"
	"runtime"
	"testing"
	"time"
)

// pipeTty is a Tty whose input is whatever a test sends on in.
type pipeTty struct {
	in   chan []byte
	stop chan struct{}
}

func (p *pipeTty) Start() error        { p.stop = make(chan struct{}); return nil }
func (p *pipeTty) Stop() error         { return nil }
func (p *pipeTty) Drain() error        { close(p.stop); return nil }
func (p *pipeTty) NotifyResize(func()) {}
func (p *pipeTty) Close() error        { return nil }
func (p *pipeTty) WindowSize() (WindowSize, error) {
	return WindowSize{Width: 80, Height: 24}, nil
}
func (p *pipeTty) Write(b []byte) (int, error) { return len(b), nil }
func (p *pipeTty) Read(b []byte) (int, error) {
	select {
	case c := <-p.in:
		return copy(b, c), nil
	case <-p.stop:
		return 0, nil
	}
}

func pipeScreen(t *testing.T) (Screen, *pipeTty) {
	t.Helper()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LC_ALL", "en_US.UTF-8")
	tty := &pipeTty{in: make(chan []byte, 1024)}
	s, err := NewTerminfoScreenFromTty(tty)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s, tty
}

// finiWithin fails the test, with every goroutine's stack, when s.Fini does
// not return.
func finiWithin(t *testing.T, s Screen, d time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() { s.Fini(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		b := make([]byte, 1<<16)
		t.Fatalf("Fini did not return; goroutines:\n%s", b[:runtime.Stack(b, true)])
	}
}

// screenRunes returns the runes of the next n key events, or fewer when no
// more come.
func screenRunes(s Screen, n int) []rune {
	var got []rune
	timeout := time.After(2 * time.Second)
	for len(got) < n {
		select {
		case ev := <-s.(*baseScreen).EventQ():
			if k, ok := ev.(*EventKey); ok {
				got = append(got, k.Rune())
			}
		case <-timeout:
			return got
		}
	}
	return got
}

// A byte that is not valid UTF-8 comes in as a RawByteBase rune, and the
// input goes on after it.  scanInput used to spin on it for ever.
func TestInvalidUTF8Input(t *testing.T) {
	raw := func(b byte) rune { return RawByteBase + rune(b) }
	for _, c := range []struct {
		name   string
		chunks []string
		want   []rune
	}{
		{"latin-1", []string{"a\xe9b"}, []rune{'a', raw(0xe9), 'b'}},
		{"stray continuation", []string{"\x80x"}, []rune{raw(0x80), 'x'}},
		{"cut short", []string{"\xc3", "a"}, []rune{raw(0xc3), 'a'}},
		{"never valid", []string{"\xff\xfe"}, []rune{raw(0xff), raw(0xfe)}},
		{"surrogate", []string{"\xed\xa0\x80z"}, []rune{raw(0xed), raw(0xa0), raw(0x80), 'z'}},
		{"split character", []string{"\xe6\x97", "\xa5é"}, []rune{'日', 'é'}},
		{"typed U+FFFD", []string{"\xef\xbf\xbd"}, []rune{0xfffd}},
		{"long", []string{string(bytes.Repeat([]byte("日"), 40)) + "\xe9."},
			append(bytes.Runes(bytes.Repeat([]byte("日"), 40)), raw(0xe9), '.')},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, tty := pipeScreen(t)
			for _, b := range c.chunks {
				tty.in <- []byte(b)
			}
			if got := screenRunes(s, len(c.want)); string(got) != string(c.want) {
				t.Errorf("got %x, want %x", got, c.want)
			}
			finiWithin(t, s, 2*time.Second)
		})
	}
}

// Fini and Suspend return although nobody reads the events and more input is
// waiting than the queues hold.
func TestShutdownWithUnreadInput(t *testing.T) {
	for _, suspend := range []bool{false, true} {
		s, tty := pipeScreen(t)
		for i := 0; i < 100; i++ {
			tty.in <- bytes.Repeat([]byte("x"), 100)
		}
		time.Sleep(50 * time.Millisecond) // let the queues fill
		if suspend {
			done := make(chan struct{})
			go func() { s.Suspend(); close(done) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				b := make([]byte, 1<<16)
				t.Fatalf("Suspend did not return; goroutines:\n%s", b[:runtime.Stack(b, true)])
			}
			if err := s.Resume(); err != nil {
				t.Fatal(err)
			}
			if got := screenRunes(s, 300); len(got) != 300 {
				t.Errorf("after Resume: %d keys, want 300", len(got))
			}
		}
		finiWithin(t, s, 2*time.Second)
	}
}
