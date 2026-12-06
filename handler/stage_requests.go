// Package handler — stage_requests.go: salesperson-proposed, lead-approved
// stage changes for opportunities.
package handler

import (
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"project/services"
)

type StageRequestDTO struct {
	ID            uuid.UUID  `json:"id"`
	ProjectID     uuid.UUID  `json:"project_id"`
	ProjectName   string     `json:"project_name"`
	RequestedBy   *uuid.UUID `json:"requested_by,omitempty"`
	RequesterName *string    `json:"requester_name,omitempty"`
	FromStage     *string    `json:"from_stage,omitempty"`
	ToStageID     *uuid.UUID `json:"to_stage_id,omitempty"`
	ToStage       *string    `json:"to_stage,omitempty"`
	Remark        *string    `json:"remark,omitempty"`
	ClosedAmount  *float64   `json:"closed_amount,omitempty"`
	Status        string     `json:"status"`
	DeciderName   *string    `json:"decider_name,omitempty"`
	DecidedAt     *time.Time `json:"decided_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// RequestStageChange files a stage-change request for an opportunity. The
// stage moves only after a lead/manager approves.
func (h *Handler) RequestStageChange(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	var req struct {
		ToStageID    uuid.UUID `json:"to_stage_id"`
		Remark       string    `json:"remark"`
		ClosedAmount *float64  `json:"closed_amount"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.ToStageID == uuid.Nil {
		services.Error(w, r, services.BadRequest("to_stage_id is required"))
		return
	}
	restricted := p.Role == services.RoleLead || p.Role.IsFieldStaff()
	var projectOrg uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `
		SELECT pr.org_id FROM projects pr
		JOIN organizations po ON po.id=pr.org_id AND po.workspace_id=client_workspace_id($2)
		WHERE pr.id=$1::uuid AND (
		  (NOT $4 AND org_in_subtree(pr.org_id,$2))
		  OR pr.salesperson_id=$3 OR pr.lead_source_user_id=$3 OR pr.created_by=$3
		  OR EXISTS(SELECT 1 FROM project_members own WHERE own.project_id=pr.id AND own.user_id=$3)
		)`, projectID, p.OrgID, p.UserID, restricted).Scan(&projectOrg); err != nil {
		services.Error(w, r, services.NotFound("opportunity not found"))
		return
	}
	var pending bool
	if err := h.DB.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM stage_change_requests
		              WHERE project_id=$1 AND status='pending')`, projectID).Scan(&pending); err == nil && pending {
		services.Error(w, r, services.Conflict("a stage change is already pending approval for this opportunity"))
		return
	}
	if err := validateStageTransition(r.Context(), h.DB, projectOrg, p.UserID, projectID, req.ToStageID, req.ClosedAmount); err != nil {
		services.Error(w, r, err)
		return
	}
	var id uuid.UUID
	err := h.DB.QueryRow(r.Context(), `
		INSERT INTO stage_change_requests (org_id,project_id,requested_by,from_stage_id,to_stage_id,remark,closed_amount)
		SELECT pr.org_id,pr.id,$2,pr.stage_id,$3,$4,$5 FROM projects pr
		WHERE pr.id=$1 AND pr.org_id=$6
		  AND EXISTS(SELECT 1 FROM stage_master sm WHERE sm.id=$3 AND sm.workspace_id=client_workspace_id($6) AND sm.is_active)
		RETURNING id`, projectID, p.UserID, req.ToStageID, req.Remark, req.ClosedAmount, projectOrg).Scan(&id)
	if err != nil {
		services.Error(w, r, services.NotFound("opportunity not found"))
		return
	}
	if pid, perr := uuid.Parse(projectID); perr == nil {
		var toName string
		_ = h.DB.QueryRow(r.Context(), `SELECT name FROM stage_master WHERE id=$1`, req.ToStageID).Scan(&toName)
		body := fmt.Sprintf("Requested stage change to %q", toName)
		if req.Remark != "" {
			body += fmt.Sprintf(" — %s", req.Remark)
		}
		h.logRemark(r, pid, projectOrg, p.UserID, body)
		_, _ = h.DB.Exec(r.Context(), `INSERT INTO notifications(org_id,user_id,kind,title,body,link)
			SELECT DISTINCT $1,u.id,'approval',$3,$4,$5 FROM users u
			JOIN users requester ON requester.id=$6
			JOIN projects pr ON pr.id=$2
			LEFT JOIN users salesperson ON salesperson.id=pr.salesperson_id
			LEFT JOIN project_members pm ON pm.user_id=u.id AND pm.project_id=$2
			WHERE u.is_active AND u.id<>$6 AND u.workspace_id=client_workspace_id($1)
			  AND u.role IN ('lead','manager','hr_admin','super_admin')
			  AND (pm.user_id IS NOT NULL OR requester.manager_id=u.id OR salesperson.manager_id=u.id)`,
			projectOrg, pid, "Opportunity stage approval requested", body,
			fmt.Sprintf("/opportunities?highlight=%s&stage_request_id=%s", pid, id), p.UserID)
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id, "status": "pending"})
}

// ListStageRequests lists a user's own requests plus requests awaiting their
// reporting-team/project decision. Administrators retain organization-subtree
// visibility, including opportunities whose owner belongs to another division.
func (h *Handler) ListStageRequests(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	admin := p.Role == services.RoleSuperAdmin || p.Role == services.RoleHRAdmin || p.Role == services.RoleMD
	rows, err := h.DB.Query(r.Context(), `
		SELECT sr.id,sr.project_id,pr.name,sr.requested_by,ru.name,
		       sf.name,sr.to_stage_id,st.name,sr.remark,sr.closed_amount,
		       sr.status,du.name,sr.decided_at,sr.created_at
		FROM stage_change_requests sr
		JOIN projects pr ON pr.id=sr.project_id
		JOIN organizations po ON po.id=pr.org_id AND po.workspace_id=client_workspace_id($1)
		LEFT JOIN users ru ON ru.id=sr.requested_by
		LEFT JOIN users su ON su.id=pr.salesperson_id
		LEFT JOIN users du ON du.id=sr.decided_by
		LEFT JOIN stage_master sf ON sf.id=sr.from_stage_id
		LEFT JOIN stage_master st ON st.id=sr.to_stage_id
		WHERE ($2::text='' OR sr.status=$2)
		  AND ($3::text='' OR sr.project_id=NULLIF($3,'')::uuid)
		  AND (sr.requested_by=$4
		    OR ($5 AND org_in_subtree(pr.org_id,$1))
		    OR (sr.requested_by<>$4 AND (
		      ru.manager_id=$4 OR su.manager_id=$4 OR pr.approver_id=$4
		      OR EXISTS(SELECT 1 FROM project_members pm JOIN users pu ON pu.id=pm.user_id
		                WHERE pm.project_id=pr.id AND pm.user_id=$4
		                  AND pu.role IN ('lead','manager','hr_admin','super_admin'))
		    )))
		ORDER BY CASE sr.status WHEN 'pending' THEN 0 ELSE 1 END,sr.created_at DESC
		LIMIT 200`, p.OrgID, r.URL.Query().Get("status"), r.URL.Query().Get("project_id"), p.UserID, admin)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []StageRequestDTO{}
	for rows.Next() {
		var s StageRequestDTO
		if err := rows.Scan(&s.ID, &s.ProjectID, &s.ProjectName, &s.RequestedBy, &s.RequesterName,
			&s.FromStage, &s.ToStageID, &s.ToStage, &s.Remark, &s.ClosedAmount,
			&s.Status, &s.DeciderName, &s.DecidedAt, &s.CreatedAt); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, s)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// DecideStageRequest approves or rejects a stage-change request. On approval
// the opportunity's stage moves to the requested stage. Requesters cannot
// decide their own requests.
func (h *Handler) DecideStageRequest(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id := services.IDFromPath(r, "id")
	var req struct {
		Decision string `json:"decision"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Decision != "approved" && req.Decision != "rejected" {
		services.Error(w, r, services.BadRequest("decision must be approved or rejected"))
		return
	}
	admin := p.Role == services.RoleSuperAdmin || p.Role == services.RoleHRAdmin || p.Role == services.RoleMD
	var projectOrg uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `
		SELECT sr.org_id FROM stage_change_requests sr
		JOIN projects pr ON pr.id=sr.project_id
		JOIN organizations po ON po.id=pr.org_id AND po.workspace_id=client_workspace_id($2)
		LEFT JOIN users ru ON ru.id=sr.requested_by
		LEFT JOIN users su ON su.id=pr.salesperson_id
		WHERE sr.id=$1::uuid AND sr.status='pending' AND sr.requested_by<>$3
		  AND (($4 AND org_in_subtree(pr.org_id,$2))
		    OR ru.manager_id=$3 OR su.manager_id=$3 OR pr.approver_id=$3
		    OR EXISTS(SELECT 1 FROM project_members pm JOIN users pu ON pu.id=pm.user_id
		              WHERE pm.project_id=pr.id AND pm.user_id=$3
		                AND pu.role IN ('lead','manager','hr_admin','super_admin')))
		`, id, p.OrgID, p.UserID, admin).Scan(&projectOrg); err != nil {
		services.Error(w, r, services.NotFound("pending request not found or you are not its assigned approver"))
		return
	}
	var projectID uuid.UUID
	var toStageID *uuid.UUID
	var closedAmount *float64
	var requestedBy *uuid.UUID
	err := h.DB.OrgTx(r.Context(), projectOrg, p.UserID, func(tx services.Querier) error {
		if err := tx.QueryRow(r.Context(), `SELECT project_id,to_stage_id,closed_amount,requested_by FROM stage_change_requests
			WHERE id=$1 AND org_id=$2 AND status='pending' FOR UPDATE`, id, projectOrg).Scan(&projectID, &toStageID, &closedAmount, &requestedBy); err != nil {
			return services.NotFound("pending request not found")
		}
		if requestedBy != nil && *requestedBy == p.UserID {
			return services.Forbidden("requesters cannot approve or reject their own stage change")
		}
		if req.Decision == "approved" {
			if toStageID == nil {
				return services.BadRequest("the request has no target stage")
			}
			if err := validateStageTransition(r.Context(), tx, projectOrg, p.UserID, projectID.String(), *toStageID, closedAmount); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `
				UPDATE projects pr SET stage_id=$2,
				  closed_amount=CASE WHEN sm.outcome='won' THEN COALESCE($4,pr.target_value) ELSE NULL END,
				  closed_at=CASE WHEN sm.is_terminal THEN now() ELSE NULL END,updated_at=now()
				FROM stage_master sm WHERE pr.id=$1 AND pr.org_id=$3 AND sm.id=$2`,
				projectID, *toStageID, projectOrg, closedAmount); err != nil {
				return err
			}
		}
		_, err := tx.Exec(r.Context(), `UPDATE stage_change_requests
			SET status=$2,decided_by=$3,decided_at=now() WHERE id=$1 AND org_id=$4 AND status='pending'`,
			id, req.Decision, p.UserID, projectOrg)
		return err
	})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var stageName string
	_ = h.DB.QueryRow(r.Context(), `SELECT name FROM stage_master WHERE id=$1`, toStageID).Scan(&stageName)
	body := fmt.Sprintf("Stage change to %q %s", stageName, req.Decision)
	if req.Decision == "approved" && closedAmount != nil {
		body += fmt.Sprintf(" — closed at ₹%.2f", *closedAmount)
	}
	h.logRemark(r, projectID, projectOrg, p.UserID, body)
	_, _ = h.DB.Exec(r.Context(), `INSERT INTO notifications(org_id,user_id,kind,title,body,link)
		SELECT $1,sr.requested_by,'approval',$3,$4,$5 FROM stage_change_requests sr
		WHERE sr.id=$2::uuid AND sr.requested_by IS NOT NULL`, projectOrg, id,
		"Opportunity stage request "+req.Decision, body, fmt.Sprintf("/opportunities?highlight=%s", projectID))
	if rid, err := uuid.Parse(id); err == nil {
		ts := ""
		if toStageID != nil {
			ts = toStageID.String()
		}
		h.DB.Audit(r.Context(), projectOrg, p.UserID, "stage_request", rid,
			req.Decision, `{"project_id":"`+projectID.String()+`"}`, `{"to_stage_id":"`+ts+`","stage":"`+stageName+`"}`)
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": req.Decision})
}
