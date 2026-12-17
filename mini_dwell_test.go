package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMiniDwellFor(t *testing.T) {
	cases := []struct {
		name string
		text string
		sec  int
		want time.Duration
		ok   bool
	}{
		{"never", "你好", miniDwellNever, 0, false},
		{"fixed", strings.Repeat("长", 500), 15, 15 * time.Second, true},
		{"short text keeps the old 8 seconds", "你好", miniDwellAuto, 8 * time.Second, true},
		{"empty error text", "", miniDwellAuto, 8 * time.Second, true},
		// 4 s + 60/6 s
		{"60 CJK characters", strings.Repeat("字", 60), miniDwellAuto, 14 * time.Second, true},
		// 4 s + (180/3)/6 s; spaces are not counted
		{"latin letters count a third", strings.Repeat("abc ", 60), miniDwellAuto, 14 * time.Second, true},
		{"kana and hangul count as CJK", strings.Repeat("かカ한", 20), miniDwellAuto, 14 * time.Second, true},
		{"capped", strings.Repeat("字", 1000), miniDwellAuto, 30 * time.Second, true},
	}
	for _, c := range cases {
		got, ok := miniDwellFor(c.text, c.sec)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: miniDwellFor = %v, %v; want %v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestValidMiniDwell(t *testing.T) {
	for _, sec := range []int{miniDwellAuto, miniDwellNever, 3, 8, 30, 120} {
		if !validMiniDwell(sec) {
			t.Errorf("validMiniDwell(%d) = false", sec)
		}
	}
	for _, sec := range []int{-2, 1, 2, 121, 3600} {
		if validMiniDwell(sec) {
			t.Errorf("validMiniDwell(%d) = true", sec)
		}
	}
}

func TestMiniClock(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

	t.Run("closes at the deadline", func(t *testing.T) {
		var c miniClock
		c.start(t0, 8*time.Second)
		if c.tick(at(7900), false) {
			t.Fatal("closed early")
		}
		if !c.tick(at(8000), false) {
			t.Fatal("did not close at the deadline")
		}
	})

	t.Run("not armed while translating", func(t *testing.T) {
		var c miniClock
		if c.tick(at(60000), false) {
			t.Fatal("closed without a countdown")
		}
		c.start(t0, time.Second)
		c.stop()
		if c.tick(at(60000), false) {
			t.Fatal("closed after stop")
		}
	})

	t.Run("stays up while the pointer is over it", func(t *testing.T) {
		var c miniClock
		c.start(t0, 8*time.Second)
		for ms := 1000; ms <= 60000; ms += 120 {
			if c.tick(at(ms), true) {
				t.Fatalf("closed at %d ms with the pointer over it", ms)
			}
		}
	})

	t.Run("leaving late still leaves the grace", func(t *testing.T) {
		var c miniClock
		c.start(t0, 8*time.Second)
		c.tick(at(7800), true)
		if c.tick(at(7900), false) {
			t.Fatal("closed as the pointer left")
		}
		if c.tick(at(7900+2900), false) {
			t.Fatal("closed before the grace ran out")
		}
		if !c.tick(at(7900+3000), false) {
			t.Fatal("did not close after the grace")
		}
	})

	t.Run("leaving early keeps the remaining time", func(t *testing.T) {
		var c miniClock
		c.start(t0, 8*time.Second)
		c.tick(at(1000), true)
		c.tick(at(1100), false)
		if c.tick(at(7900), false) {
			t.Fatal("closed early")
		}
		if !c.tick(at(8000), false) {
			t.Fatal("did not close at the deadline")
		}
	})

	t.Run("a queued countdown runs from begin, once", func(t *testing.T) {
		var c miniClock
		c.queue(8 * time.Second)
		if c.tick(at(60000), false) {
			t.Fatal("closed before the page showed the result")
		}
		c.begin(at(60000))
		c.begin(at(65000)) // the page reports ready again
		if c.tick(at(67900), false) {
			t.Fatal("closed early")
		}
		if !c.tick(at(68000), false) {
			t.Fatal("a second begin moved the deadline")
		}
		c.queue(8 * time.Second)
		c.stop()
		c.begin(at(70000))
		if c.tick(at(90000), false) {
			t.Fatal("stop did not drop the queued countdown")
		}
	})

	t.Run("pointer over it while translating, leaves after the result", func(t *testing.T) {
		var c miniClock
		c.tick(at(0), true)
		c.start(at(500), 8*time.Second)
		c.tick(at(9000), true)
		if c.tick(at(9100), false) || c.tick(at(12000), false) {
			t.Fatal("closed before the grace ran out")
		}
		if !c.tick(at(12100), false) {
			t.Fatal("did not close after the grace")
		}
	})
}

// The setting round-trips through the config file, and a value it cannot
// hold falls back to following the text.
func TestMiniDwellPref(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TOLK_HOME", home)
	t.Cleanup(func() { p := defaultPrefs(); prefs = p; prefsNow.Store(&p) })
	if got := loadPrefs().MiniDwell; got != miniDwellAuto {
		t.Fatalf("default MiniDwell = %d, want %d", got, miniDwellAuto)
	}
	for _, sec := range []int{miniDwellNever, 15, miniDwellAuto} {
		if err := (Tolk{}).SetMiniDwell(sec); err != nil {
			t.Fatalf("SetMiniDwell(%d): %v", sec, err)
		}
		if got := currentPrefs().MiniDwell; got != sec {
			t.Fatalf("after SetMiniDwell(%d) MiniDwell = %d", sec, got)
		}
	}
	if err := (Tolk{}).SetMiniDwell(1); err == nil {
		t.Fatal("SetMiniDwell(1) was accepted")
	}
	cfg := filepath.Join(home, "config.json")
	if err := os.WriteFile(cfg, []byte(`{"tolk":{"mini_dwell":2.5}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadPrefs().MiniDwell; got != miniDwellAuto {
		t.Fatalf("mini_dwell 2.5 loaded as %d", got)
	}
}
