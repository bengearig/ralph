package progress

import (
	"bytes"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

const clr = "\r\x1b[2K"

func bar(filled int) string {
	return "[" + strings.Repeat("█", filled) + strings.Repeat("░", barCells-filled) + "]"
}

func TestPlainLines(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		mode  Mode
		total int
		items []string
		want  string
	}{
		{"plural", Plain, 3, []string{"a", "b", "c"}, "syncing: 3 items\n[1/3] a\n[2/3] b\n[3/3] c\n"},
		{"singular", Plain, 1, []string{"a"}, "syncing: 1 item\n[1/1] a\n"},
		{"never past the total", Plain, 1, []string{"a", "b"}, "syncing: 1 item\n[1/1] a\n[1/1] b\n"},
		{"zero total", Plain, 0, []string{"a"}, ""},
		{"negative total", Plain, -2, []string{"a"}, ""},
		{"off", Off, 2, []string{"a"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			r := New(&buf, tt.mode, 80)
			r.Start("syncing", tt.total)
			for _, it := range tt.items {
				r.Step(it)
			}
			r.Finish()
			if buf.String() != tt.want {
				t.Errorf("got %q, want %q", buf.String(), tt.want)
			}
		})
	}
	t.Run("after finish", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Plain, 80)
		r.Start("x", 2)
		r.Step("a")
		r.Finish()
		buf.Reset()
		r.Step("b")
		r.Set(2, "c")
		r.Finish()
		if buf.Len() != 0 {
			t.Errorf("wrote after finish: %q", buf.String())
		}
	})
}

func TestLiveDraw(t *testing.T) {
	t.Parallel()
	frame := func(filled int, n, total int, item string) string {
		return clr + bar(filled) + " " + strconv.Itoa(n) + "/" + strconv.Itoa(total) + "  " + item
	}
	t.Run("bar cells", func(t *testing.T) {
		t.Parallel()
		tests := []struct{ n, total, filled int }{
			{0, 48, 0}, {1, 48, 0}, {1, 16, 1}, {1, 32, 1}, {12, 48, 4}, {8, 16, 8}, {15, 16, 15}, {48, 48, 16},
		}
		for _, tt := range tests {
			var buf bytes.Buffer
			r := New(&buf, Live, 80)
			r.Start("x", tt.total)
			if tt.n == 0 {
				if want := frame(0, 0, tt.total, ""); buf.String() != want {
					t.Errorf("start: got %q, want %q", buf.String(), want)
				}
				continue
			}
			for i := 1; i < tt.n; i++ {
				r.Step("skip")
			}
			buf.Reset()
			r.Step("item")
			if want := frame(tt.filled, tt.n, tt.total, "item"); buf.String() != want {
				t.Errorf("%d/%d: got %q, want %q", tt.n, tt.total, buf.String(), want)
			}
		}
	})
	prefixLen := utf8.RuneCountInString(bar(0) + " 1/2  ")
	t.Run("truncation", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Live, 40)
		r.Start("x", 2)
		buf.Reset()
		r.Step(strings.Repeat("x", 100))
		line := strings.TrimPrefix(buf.String(), clr)
		if n := utf8.RuneCountInString(line); n != 40 || !strings.HasSuffix(line, "…") {
			t.Errorf("got %d runes %q", n, line)
		}
	})
	t.Run("fits exactly", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Live, 40)
		r.Start("x", 2)
		buf.Reset()
		item := strings.Repeat("x", 40-prefixLen)
		r.Step(item)
		if want := frame(8, 1, 2, item); buf.String() != want {
			t.Errorf("got %q, want %q", buf.String(), want)
		}
	})
	t.Run("width smaller than the prefix", func(t *testing.T) {
		t.Parallel()
		for _, width := range []int{prefixLen, prefixLen - 1, 5} {
			var buf bytes.Buffer
			r := New(&buf, Live, width)
			r.Start("x", 2)
			buf.Reset()
			r.Step("abc")
			if want := frame(8, 1, 2, ""); buf.String() != want {
				t.Errorf("width %d: got %q, want %q", width, buf.String(), want)
			}
		}
	})
	t.Run("wide runes count as runes", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Live, 40)
		r.Start("x", 2)
		buf.Reset()
		r.Step(strings.Repeat("é世", 50))
		line := strings.TrimPrefix(buf.String(), clr)
		if n := utf8.RuneCountInString(line); n != 40 || !strings.HasSuffix(line, "…") || !utf8.ValidString(line) {
			t.Errorf("got %d runes %q", n, line)
		}
	})
	t.Run("default width", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Live, 0)
		r.Start("x", 2)
		buf.Reset()
		r.Step(strings.Repeat("y", 200))
		if n := utf8.RuneCountInString(strings.TrimPrefix(buf.String(), clr)); n != defaultWidth {
			t.Errorf("got %d runes, want %d", n, defaultWidth)
		}
	})
	t.Run("finish clears once", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Live, 80)
		r.Start("x", 2)
		r.Step("a")
		buf.Reset()
		r.Finish()
		r.Finish()
		if buf.String() != clr {
			t.Errorf("finish wrote %q, want one clear", buf.String())
		}
		buf.Reset()
		r.Step("b")
		if buf.Len() != 0 {
			t.Errorf("wrote after finish: %q", buf.String())
		}
	})
	t.Run("finish without a draw", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Live, 80)
		r.Start("x", 0)
		r.Step("a")
		r.Finish()
		if buf.Len() != 0 {
			t.Errorf("wrote %q", buf.String())
		}
	})
}

func TestSet(t *testing.T) {
	t.Parallel()
	t.Run("plain", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Plain, 80)
		r.Start("x", 5)
		buf.Reset()
		steps := []struct {
			done int
			item string
			want string
		}{
			{2, "a", "[2/5] a\n"},
			{2, "b", ""},
			{1, "c", ""},
			{3, "", "[3/5]\n"},
			{9, "d", "[5/5] d\n"},
			{9, "e", ""},
		}
		for _, s := range steps {
			buf.Reset()
			r.Set(s.done, s.item)
			if buf.String() != s.want {
				t.Errorf("Set(%d, %q): got %q, want %q", s.done, s.item, buf.String(), s.want)
			}
		}
	})
	t.Run("live", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Live, 80)
		r.Start("x", 4)
		buf.Reset()
		r.Set(2, "a")
		if want := clr + bar(8) + " 2/4  a"; buf.String() != want {
			t.Errorf("got %q, want %q", buf.String(), want)
		}
		buf.Reset()
		r.Set(1, "b")
		if buf.Len() != 0 {
			t.Errorf("backwards redrew: %q", buf.String())
		}
	})
	t.Run("mixes with step", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		r := New(&buf, Plain, 80)
		r.Start("x", 5)
		r.Step("a")
		buf.Reset()
		r.Set(3, "b")
		r.Step("c")
		if want := "[3/5] b\n[4/5] c\n"; buf.String() != want {
			t.Errorf("got %q, want %q", buf.String(), want)
		}
	})
	t.Run("inactive", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		New(&buf, Plain, 80).Set(1, "a")
		off := New(&buf, Off, 80)
		off.Start("x", 3)
		off.Set(1, "a")
		zero := New(&buf, Plain, 80)
		zero.Start("x", 0)
		zero.Set(1, "a")
		if buf.Len() != 0 {
			t.Errorf("wrote %q", buf.String())
		}
	})
}

func TestCleanControlCharacters(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	r := New(&buf, Plain, 80)
	r.Start("a\tb\x1b[0m", 1)
	r.Step("a\nb\rc\x1bd\x7fe")
	if want := "a b [0m: 1 item\n[1/1] a b c d e\n"; buf.String() != want {
		t.Errorf("plain: got %q, want %q", buf.String(), want)
	}
	buf.Reset()
	live := New(&buf, Live, 80)
	live.Start("x", 1)
	buf.Reset()
	live.Step("a\nb\x1bc")
	if want := clr + bar(16) + " 1/1  a b c"; buf.String() != want {
		t.Errorf("live: got %q, want %q", buf.String(), want)
	}
}

func TestWidthFromEnv(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, value string
		want        int
	}{
		{"positive", "120", 120},
		{"padded", " 100 ", 100},
		{"zero", "0", 80},
		{"negative", "-5", 80},
		{"junk", "wide", 80},
		{"unset", "", 80},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := WidthFromEnv(func(k string) string {
				if k != "COLUMNS" {
					t.Errorf("read %q", k)
				}
				return tt.value
			})
			if got != tt.want {
				t.Errorf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestConcurrentUse(t *testing.T) {
	t.Parallel()
	for _, mode := range []Mode{Off, Plain, Live} {
		var buf bytes.Buffer
		r := New(&buf, mode, 80)
		r.Start("x", 100)
		var wg sync.WaitGroup
		for g := range 10 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 10 {
					r.Step("item")
					r.Set(g*10+i, "set")
				}
			}()
		}
		wg.Wait()
		r.Finish()
		r.Finish()
	}
}
