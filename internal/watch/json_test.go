package watch

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/names"
)

type writeLog struct {
	writes  [][]byte
	flushes int
}

func (w *writeLog) Write(p []byte) (int, error) {
	w.writes = append(w.writes, append([]byte(nil), p...))
	return len(p), nil
}

type flushLog struct {
	writeLog
	order []string
}

func (f *flushLog) Write(p []byte) (int, error) {
	f.order = append(f.order, "write")
	return f.writeLog.Write(p)
}

func (f *flushLog) Flush() error {
	f.order = append(f.order, "flush")
	f.flushes++
	return nil
}

func TestJSONLines(t *testing.T) {
	t.Parallel()
	out := &flushLog{}
	var errOut bytes.Buffer
	r := NewJSONLines(out, &errOut)
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if err := r.Update(nil, &Snapshot{JSON: []byte(`{"a":1}`)}); err != nil {
		t.Fatal(err)
	}
	if err := r.Update(nil, &Snapshot{JSON: []byte("{\n  \"a\": 2,\r\n  \"b\": [1, 2]\n}")}); err != nil {
		t.Fatal(err)
	}
	if err := r.Tick(time.Time{}); err != nil {
		t.Fatal(err)
	}
	want := []string{"{\"a\":1}\n", "{\"a\":2,\"b\":[1,2]}\n"}
	if len(out.writes) != len(want) {
		t.Fatalf("writes = %q, want %q", out.writes, want)
	}
	for i, w := range want {
		if string(out.writes[i]) != w {
			t.Errorf("write %d = %q, want %q", i, out.writes[i], w)
		}
	}
	if got := out.order; len(got) != 4 || got[0] != "write" || got[1] != "flush" || got[2] != "write" || got[3] != "flush" {
		t.Errorf("order = %v, want write/flush pairs", got)
	}

	if err := r.Notice("waiting: x"); err != nil {
		t.Fatal(err)
	}
	if err := r.Notice(""); err != nil {
		t.Fatal(err)
	}
	if got, want := errOut.String(), names.Binary+": waiting: x\n"; got != want {
		t.Errorf("errOut = %q, want %q", got, want)
	}
	if len(out.writes) != len(want) {
		t.Errorf("a notice reached out: %q", out.writes)
	}
	if err := r.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestJSONLinesPlainWriter(t *testing.T) {
	t.Parallel()
	out := &writeLog{}
	r := NewJSONLines(out, &bytes.Buffer{})
	if err := r.Update(nil, &Snapshot{JSON: []byte(`[]`)}); err != nil {
		t.Fatal(err)
	}
	if len(out.writes) != 1 || string(out.writes[0]) != "[]\n" {
		t.Errorf("writes = %q", out.writes)
	}
}

func TestJSONLinesInvalidJSON(t *testing.T) {
	t.Parallel()
	out := &writeLog{}
	r := NewJSONLines(out, &bytes.Buffer{})
	if err := r.Update(nil, &Snapshot{JSON: []byte("{\n")}); err == nil {
		t.Error("want a compact error")
	}
	if len(out.writes) != 0 {
		t.Errorf("writes = %q, want none", out.writes)
	}
}

type failWriter struct{ err error }

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

func TestJSONLinesWriteError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	r := NewJSONLines(failWriter{boom}, failWriter{boom})
	if err := r.Update(nil, &Snapshot{JSON: []byte(`{}`)}); !errors.Is(err, boom) {
		t.Errorf("Update err = %v", err)
	}
	if err := r.Notice("x"); !errors.Is(err, boom) {
		t.Errorf("Notice err = %v", err)
	}
}
