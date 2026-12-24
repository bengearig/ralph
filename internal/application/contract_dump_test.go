package application_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

var sentinels = []struct {
	name string
	err  error
}{
	{"store.ErrNotFound", store.ErrNotFound},
	{"store.ErrConflict", store.ErrConflict},
	{"store.ErrBusy", store.ErrBusy},
	{"domain.ErrInvalid", domain.ErrInvalid},
	{"domain.ErrInvalidTransition", domain.ErrInvalidTransition},
	{"domain.ErrMissingRequirement", domain.ErrMissingRequirement},
	{"service.ErrArchived", service.ErrArchived},
	{"service.ErrNeedsForce", service.ErrNeedsForce},
	{"service.ErrDocumentChoiceRequired", service.ErrDocumentChoiceRequired},
	{"service.ErrClaimed", service.ErrClaimed},
	{"service.ErrOutsideLoop", service.ErrOutsideLoop},
	{"service.ErrBindingNeedsWrite", service.ErrBindingNeedsWrite},
	{"looplock.ErrLoopRunning", looplock.ErrLoopRunning},
	{"identity.ErrLastAdmin", identity.ErrLastAdmin},
	{"issuetracker.ErrNotFound", issuetracker.ErrNotFound},
	{"issuetracker.ErrUnavailable", issuetracker.ErrUnavailable},
	{"embed.ErrUnavailable", embed.ErrUnavailable},
	{"search.ErrNotIndexed", search.ErrNotIndexed},
	{"cards.ErrStopped", cards.ErrStopped},
	{"remote.ErrNotServed", remote.ErrNotServed},
	{"remote.ErrUnreachable", remote.ErrUnreachable},
	{"remote.ErrUnauthenticated", remote.ErrUnauthenticated},
	{"remote.ErrForbidden", remote.ErrForbidden},
	{"remote.ErrVersionMismatch", remote.ErrVersionMismatch},
}

// recorder keeps what the calls of one run of a case returned, to be compared
// with the other adapter's.
type recorder struct {
	mu         sync.Mutex
	called     map[string]bool
	transcript []string
	muted      bool
}

func (r *recorder) add(method string, err error, values ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.called == nil {
		r.called = map[string]bool{}
	}
	r.called[method] = true
	if r.muted {
		return
	}
	parts := []string{method}
	if err != nil {
		parts = append(parts, "error "+dumpError(err))
	}
	for _, v := range values {
		parts = append(parts, dump(reflect.ValueOf(v)))
	}
	r.transcript = append(r.transcript, strings.Join(parts, " "))
}

// differing runs calls whose answers the adapters are meant to give
// differently, so they are asserted by the case rather than compared.
func (r *recorder) differing(f func()) {
	r.mu.Lock()
	r.muted = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.muted = false
		r.mu.Unlock()
	}()
	f()
}

func dumpError(err error) string {
	var is []string
	for _, s := range sentinels {
		if errors.Is(err, s.err) {
			is = append(is, s.name)
		}
	}
	message := normalize(err.Error())
	// The API words its own refusal of a request, so only that it is one is
	// part of the contract.
	if slices.Equal(is, []string{"domain.ErrInvalid"}) {
		message = "..."
	}
	out := fmt.Sprintf("%q is [%s]", message, strings.Join(is, " "))
	if choice, ok := errors.AsType[*service.DocumentChoiceError](err); ok {
		out += " choice " + dump(reflect.ValueOf(*choice))
	}
	if unset, ok := errors.AsType[*service.SecretUnsetError](err); ok {
		out += " unset " + dump(reflect.ValueOf(*unset))
	}
	return out
}

var (
	timestamps = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`)
	// Stable IDs are random.
	stableIDs = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

func normalize(s string) string {
	return stableIDs.ReplaceAllString(timestamps.ReplaceAllString(s, "<time>"), "<id>")
}

// dump writes what a caller can tell apart: nil from empty, but not times or
// random IDs. A field tagged json:"-" is no part of a view.
func dump(v reflect.Value) string {
	if !v.IsValid() {
		return "nil"
	}
	if t, ok := v.Interface().(time.Time); ok {
		if t.IsZero() {
			return "no time"
		}
		return "<time>"
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return "nil"
		}
		if err, ok := v.Interface().(error); ok {
			return dumpError(err)
		}
		return "&" + dump(v.Elem())
	case reflect.String:
		return fmt.Sprintf("%q", normalize(v.String()))
	case reflect.Slice:
		if v.IsNil() {
			return "nil"
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return fmt.Sprintf("%q", normalize(string(v.Bytes())))
		}
		items := make([]string, v.Len())
		for i := range items {
			items[i] = dump(v.Index(i))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case reflect.Map:
		if v.IsNil() {
			return "nil"
		}
		items := map[string]string{}
		for _, k := range v.MapKeys() {
			items[dump(k)] = dump(v.MapIndex(k))
		}
		out := make([]string, 0, len(items))
		for _, k := range slices.Sorted(maps.Keys(items)) {
			out = append(out, k+": "+items[k])
		}
		return "map[" + strings.Join(out, ", ") + "]"
	case reflect.Struct:
		var fields []string
		for i := range v.NumField() {
			f := v.Type().Field(i)
			tag := f.Tag.Get("json")
			if !f.IsExported() || tag == "-" {
				continue
			}
			value := v.Field(i)
			if strings.Contains(tag, ",omitempty") && value.Kind() != reflect.Struct &&
				(value.IsZero() || (value.Kind() == reflect.Slice || value.Kind() == reflect.Map) && value.Len() == 0) {
				continue
			}
			fields = append(fields, f.Name+": "+dump(value))
		}
		return v.Type().Name() + "{" + strings.Join(fields, ", ") + "}"
	}
	return fmt.Sprint(v.Interface())
}

type recordedClaims struct {
	application.Claims
	rec *recorder
}

func (r recordedClaims) ClaimWork(ctx context.Context, work service.Work) (func(context.Context) error, error) {
	release, err := r.Claims.ClaimWork(ctx, work)
	r.rec.add("ClaimWork", err)
	return release, err
}
