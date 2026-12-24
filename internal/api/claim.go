package api

import (
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// The claim routes are work routes, as a one-off task's run claims its hidden
// milestone.
func (s *server) claimRoutes() {
	const claim = "/work/milestones/{id}/claim"
	s.handleProject(http.MethodGet, "/claims", domain.RoleRead, pageParams(), false, s.serviced(s.listClaims))
	s.handleProject(http.MethodPut, claim, domain.RoleWrite, nil, true, s.serviced(s.claimMilestone))
	s.handleProject(http.MethodDelete, claim, domain.RoleWrite, queryParams{"holder": single, "force": single}, false,
		s.serviced(s.releaseClaim))
}

func (s *server) listClaims(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "claims")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := svc.ListClaims(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.ClaimView) string { return v.MilestoneID })
}

func (s *server) claimMilestone(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindMilestone)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Holder string `json:"holder"`
		Host   string `json:"host"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Holder == "" {
		s.fail(w, r, errRequired("holder"))
		return
	}
	if body.Host == "" {
		s.fail(w, r, errRequired("host"))
		return
	}
	v, err := svc.ClaimMilestone(r.Context(), id, service.ClaimInput{Holder: body.Holder, Host: body.Host})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

// claimReleaseView has no released claim when the milestone had none.
type claimReleaseView struct {
	Released *service.ClaimView `json:"released,omitempty"`
}

func (s *server) releaseClaim(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindMilestone)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	force, err := boolParam(r, "force")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A holder beside force would read as a check that is not made.
	if force == r.URL.Query().Has("holder") {
		s.fail(w, r, fmt.Errorf("%w: give either holder or force=true", domain.ErrInvalid))
		return
	}
	var v claimReleaseView
	if force {
		v.Released, err = svc.ForceReleaseClaim(r.Context(), id)
	} else {
		v.Released, err = svc.ReleaseClaim(r.Context(), id, r.URL.Query().Get("holder"))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}
