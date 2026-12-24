package api

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func claimPath(milestone string) string {
	return alphaPath + "/work/milestones/" + milestone + "/claim"
}

func claimBody(holder string) string {
	return `{"holder":"` + holder + `","host":"host-` + holder + `"}`
}

func (f *cloneFixture) claim(milestone, holder string) service.ClaimView {
	f.t.Helper()
	return decoded[service.ClaimView](f.t,
		f.do(http.MethodPut, claimPath(milestone), claimBody(holder)), http.StatusOK)
}

func (f *cloneFixture) release(milestone, query string) claimReleaseView {
	f.t.Helper()
	return decoded[claimReleaseView](f.t,
		f.do(http.MethodDelete, claimPath(milestone)+"?"+query, ""), http.StatusOK)
}

func (f *cloneFixture) claims() []service.ClaimView {
	f.t.Helper()
	return list[service.ClaimView](f.identityFixture, alphaPath+"/claims").Items
}

func TestClaimRoutes(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	writer := f.principal("writer")
	f.grant(writer, f.alpha, domain.RoleWrite)
	writerSecret, _ := f.key(writer, nil)
	ms := f.mine.milestone

	got := f.claim(ms, "a")
	if got.MilestoneID != ms || got.Work != ms || got.Holder != "a" || got.Host != "host-a" ||
		got.Principal != f.root.Name || got.StartedAt.IsZero() {
		t.Errorf("claim = %+v", got)
	}
	again := f.claim(ms, "a")
	if listed := f.claims(); !slices.Equal(listed, []service.ClaimView{again}) {
		t.Errorf("claims = %+v, want the one claimed again", listed)
	}

	refused := func(method, target, body string) {
		t.Helper()
		detail := wantError(t, f.send(writerSecret, method, target, body), http.StatusConflict, codeClaimed)
		for _, part := range []string{ms, f.root.Name, "host-a", again.StartedAt.Format("2006-01-02T15:04:05Z07:00")} {
			if !strings.Contains(detail.Message, part) {
				t.Errorf("%s %s: message %q does not name %q", method, target, detail.Message, part)
			}
		}
	}
	refused(http.MethodPut, claimPath(ms), claimBody("b"))
	refused(http.MethodDelete, claimPath(ms)+"?holder=b", "")

	if v := f.release(ms, "holder=a"); v.Released == nil || v.Released.Holder != "a" {
		t.Errorf("release = %+v", v)
	}
	if v := f.release(ms, "holder=a"); v.Released != nil {
		t.Errorf("release again = %+v, want nothing", v)
	}
	f.claim(ms, "b")
	if v := decoded[claimReleaseView](t, f.send(writerSecret, http.MethodDelete, claimPath(ms)+"?force=true", ""),
		http.StatusOK); v.Released == nil || v.Released.Holder != "b" {
		t.Errorf("force release = %+v", v)
	}
	if listed := f.claims(); len(listed) != 0 {
		t.Errorf("claims = %+v, want none", listed)
	}

	for _, query := range []string{"", "force=false", "holder=a&force=true", "holder=a&force=false&force=true", "holder=", "force=yes"} {
		wantError(t, f.do(http.MethodDelete, claimPath(ms)+"?"+query, ""), http.StatusBadRequest, codeInvalid)
	}
	wantError(t, f.do(http.MethodPut, claimPath(ms), `{"holder":"a"}`), http.StatusBadRequest, codeInvalid)
	wantError(t, f.do(http.MethodPut, claimPath(ms), `{"host":"h"}`), http.StatusBadRequest, codeInvalid)
	wantError(t, f.do(http.MethodPut, claimPath(ms), `{"holder":"a","host":"a\nb"}`), http.StatusBadRequest, codeInvalid)
}

func TestClaimRouteAccess(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	ms := f.mine.milestone
	f.claim(ms, "a")

	if page := decoded[page[service.ClaimView]](t, f.send(f.readerSecret, http.MethodGet, alphaPath+"/claims", ""),
		http.StatusOK); len(page.Items) != 1 {
		t.Errorf("a reader lists %+v", page.Items)
	}
	wantError(t, f.send(f.readerSecret, http.MethodPut, claimPath(ms), claimBody("a")), http.StatusForbidden, codeForbidden)
	for _, query := range []string{"?holder=a", "?force=true"} {
		wantError(t, f.send(f.readerSecret, http.MethodDelete, claimPath(ms)+query, ""), http.StatusForbidden, codeForbidden)
	}
	wantError(t, f.send(f.stranger, http.MethodGet, alphaPath+"/claims", ""), http.StatusNotFound, codeNotFound)
	for _, foreign := range []string{f.theirs.milestone, f.theirs.oneOffMilestone, "M-999"} {
		wantError(t, f.do(http.MethodPut, claimPath(foreign), claimBody("a")), http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodDelete, claimPath(foreign)+"?force=true", ""), http.StatusNotFound, codeNotFound)
	}
	if listed := f.claims(); len(listed) != 1 {
		t.Errorf("claims = %+v, want the first one only", listed)
	}
}

func TestConcurrentClaimsLeaveOne(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	holders := []string{"a", "b", "c", "d", "e"}
	statuses := make([]int, len(holders))
	var wg sync.WaitGroup
	for i, holder := range holders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = f.do(http.MethodPut, claimPath(f.mine.milestone), claimBody(holder)).Code
		}()
	}
	wg.Wait()
	listed := f.claims()
	if len(listed) != 1 {
		t.Fatalf("claims = %+v, want one", listed)
	}
	for i, holder := range holders {
		want := http.StatusConflict
		if holder == listed[0].Holder {
			want = http.StatusOK
		}
		if statuses[i] != want {
			t.Errorf("%s: status %d, want %d", holder, statuses[i], want)
		}
	}
}

func TestClaimRefusesDeleteAndArchiveOverTheAPI(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	ms, initiative := f.mine.milestone, f.mine.initiative
	f.claim(ms, "a")
	work := f.claim(f.mine.oneOffMilestone, "a")
	if work.Work != f.mine.oneOff {
		t.Errorf("work = %s, want %s", work.Work, f.mine.oneOff)
	}

	guarded := []struct{ method, target, body string }{
		{http.MethodDelete, alphaPath + "/milestones/" + ms + "?force=true", ""},
		{http.MethodDelete, alphaPath + "/milestones/" + ms + "?force=true&dry_run=true", ""},
		{http.MethodDelete, alphaPath + "/initiatives/" + initiative + "?force=true", ""},
		{http.MethodPost, alphaPath + "/initiatives/" + initiative + "/archive", `{"promote":"none"}`},
		{http.MethodDelete, alphaPath + "/tasks/" + f.mine.task + "?force=true", ""},
		{http.MethodDelete, alphaPath + "/tasks/" + f.mine.oneOff + "?force=true", ""},
		{http.MethodPost, alphaPath + "/tasks/" + f.mine.oneOff + "/convert", ""},
	}
	for _, call := range guarded {
		detail := wantError(t, f.do(call.method, call.target, call.body), http.StatusConflict, codeClaimed)
		if !strings.Contains(detail.Message, "is claimed by "+f.root.Name) {
			t.Errorf("%s %s: message %q", call.method, call.target, detail.Message)
		}
	}

	f.release(ms, "holder=a")
	f.release(f.mine.oneOffMilestone, "force=true")
	for _, call := range []struct{ method, target, body string }{
		{http.MethodPost, alphaPath + "/initiatives/" + initiative + "/archive", `{"promote":"none"}`},
		{http.MethodDelete, alphaPath + "/milestones/" + ms + "?force=true", ""},
		{http.MethodDelete, alphaPath + "/initiatives/" + initiative + "?force=true", ""},
		{http.MethodDelete, alphaPath + "/tasks/" + f.mine.oneOff + "?force=true", ""},
	} {
		if w := f.do(call.method, call.target, call.body); w.Code != http.StatusOK {
			t.Errorf("%s %s after the release: %d %s", call.method, call.target, w.Code, w.Body)
		}
	}
}
