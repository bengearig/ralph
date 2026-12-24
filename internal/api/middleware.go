package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/bengearig/ralph/internal/apikey"
	product "github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/version"
)

const requestIDHeader = "X-Request-Id"

type requestIDKey struct{}

func requestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// recorder remembers the status sent. status is 0 until the response starts.
type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(code int) {
	r.ResponseWriter.WriteHeader(code)
	if r.status == 0 && code >= http.StatusOK {
		r.status = code
	}
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// FlushError records that a flush starts the response.
func (r *recorder) FlushError() error {
	err := http.NewResponseController(r.ResponseWriter).Flush()
	if err == nil && r.status == 0 {
		r.status = http.StatusOK
	}
	return err
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := rand.Text()
		w.Header().Set(requestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

func (s *server) withAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w}
		// A path can hold a key, given by mistake where a prefix or name goes.
		method, path := r.Method, apikey.Redact(r.URL.Path)
		returned := false
		defer func() {
			status := rec.status
			// net/http sends 200 for a handler that returns without writing.
			if status == 0 && returned {
				status = http.StatusOK
			}
			s.log.LogAttrs(r.Context(), slog.LevelInfo, "request",
				slog.String("method", method),
				slog.String("path", path),
				slog.Int("status", status),
				slog.Duration("duration", time.Since(start)),
				slog.String("request_id", requestID(r.Context())),
			)
		}()
		next.ServeHTTP(rec, r)
		returned = true
	})
}

// withRecovery must be wrapped by withAccessLog, which provides the recorder.
func (s *server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := w.(*recorder)
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(http.ErrAbortHandler)
			}
			id := requestID(r.Context())
			s.log.ErrorContext(r.Context(), "panic serving request",
				"panic", v, "stack", string(debug.Stack()), "request_id", id)
			if rec.status != 0 {
				// Aborting keeps a partial response from looking complete.
				panic(http.ErrAbortHandler)
			}
			stated := rec.Header().Get(version.Header)
			clear(rec.Header())
			rec.Header().Set(requestIDHeader, id)
			if stated != "" {
				rec.Header().Set(version.Header, stated)
			}
			writeError(rec, r, http.StatusInternalServerError, codeInternal, messageInternal)
		}()
		next.ServeHTTP(rec, r)
	})
}

// withBodyLimit must be wrapped by withAccessLog, which provides the recorder.
func (s *server) withBodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			// MaxBytesReader closes the connection only when given net/http's own writer.
			r.Body = http.MaxBytesReader(w.(*recorder).ResponseWriter, r.Body, s.maxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// withClientVersion names the server's version on authenticated requests and
// refuses a client that names one that does not go with it. It must be wrapped by
// withAuthentication.
func (s *server) withClientVersion(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := principal(r.Context()); ok {
			w.Header().Set(version.Header, s.version.HeaderValue())
			sent := r.Header.Values(version.Header)
			if len(sent) > 1 || len(sent) == 1 && !version.Compatible(version.ParseHeader(sent[0]), s.version) {
				writeError(w, r, http.StatusConflict, codeVersionMismatch, versionMismatchMessage(s.version))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func versionMismatchMessage(build version.Info) string {
	runs := fmt.Sprintf("version mismatch: the server runs %s %s", product.Binary, build.Version)
	switch {
	case build.Release():
		return fmt.Sprintf("%s; run `%s update --version %s`", runs, product.Binary, build.Version)
	case build.Commit != "":
		return fmt.Sprintf("%s, built from commit %s; use a client built from that commit", runs, build.Commit)
	}
	return runs + ", a build with neither a release version nor a commit, which no client matches"
}
