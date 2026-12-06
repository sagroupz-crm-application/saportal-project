// Package handler — projects.go: opportunity CRUD and member assignment.
package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	"project/services"
)

type ProjectDTO struct {
	ID                 uuid.UUID       `json:"id"`
	ClientID           *uuid.UUID      `json:"client_id,omitempty"`
	ClientName         *string         `json:"client_name,omitempty"`
	CustomerOrgID      *uuid.UUID      `json:"customer_org_id,omitempty"`
	CustomerName       *string         `json:"customer_name,omitempty"`
	Name               string          `json:"name"`
	Description        *string         `json:"description,omitempty"`
	TargetValue        *float64        `json:"target_value,omitempty"`
	StartDate          *time.Time      `json:"start_date,omitempty"`
	EndDate            *time.Time      `json:"end_date,omitempty"`
	TentativeCloseDate *time.Time      `json:"tentative_close_date,omitempty"`
	LeadSourceID       *uuid.UUID      `json:"lead_source_user_id,omitempty"`
	LeadSourceName     *string         `json:"lead_source_name,omitempty"`
	Status             string          `json:"status"`
	StageID            *uuid.UUID      `json:"stage_id,omitempty"`
	StageName          *string         `json:"stage_name,omitempty"`
	StagePct           *float64        `json:"stage_pct,omitempty"`
	StageOutcome       *string         `json:"stage_outcome,omitempty"`
	ClosedAmount       *float64        `json:"closed_amount,omitempty"`
	ProgressPct        float64         `json:"progress_pct"`
	OpportunityNumber  *string         `json:"opportunity_number,omitempty"`
	SegmentID          *uuid.UUID      `json:"segment_id,omitempty"`
	SegmentName        *string         `json:"segment_name,omitempty"`
	VerticalID         *uuid.UUID      `json:"vertical_id,omitempty"`
	VerticalName       *string         `json:"vertical_name,omitempty"`
	SalespersonID      *uuid.UUID      `json:"salesperson_id,omitempty"`
	SalespersonName    *string         `json:"salesperson_name,omitempty"`
	ApprovalStatus     string          `json:"approval_status"`
	ApprovalLevel      *string         `json:"approval_level,omitempty"`
	ApproverID         *uuid.UUID      `json:"approver_id,omitempty"`
	ApproverName       *string         `json:"approver_name,omitempty"`
	ApprovedAt         *time.Time      `json:"approved_at,omitempty"`
	WorkflowStep       int             `json:"workflow_step"`
	CustomFields       json.RawMessage `json:"custom_fields,omitempty"`
}

// ListProjects returns organization opportunities with pipeline stage and
// computed progress. Leads/marketing users see only opportunities they are
// assigned to (or sourced).
func (h *Handler) ListProjects(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	pg := services.ParsePage(r)
	restricted := p.Role == services.RoleLead || p.Role.IsFieldStaff()
	q := r.URL.Query()
	userID, leadID, managerID := q.Get("user_id"), q.Get("lead_id"), q.Get("manager_id")
	rows, err := h.DB.Query(r.Context(), `
		WITH scope_users AS (
		  SELECT u.id FROM users u WHERE
		    (NULLIF($7,'') IS NOT NULL AND u.id::text = $7)
		    OR (NULLIF($8,'') IS NOT NULL AND (u.id::text = $8 OR u.manager_id::text = $8))
		    OR (NULLIF($9,'') IS NOT NULL AND (u.id::text = $9 OR u.manager_id::text = $9
		        OR u.manager_id IN (SELECT id FROM users WHERE manager_id::text = $9)))
		)
		SELECT pr.id, pr.client_id, c.name, pr.customer_org_id, co.name,
		       pr.name, pr.description, pr.target_value,
		       pr.start_date, pr.end_date, pr.tentative_close_date,
		       pr.lead_source_user_id, lu.name,
		       pr.status::text, pr.stage_id, sm.name, sm.percentage, sm.outcome,
		       pr.closed_amount,
		       COALESCE((SELECT max(completion_pct) FROM project_stages s
		                 WHERE s.project_id = pr.id AND s.status = 'completed'), 0),
		       pr.opportunity_number,
		       pr.segment_id, sg.name, pr.vertical_id, vt.name,
		       pr.salesperson_id, su.name,
		       pr.approval_status, pr.approval_level, pr.approver_id, au.name, pr.approved_at,
		       pr.workflow_step, pr.custom_fields
		FROM projects pr
		JOIN organizations pro ON pro.id = pr.org_id AND pro.workspace_id = client_workspace_id($1)
		LEFT JOIN clients c ON c.id = pr.client_id
		LEFT JOIN organizations co ON co.id = pr.customer_org_id
		LEFT JOIN users lu ON lu.id = pr.lead_source_user_id
		LEFT JOIN stage_master sm ON sm.id = pr.stage_id
		LEFT JOIN product_master sg ON sg.id = pr.segment_id
		LEFT JOIN product_master vt ON vt.id = pr.vertical_id
		LEFT JOIN users su ON su.id = pr.salesperson_id
		LEFT JOIN users au ON au.id = pr.approver_id
		WHERE (org_in_subtree(pr.org_id, $1)
		  OR pr.approver_id = $4 OR pr.salesperson_id = $4
		  OR pr.lead_source_user_id = $4 OR pr.created_by = $4
		  OR EXISTS (SELECT 1 FROM project_members own
		             WHERE own.project_id = pr.id AND own.user_id = $4))
		  AND ($2::text = '' OR pr.status::text = $2)
		  AND (NOT $3 OR pr.lead_source_user_id = $4 OR pr.created_by = $4 OR pr.salesperson_id = $4
		       OR EXISTS (SELECT 1 FROM project_members m
		                  WHERE m.project_id = pr.id AND m.user_id = $4))
		  AND ($5::text = '' OR pr.customer_org_id::text = $5)
		  AND ($6::text = '' OR pr.stage_id::text = $6)
		  AND ( ($7::text = '' AND $8::text = '' AND $9::text = '')
		        OR pr.lead_source_user_id IN (SELECT id FROM scope_users)
		        OR pr.created_by IN (SELECT id FROM scope_users)
		        OR pr.salesperson_id IN (SELECT id FROM scope_users)
		        OR EXISTS (SELECT 1 FROM project_members pm
		                   WHERE pm.project_id = pr.id
		                     AND pm.user_id IN (SELECT id FROM scope_users)) )
		ORDER BY pr.created_at DESC LIMIT $10 OFFSET $11`,
		p.OrgID, q.Get("status"), restricted, p.UserID,
		q.Get("customer_org_id"), q.Get("stage_id"), userID, leadID, managerID,
		pg.Limit, pg.Offset)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []ProjectDTO{}
	for rows.Next() {
		var pr ProjectDTO
		if err := rows.Scan(&pr.ID, &pr.ClientID, &pr.ClientName, &pr.CustomerOrgID, &pr.CustomerName,
			&pr.Name, &pr.Description, &pr.TargetValue, &pr.StartDate, &pr.EndDate, &pr.TentativeCloseDate,
			&pr.LeadSourceID, &pr.LeadSourceName, &pr.Status, &pr.StageID, &pr.StageName, &pr.StagePct,
			&pr.StageOutcome, &pr.ClosedAmount, &pr.ProgressPct,
			&pr.OpportunityNumber, &pr.SegmentID, &pr.SegmentName, &pr.VerticalID, &pr.VerticalName,
			&pr.SalespersonID, &pr.SalespersonName,
			&pr.ApprovalStatus, &pr.ApprovalLevel, &pr.ApproverID, &pr.ApproverName, &pr.ApprovedAt,
			&pr.WorkflowStep, &pr.CustomFields); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, pr)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

type projectRequest struct {
	ClientID           *uuid.UUID      `json:"client_id"`       // legacy clients table
	CustomerOrgID      *uuid.UUID      `json:"customer_org_id"` // Sales customer picker
	Name               string          `json:"name"`
	Description        *string         `json:"description"`
	TargetValue        *float64        `json:"target_value"`
	StartDate          *string         `json:"start_date"` // YYYY-MM-DD
	EndDate            *string         `json:"end_date"`
	TentativeCloseDate *string         `json:"tentative_close_date"`
	Status             *string         `json:"status"`
	StageID            *uuid.UUID      `json:"stage_id"`
	LeadIDs            []uuid.UUID     `json:"lead_ids"`      // assign leads at creation
	CustomFields       *map[string]any `json:"custom_fields"` // nil = untouched
}

// CreateProject creates an opportunity. Any signed-in user may create one —
// the creator is recorded as the lead source. The customer is picked from
// the Sales customer master (customer_org_id).
func (h *Handler) CreateProject(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req projectRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Name == "" {
		services.Error(w, r, services.BadRequest("name is required"))
		return
	}
	if req.CustomerOrgID == nil && req.ClientID == nil {
		services.Error(w, r, services.BadRequest("customer_org_id (customer organization) is required"))
		return
	}
	if req.CustomerOrgID != nil {
		var validCustomer bool
		if err := h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM organizations
			WHERE id=$1 AND workspace_id=client_workspace_id($2) AND kind='customer')`, *req.CustomerOrgID, p.OrgID).Scan(&validCustomer); err != nil || !validCustomer {
			services.Error(w, r, services.BadRequest("customer_org_id must reference an external customer organization"))
			return
		}
	}
	var id uuid.UUID
	err := h.DB.QueryRow(r.Context(), `
		INSERT INTO projects (org_id, client_id, customer_org_id, name, description, target_value,
		                      start_date, end_date, tentative_close_date, stage_id,
		                      lead_source_user_id, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11) RETURNING id`,
		p.OrgID, req.ClientID, req.CustomerOrgID, req.Name, req.Description, req.TargetValue,
		req.StartDate, req.EndDate, req.TentativeCloseDate, req.StageID, p.UserID).Scan(&id)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	// Optionally assign leads at creation.
	for _, uid := range req.LeadIDs {
		_, _ = h.DB.Exec(r.Context(), `
			INSERT INTO project_members (project_id, user_id, org_id, role)
			SELECT $1, id, org_id, role FROM users
			WHERE id = $2 AND org_id = $3 AND role IN ('lead','marketing_user')
			ON CONFLICT DO NOTHING`, id, uid, p.OrgID)
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id})
}

// UpdateProject edits opportunity fields including status transitions.
func (h *Handler) UpdateProject(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req projectRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.StageID != nil {
		if err := validateStageTransition(r.Context(), h.DB, p.OrgID, p.UserID, services.IDFromPath(r, "id"), *req.StageID); err != nil {
			services.Error(w, r, err)
			return
		}
	}
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE projects SET
		  name = COALESCE(NULLIF($3,''), name),
		  customer_org_id = COALESCE($4, customer_org_id),
		  description = COALESCE($5, description),
		  target_value = COALESCE($6, target_value),
		  start_date = COALESCE($7, start_date),
		  end_date = COALESCE($8, end_date),
		  tentative_close_date = COALESCE($9, tentative_close_date),
		  status = COALESCE(NULLIF($10::text,'')::project_status, status),
		  stage_id = COALESCE($11, stage_id),
		  custom_fields = COALESCE($12, custom_fields),
		  updated_at = now()
		WHERE id = $1 AND org_id = $2
		  AND ($4::uuid IS NULL OR EXISTS(SELECT 1 FROM organizations co WHERE co.id=$4 AND co.workspace_id=client_workspace_id($2) AND co.kind='customer'))
		  AND ($11::uuid IS NULL OR EXISTS(SELECT 1 FROM stage_master sm WHERE sm.id=$11 AND sm.workspace_id=client_workspace_id($2) AND sm.is_active))`,
		services.IDFromPath(r, "id"), p.OrgID, req.Name, req.CustomerOrgID, req.Description,
		req.TargetValue, req.StartDate, req.EndDate, req.TentativeCloseDate, req.Status, req.StageID, req.CustomFields)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("opportunity not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// Assign adds leads/marketing users to an opportunity.
func (h *Handler) Assign(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	var req struct {
		UserIDs []uuid.UUID `json:"user_ids"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if len(req.UserIDs) == 0 {
		services.Error(w, r, services.BadRequest("user_ids is required"))
		return
	}
	added := 0
	// Insert each member with their current role (role copied from users table).
	for _, uid := range req.UserIDs {
		tag, err := h.DB.Exec(r.Context(), `
			INSERT INTO project_members (project_id, user_id, org_id, role)
			SELECT $1, id, org_id, role FROM users
			WHERE id = $2 AND org_id = $3 AND role IN ('lead','marketing_user')
			ON CONFLICT DO NOTHING`, projectID, uid, p.OrgID)
		if err != nil {
			services.Error(w, r, err)
			return
		}
		added += int(tag.RowsAffected())
	}
	services.JSON(w, http.StatusOK, map[string]any{"assigned": added})
}

// Members lists the users assigned to an opportunity.
func (h *Handler) Members(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	rows, err := h.DB.Query(r.Context(), `
		SELECT u.id, u.name, m.role::text
		FROM project_members m JOIN users u ON u.id = m.user_id
		WHERE m.project_id = $1 AND m.org_id = $2 ORDER BY u.name`,
		services.IDFromPath(r, "id"), p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id uuid.UUID
		var name, role string
		if err := rows.Scan(&id, &name, &role); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, map[string]any{"id": id, "name": name, "role": role})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}
