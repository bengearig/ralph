package api

import (
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// The work routes see the hidden initiative and milestone of a one-off task,
// which the other initiative and milestone routes answer as not found.
func (s *server) workRoutes() {
	const initiative, all, milestone = "/work/initiatives/{id}", "/work/milestones", "/work/milestones/{id}"
	s.handleProject(http.MethodGet, "/work/{id}", domain.RoleRead, nil, false, s.serviced(s.resolveWork))
	s.handleProject(http.MethodGet, initiative, domain.RoleRead, nil, false,
		s.serviced(implicitly(initiatives.read(s))))
	s.handleProject(http.MethodGet, all, domain.RoleRead, pageParams("initiative_id", "include_archived"), false,
		s.serviced(implicitly(s.listMilestones("work-milestones"))))
	s.handleProject(http.MethodGet, milestone, domain.RoleRead, nil, false,
		s.serviced(implicitly(milestones.read(s))))
	s.handleProject(http.MethodGet, milestone+"/ref", domain.RoleRead, nil, false, s.serviced(s.workOf))
	s.handleProject(http.MethodGet, milestone+"/next-task", domain.RoleRead, nil, false,
		s.serviced(implicitly(s.nextTask)))
	s.handleProject(http.MethodGet, milestone+"/repository", domain.RoleRead, nil, false,
		s.serviced(s.milestoneRepository))
	s.handleProject(http.MethodGet, milestone+"/initiative-git", domain.RoleRead, nil, false,
		s.serviced(s.milestoneInitiativeGit))
	s.handleProject(http.MethodGet, milestone+"/writable", domain.RoleRead, nil, false,
		s.serviced(implicitly(s.writable(domain.KindMilestone, (*service.Service).CheckMilestoneWritable))))
	s.handleProject(http.MethodGet, "/work/tasks", domain.RoleRead, taskListParams(), false,
		s.serviced(implicitly(s.listTasks("work-tasks"))))
}

// implicitly runs h with a service that sees the hidden rows of one-offs.
func implicitly(h serviceHandler) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		h(w, r, svc.WithImplicit())
	}
}

type workRefView struct {
	ID    string `json:"id"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// workView is service.Work.
type workView struct {
	DisplayID   string      `json:"display_id"`
	MilestoneID string      `json:"milestone_id"`
	TaskID      string      `json:"task_id,omitempty"`
	OneOff      bool        `json:"one_off"`
	Initiative  workRefView `json:"initiative"`
	Milestone   workRefView `json:"milestone"`
}

func newWorkView(w service.Work) workView {
	v := workView{
		DisplayID:   w.DisplayID,
		MilestoneID: domain.FormatID(domain.KindMilestone, w.MilestoneID),
		OneOff:      w.OneOff,
		Initiative:  workRefView(w.Initiative),
		Milestone:   workRefView(w.Milestone),
	}
	if w.OneOff {
		v.TaskID = domain.FormatID(domain.KindTask, w.TaskID)
	}
	return v
}

func (s *server) resolveWork(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	work, err := svc.ResolveWork(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, newWorkView(work))
}

func (s *server) workOf(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindMilestone)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	work, err := svc.WorkOf(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, newWorkView(work))
}

func (s *server) milestoneRepository(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	id, err := pathID(r, domain.KindMilestone)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := svc.MilestoneRepository(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}
