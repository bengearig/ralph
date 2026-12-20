package watch

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	"github.com/bengearig/ralph/internal/names"
)

type jsonLines struct {
	out, errOut io.Writer
}

// NewJSONLines returns the renderer that writes one compact JSON document per
// change to out and notices to errOut.
func NewJSONLines(out, errOut io.Writer) Renderer {
	return &jsonLines{out: out, errOut: errOut}
}

func (r *jsonLines) Start() error { return nil }

func (r *jsonLines) Update(_, cur *Snapshot) error {
	line := cur.JSON
	if bytes.ContainsAny(line, "\r\n") {
		var buf bytes.Buffer
		if err := json.Compact(&buf, line); err != nil {
			return err
		}
		line = buf.Bytes()
	}
	b := make([]byte, 0, len(line)+1)
	b = append(append(b, line...), '\n')
	if _, err := r.out.Write(b); err != nil {
		return err
	}
	if f, ok := r.out.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

func (r *jsonLines) Tick(time.Time) error { return nil }

func (r *jsonLines) Notice(message string) error {
	if message == "" {
		return nil
	}
	_, err := r.errOut.Write([]byte(names.Binary + ": " + message + "\n"))
	return err
}

func (r *jsonLines) Stop() error { return nil }
