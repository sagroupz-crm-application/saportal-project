package handler

import (
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"

	"project/services"
)

var leadStatuses = map[string]bool{"new": true, "contacted": true, "qualified": true, "unqualified": true, "converted": true}
var leadRatings = map[string]bool{"cold": true, "warm": true, "hot": true}
var leadActivityKinds = map[string]bool{"note": true, "call": true, "email": true, "meeting": true, "follow_up": true}

type salesLead struct {
	ID                         uuid.UUID  `json:"id"`
	OrgID                      uuid.UUID  `json:"-"`
	CompanyName                string     `json:"company_name"`
	ContactName                *string    `json:"contact_name,omitempty"`
	JobTitle                   *string    `json:"job_title,omitempty"`
	Email                      *string    `json:"email,omitempty"`
	Phone                      *string    `json:"phone,omitempty"`
	Industry                   *string    `json:"industry,omitempty"`
	Source                     string     `json:"source"`
	Status                     string     `json:"status"`
	Rating                     string     `json:"rating"`
	Score                      int        `json:"score"`
	EstimatedValue             *float64   `json:"estimated_value,omitempty"`
	OwnerID                    *uuid.UUID `json:"owner_id,omitempty"`
	OwnerName                  *string    `json:"owner_name,omitempty"`
	NextFollowUpAt             *time.Time `json:"next_follow_up_at,omitempty"`
	Notes                      *string    `json:"notes,omitempty"`
	ConvertedCustomerOrgID     *uuid.UUID `json:"converted_customer_org_id,omitempty"`
	ConvertedCustomerName      *string    `json:"converted_customer_name,omitempty"`
	ConvertedProjectID         *uuid.UUID `json:"converted_project_id,omitempty"`
	ConvertedOpportunityNumber *string    `json:"converted_opportunity_number,omitempty"`
	ConvertedAt                *time.Time `json:"converted_at,omitempty"`
	CreatorName                *string    `json:"creator_name,omitempty"`
	CreatedAt                  time.Time  `json:"created_at"`
	UpdatedAt                  time.Time  `json:"updated_at"`
	ActivityCount              int        `json:"activity_count"`
	LastActivityAt             *time.Time `json:"last_activity_at,omitempty"`
}

const salesLeadSelect = `
	SELECT l.id,l.org_id,l.company_name,l.contact_name,l.job_title,l.email,l.phone,l.industry,
	       l.source,l.status,l.rating,l.score,l.estimated_value,l.owner_id,owner.name,
	       l.next_follow_up_at,l.notes,l.converted_customer_org_id,customer.name,
	       l.converted_project_id,project.opportunity_number,l.converted_at,creator.name,
	       l.created_at,l.updated_at,
	       (SELECT count(*) FROM lead_activities a WHERE a.lead_id=l.id),
	       (SELECT max(a.occurred_at) FROM lead_activities a WHERE a.lead_id=l.id)
	FROM sales_leads l
	LEFT JOIN users owner ON owner.id=l.owner_id
	LEFT JOIN users creator ON creator.id=l.created_by
	LEFT JOIN organizations customer ON customer.id=l.converted_customer_org_id
	LEFT JOIN projects project ON project.id=l.converted_project_id`

func scanSalesLead(scanner services.Row) (salesLead, error) {
	var lead salesLead
	err := scanner.Scan(&lead.ID, &lead.OrgID, &lead.CompanyName, &lead.ContactName, &lead.JobTitle,
		&lead.Email, &lead.Phone, &lead.Industry, &lead.Source, &lead.Status, &lead.Rating, &lead.Score,
		&lead.EstimatedValue, &lead.OwnerID, &lead.OwnerName, &lead.NextFollowUpAt, &lead.Notes,
		&lead.ConvertedCustomerOrgID, &lead.ConvertedCustomerName, &lead.ConvertedProjectID,
		&lead.ConvertedOpportunityNumber, &lead.ConvertedAt, &lead.CreatorName, &lead.CreatedAt,
		&lead.UpdatedAt, &lead.ActivityCount, &lead.LastActivityAt)
	return lead, err
}

func accessibleLeadOrg(r *http.Request, db services.Querier, leadID string, p services.Principal) (uuid.UUID, error) {
	var orgID uuid.UUID
	restricted := p.Role == services.RoleLead || p.Role.IsFieldStaff()
	err := db.QueryRow(r.Context(), `SELECT l.org_id FROM sales_leads l
		WHERE l.id=$1::uuid AND l.workspace_id=client_workspace_id($2)
		  AND (l.owner_id=$3 OR l.created_by=$3 OR (NOT $4 AND org_in_subtree(l.org_id,$2)))`,
		leadID, p.OrgID, p.UserID, restricted).Scan(&orgID)
	if err != nil {
		return uuid.Nil, services.NotFound("lead not found or not accessible")
	}
	return orgID, nil
}

func (h *Handler) loadLead(r *http.Request, q services.Querier, leadID string, orgID uuid.UUID) (salesLead, error) {
	lead, err := scanSalesLead(q.QueryRow(r.Context(), salesLeadSelect+` WHERE l.id=$1::uuid AND l.org_id=$2`, leadID, orgID))
	if err != nil {
		return salesLead{}, services.NotFound("lead not found")
	}
	return lead, nil
}

func cleanOptional(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func validLeadEmail(value *string) bool {
	if cleanOptional(value) == nil {
		return true
	}
	address, err := mail.ParseAddress(strings.TrimSpace(*value))
	return err == nil && address.Address == strings.TrimSpace(*value)
}

func validLeadOwner(r *http.Request, q services.Querier, orgID uuid.UUID, ownerID *uuid.UUID) bool {
	if ownerID == nil {
		return true
	}
	var valid bool
	err := q.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM users u
		WHERE u.id=$1 AND u.workspace_id=client_workspace_id($2) AND u.is_active
		  AND org_in_subtree(u.org_id,$2))`, *ownerID, orgID).Scan(&valid)
	return err == nil && valid
}

func parseLeadTime(value *string) (*time.Time, error) {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(*value))
	if err != nil {
		return nil, services.BadRequest("follow-up time must be an ISO-8601 date and time")
	}
	return &parsed, nil
}

type leadRequest struct {
	CompanyName    string     `json:"company_name"`
	ContactName    *string    `json:"contact_name"`
	JobTitle       *string    `json:"job_title"`
	Email          *string    `json:"email"`
	Phone          *string    `json:"phone"`
	Industry       *string    `json:"industry"`
	Source         string     `json:"source"`
	Status         string     `json:"status"`
	Rating         string     `json:"rating"`
	Score          int        `json:"score"`
	EstimatedValue *float64   `json:"estimated_value"`
	OwnerID        *uuid.UUID `json:"owner_id"`
	NextFollowUpAt *string    `json:"next_follow_up_at"`
	Notes          *string    `json:"notes"`
}

func normalizeLeadRequest(req *leadRequest) error {
	req.CompanyName = strings.TrimSpace(req.CompanyName)
	req.Source = strings.TrimSpace(req.Source)
	req.Status = strings.TrimSpace(req.Status)
	req.Rating = strings.TrimSpace(req.Rating)
	if req.CompanyName == "" {
		return services.BadRequest("company name is required")
	}
	if req.Source == "" {
		req.Source = "manual"
	}
	if req.Status == "" {
		req.Status = "new"
	}
	if req.Rating == "" {
		req.Rating = "warm"
	}
	if !leadStatuses[req.Status] || req.Status == "converted" {
		return services.BadRequest("status must be new, contacted, qualified or unqualified")
	}
	if !leadRatings[req.Rating] {
		return services.BadRequest("rating must be cold, warm or hot")
	}
	if req.Score < 0 || req.Score > 100 {
		return services.BadRequest("score must be between 0 and 100")
	}
	if req.EstimatedValue != nil && *req.EstimatedValue < 0 {
		return services.BadRequest("estimated value cannot be negative")
	}
	if !validLeadEmail(req.Email) {
		return services.BadRequest("enter a valid email address")
	}
	return nil
}

// ListLeads returns workspace-isolated leads with participant scoping and compact filters.
func (h *Handler) ListLeads(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	pg := services.ParsePage(r)
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "" && !leadStatuses[status] {
		services.Error(w, r, services.BadRequest("unknown lead status"))
		return
	}
	owner := strings.TrimSpace(r.URL.Query().Get("owner_id"))
	if owner != "" {
		if _, err := uuid.Parse(owner); err != nil {
			services.Error(w, r, services.BadRequest("owner_id must be a valid user ID"))
			return
		}
	}
	restricted := p.Role == services.RoleLead || p.Role.IsFieldStaff()
	rows, err := h.DB.Query(r.Context(), salesLeadSelect+`
		WHERE l.workspace_id=client_workspace_id($1)
		  AND (l.owner_id=$2 OR l.created_by=$2 OR (NOT $3 AND org_in_subtree(l.org_id,$1)))
		  AND ($4='' OR l.status=$4)
		  AND ($5='' OR l.owner_id=$5::uuid)
		  AND ($6='' OR l.source=$6)
		  AND ($7='' OR l.company_name ILIKE '%'||$7||'%' OR l.contact_name ILIKE '%'||$7||'%'
		       OR l.email ILIKE '%'||$7||'%' OR l.phone ILIKE '%'||$7||'%')
		  AND ($8='' OR ($8='overdue' AND l.next_follow_up_at<now() AND l.status NOT IN ('converted','unqualified')))
		ORDER BY CASE WHEN l.next_follow_up_at IS NULL THEN 1 ELSE 0 END,l.next_follow_up_at,l.updated_at DESC
		LIMIT $9 OFFSET $10`, p.OrgID, p.UserID, restricted, status, owner,
		strings.TrimSpace(r.URL.Query().Get("source")), strings.TrimSpace(r.URL.Query().Get("q")),
		strings.TrimSpace(r.URL.Query().Get("follow_up")), pg.Limit, pg.Offset)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []salesLead{}
	for rows.Next() {
		lead, err := scanSalesLead(rows)
		if err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, lead)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// CreateLead captures a lead and starts its immutable activity history.
func (h *Handler) CreateLead(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req leadRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if err := normalizeLeadRequest(&req); err != nil {
		services.Error(w, r, err)
		return
	}
	followUp, err := parseLeadTime(req.NextFollowUpAt)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if req.OwnerID == nil {
		req.OwnerID = &p.UserID
	}
	if !validLeadOwner(r, h.DB, p.OrgID, req.OwnerID) {
		services.Error(w, r, services.BadRequest("owner must be an active user in your organization"))
		return
	}
	var id uuid.UUID
	err = h.DB.OrgTx(r.Context(), p.OrgID, p.UserID, func(q services.Querier) error {
		if err := q.QueryRow(r.Context(), `INSERT INTO sales_leads
			(workspace_id,org_id,company_name,contact_name,job_title,email,phone,industry,source,status,rating,score,
			 estimated_value,owner_id,next_follow_up_at,notes,created_by,updated_by)
			VALUES (client_workspace_id($1),$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$16) RETURNING id`,
			p.OrgID, req.CompanyName, cleanOptional(req.ContactName), cleanOptional(req.JobTitle), cleanOptional(req.Email),
			cleanOptional(req.Phone), cleanOptional(req.Industry), req.Source, req.Status, req.Rating, req.Score,
			req.EstimatedValue, req.OwnerID, followUp, cleanOptional(req.Notes), p.UserID).Scan(&id); err != nil {
			return err
		}
		_, err := q.Exec(r.Context(), `INSERT INTO lead_activities(workspace_id,org_id,lead_id,kind,body,created_by)
			VALUES(client_workspace_id($1),$1,$2,'system',$3,$4)`, p.OrgID, id,
			fmt.Sprintf("Lead captured from %s with %s status.", req.Source, req.Status), p.UserID)
		return err
	})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if req.OwnerID != nil && *req.OwnerID != p.UserID {
		_, _ = h.DB.Exec(r.Context(), `INSERT INTO notifications(org_id,user_id,kind,title,body,link)
			VALUES($1,$2,'approval',$3,$4,$5)`, p.OrgID, *req.OwnerID, "New lead assigned to you",
			req.CompanyName+" is ready for qualification.", "/leads?highlight="+id.String())
	}
	lead, _ := h.loadLead(r, h.DB, id.String(), p.OrgID)
	services.JSON(w, http.StatusCreated, map[string]any{"data": lead})
}

// GetLead returns the complete lead and its chronological activity timeline.
func (h *Handler) GetLead(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	leadID := services.IDFromPath(r, "id")
	orgID, err := accessibleLeadOrg(r, h.DB, leadID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	lead, err := h.loadLead(r, h.DB, leadID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	activities, err := h.listLeadActivities(r, leadID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": lead, "activities": activities})
}

type leadActivity struct {
	ID             uuid.UUID  `json:"id"`
	Kind           string     `json:"kind"`
	Body           string     `json:"body"`
	OccurredAt     time.Time  `json:"occurred_at"`
	NextFollowUpAt *time.Time `json:"next_follow_up_at,omitempty"`
	CreatorName    *string    `json:"creator_name,omitempty"`
}

func (h *Handler) listLeadActivities(r *http.Request, leadID string, orgID uuid.UUID) ([]leadActivity, error) {
	rows, err := h.DB.Query(r.Context(), `SELECT a.id,a.kind,a.body,a.occurred_at,a.next_follow_up_at,u.name
		FROM lead_activities a LEFT JOIN users u ON u.id=a.created_by
		WHERE a.lead_id=$1::uuid AND a.org_id=$2 ORDER BY a.occurred_at DESC,a.created_at DESC`, leadID, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []leadActivity{}
	for rows.Next() {
		var activity leadActivity
		if err := rows.Scan(&activity.ID, &activity.Kind, &activity.Body, &activity.OccurredAt, &activity.NextFollowUpAt, &activity.CreatorName); err != nil {
			return nil, err
		}
		out = append(out, activity)
	}
	return out, nil
}

type leadPatch struct {
	CompanyName    *string  `json:"company_name"`
	ContactName    *string  `json:"contact_name"`
	JobTitle       *string  `json:"job_title"`
	Email          *string  `json:"email"`
	Phone          *string  `json:"phone"`
	Industry       *string  `json:"industry"`
	Source         *string  `json:"source"`
	Status         *string  `json:"status"`
	Rating         *string  `json:"rating"`
	Score          *int     `json:"score"`
	EstimatedValue *float64 `json:"estimated_value"`
	OwnerID        *string  `json:"owner_id"`
	NextFollowUpAt *string  `json:"next_follow_up_at"`
	Notes          *string  `json:"notes"`
}

// UpdateLead edits qualification, assignment and scheduling without allowing a
// caller to forge conversion references through the generic patch endpoint.
func (h *Handler) UpdateLead(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	leadID := services.IDFromPath(r, "id")
	orgID, err := accessibleLeadOrg(r, h.DB, leadID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	current, err := h.loadLead(r, h.DB, leadID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if current.Status == "converted" {
		services.Error(w, r, services.Conflict("converted leads are read-only"))
		return
	}
	var req leadPatch
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Status != nil && (!leadStatuses[*req.Status] || *req.Status == "converted") {
		services.Error(w, r, services.BadRequest("status must be new, contacted, qualified or unqualified"))
		return
	}
	if req.Rating != nil && !leadRatings[*req.Rating] {
		services.Error(w, r, services.BadRequest("rating must be cold, warm or hot"))
		return
	}
	if req.Score != nil && (*req.Score < 0 || *req.Score > 100) {
		services.Error(w, r, services.BadRequest("score must be between 0 and 100"))
		return
	}
	if req.EstimatedValue != nil && *req.EstimatedValue < 0 {
		services.Error(w, r, services.BadRequest("estimated value cannot be negative"))
		return
	}
	if !validLeadEmail(req.Email) {
		services.Error(w, r, services.BadRequest("enter a valid email address"))
		return
	}
	var ownerID *uuid.UUID
	if req.OwnerID != nil && strings.TrimSpace(*req.OwnerID) != "" {
		parsed, err := uuid.Parse(*req.OwnerID)
		if err != nil {
			services.Error(w, r, services.BadRequest("owner_id must be a valid user ID"))
			return
		}
		ownerID = &parsed
		if !validLeadOwner(r, h.DB, orgID, ownerID) {
			services.Error(w, r, services.BadRequest("owner must be an active user in your organization"))
			return
		}
	}
	followUp, err := parseLeadTime(req.NextFollowUpAt)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	err = h.DB.OrgTx(r.Context(), orgID, p.UserID, func(q services.Querier) error {
		tag, err := q.Exec(r.Context(), `UPDATE sales_leads SET
			company_name=COALESCE(NULLIF($3,''),company_name),
			contact_name=CASE WHEN $4::text IS NULL THEN contact_name ELSE NULLIF($4,'') END,
			job_title=CASE WHEN $5::text IS NULL THEN job_title ELSE NULLIF($5,'') END,
			email=CASE WHEN $6::text IS NULL THEN email ELSE NULLIF($6,'') END,
			phone=CASE WHEN $7::text IS NULL THEN phone ELSE NULLIF($7,'') END,
			industry=CASE WHEN $8::text IS NULL THEN industry ELSE NULLIF($8,'') END,
			source=COALESCE(NULLIF($9,''),source),status=COALESCE($10,status),rating=COALESCE($11,rating),
			score=COALESCE($12,score),estimated_value=COALESCE($13,estimated_value),owner_id=COALESCE($14,owner_id),
			next_follow_up_at=CASE WHEN $15::text IS NULL THEN next_follow_up_at WHEN $15='' THEN NULL ELSE $16::timestamptz END,
			notes=CASE WHEN $17::text IS NULL THEN notes ELSE NULLIF($17,'') END,updated_by=$18,updated_at=now()
			WHERE id=$1::uuid AND org_id=$2 AND status<>'converted'`, leadID, orgID, req.CompanyName,
			req.ContactName, req.JobTitle, req.Email, req.Phone, req.Industry, req.Source, req.Status, req.Rating,
			req.Score, req.EstimatedValue, ownerID, req.NextFollowUpAt, followUp, req.Notes, p.UserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return services.Conflict("lead was converted or no longer exists")
		}
		if req.Status != nil && *req.Status != current.Status {
			if _, err := q.Exec(r.Context(), `INSERT INTO lead_activities(workspace_id,org_id,lead_id,kind,body,created_by)
				VALUES(client_workspace_id($1),$1,$2,'status',$3,$4)`, orgID, leadID,
				fmt.Sprintf("Status changed from %s to %s.", current.Status, *req.Status), p.UserID); err != nil {
				return err
			}
		}
		if ownerID != nil && (current.OwnerID == nil || *ownerID != *current.OwnerID) {
			if _, err := q.Exec(r.Context(), `INSERT INTO lead_activities(workspace_id,org_id,lead_id,kind,body,created_by)
				VALUES(client_workspace_id($1),$1,$2,'assignment',$3,$4)`, orgID, leadID,
				fmt.Sprintf("Lead assigned by %s.", p.Email), p.UserID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if ownerID != nil && *ownerID != p.UserID {
		_, _ = h.DB.Exec(r.Context(), `INSERT INTO notifications(org_id,user_id,kind,title,body,link)
			VALUES($1,$2,'approval',$3,$4,$5)`, orgID, *ownerID, "Lead assigned to you",
			current.CompanyName+" requires your follow-up.", "/leads?highlight="+leadID)
	}
	updated, _ := h.loadLead(r, h.DB, leadID, orgID)
	services.JSON(w, http.StatusOK, map[string]any{"data": updated})
}

// AddLeadActivity records a call, email, meeting, note or follow-up and advances
// a new lead to contacted when outreach is completed.
func (h *Handler) AddLeadActivity(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	leadID := services.IDFromPath(r, "id")
	orgID, err := accessibleLeadOrg(r, h.DB, leadID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var req struct {
		Kind           string  `json:"kind"`
		Body           string  `json:"body"`
		OccurredAt     *string `json:"occurred_at"`
		NextFollowUpAt *string `json:"next_follow_up_at"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	req.Kind = strings.TrimSpace(req.Kind)
	req.Body = strings.TrimSpace(req.Body)
	if !leadActivityKinds[req.Kind] {
		services.Error(w, r, services.BadRequest("activity must be a note, call, email, meeting or follow_up"))
		return
	}
	if req.Body == "" {
		services.Error(w, r, services.BadRequest("activity details are required"))
		return
	}
	occurredAt, err := parseLeadTime(req.OccurredAt)
	if err != nil {
		services.Error(w, r, services.BadRequest("activity time must be an ISO-8601 date and time"))
		return
	}
	followUp, err := parseLeadTime(req.NextFollowUpAt)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var id uuid.UUID
	err = h.DB.OrgTx(r.Context(), orgID, p.UserID, func(q services.Querier) error {
		if err := q.QueryRow(r.Context(), `INSERT INTO lead_activities
			(workspace_id,org_id,lead_id,kind,body,occurred_at,next_follow_up_at,created_by)
			VALUES(client_workspace_id($1),$1,$2,$3,$4,COALESCE($5,now()),$6,$7) RETURNING id`,
			orgID, leadID, req.Kind, req.Body, occurredAt, followUp, p.UserID).Scan(&id); err != nil {
			return err
		}
		tag, err := q.Exec(r.Context(), `UPDATE sales_leads SET
			next_follow_up_at=COALESCE($3,next_follow_up_at),
			status=CASE WHEN status='new' AND $4 IN ('call','email','meeting','follow_up') THEN 'contacted' ELSE status END,
			updated_by=$5,updated_at=now() WHERE id=$1::uuid AND org_id=$2 AND status<>'converted'`, leadID, orgID, followUp, req.Kind, p.UserID)
		if err == nil && tag.RowsAffected() == 0 {
			return services.Conflict("converted leads are read-only")
		}
		return err
	})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	lead, _ := h.loadLead(r, h.DB, leadID, orgID)
	activities, _ := h.listLeadActivities(r, leadID, orgID)
	services.JSON(w, http.StatusCreated, map[string]any{"id": id, "data": lead, "activities": activities})
}

type leadConversionResponse struct {
	LeadID            uuid.UUID `json:"lead_id"`
	CustomerOrgID     uuid.UUID `json:"customer_org_id"`
	ProjectID         uuid.UUID `json:"project_id"`
	OpportunityNumber string    `json:"opportunity_number"`
	ApprovalStatus    string    `json:"approval_status"`
	ApprovalLevel     string    `json:"approval_level,omitempty"`
	AlreadyConverted  bool      `json:"already_converted"`
}

// ConvertLead atomically creates/reuses the customer, creates a validated
// opportunity, copies the primary contact and marks the qualified lead converted.
func (h *Handler) ConvertLead(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	leadID := services.IDFromPath(r, "id")
	orgID, err := accessibleLeadOrg(r, h.DB, leadID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	lead, err := h.loadLead(r, h.DB, leadID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if lead.Status == "converted" && lead.ConvertedCustomerOrgID != nil && lead.ConvertedProjectID != nil {
		response := leadConversionResponse{LeadID: lead.ID, CustomerOrgID: *lead.ConvertedCustomerOrgID,
			ProjectID: *lead.ConvertedProjectID, OpportunityNumber: stringValue(lead.ConvertedOpportunityNumber), AlreadyConverted: true}
		if err := h.DB.QueryRow(r.Context(), `SELECT opportunity_number,approval_status,COALESCE(approval_level,'')
			FROM projects WHERE id=$1 AND org_id=$2`, *lead.ConvertedProjectID, orgID).
			Scan(&response.OpportunityNumber, &response.ApprovalStatus, &response.ApprovalLevel); err != nil {
			services.Error(w, r, err)
			return
		}
		services.JSON(w, http.StatusOK, response)
		return
	}
	var req createOppRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = lead.CompanyName + " — New opportunity"
	}
	if req.Description == nil {
		req.Description = lead.Notes
	}
	if req.SalespersonID == nil {
		req.SalespersonID = lead.OwnerID
	}
	scoped := p
	scoped.OrgID = orgID
	response := leadConversionResponse{LeadID: lead.ID}
	var prepared *preparedOpportunity
	var created *createOppResult
	err = h.DB.OrgTx(r.Context(), orgID, p.UserID, func(q services.Querier) error {
		var status string
		var customerID, projectID *uuid.UUID
		if err := q.QueryRow(r.Context(), `SELECT status,converted_customer_org_id,converted_project_id
			FROM sales_leads WHERE id=$1::uuid AND org_id=$2 FOR UPDATE`, leadID, orgID).Scan(&status, &customerID, &projectID); err != nil {
			return err
		}
		if status == "converted" && customerID != nil && projectID != nil {
			response.CustomerOrgID, response.ProjectID = *customerID, *projectID
			response.AlreadyConverted = true
			_ = q.QueryRow(r.Context(), `SELECT opportunity_number,approval_status,COALESCE(approval_level,'')
				FROM projects WHERE id=$1 AND org_id=$2`, *projectID, orgID).Scan(&response.OpportunityNumber, &response.ApprovalStatus, &response.ApprovalLevel)
			return nil
		}
		if status != "qualified" {
			return services.Conflict("qualify the lead before converting it")
		}
		if req.CustomerOrgID == nil {
			if err := q.QueryRow(r.Context(), `SELECT COALESCE((SELECT id FROM organizations
				WHERE workspace_id=client_workspace_id($1) AND kind='customer' AND lower(name)=lower($2)
				ORDER BY created_at LIMIT 1),'00000000-0000-0000-0000-000000000000')`, orgID, lead.CompanyName).Scan(&customerID); err != nil {
				return err
			}
			if customerID == nil || *customerID == uuid.Nil {
				var newID uuid.UUID
				settings := map[string]any{"source_lead_id": leadID, "contact_person": cleanOptional(lead.ContactName),
					"email": cleanOptional(lead.Email), "phone": cleanOptional(lead.Phone), "industry": cleanOptional(lead.Industry)}
				if err := q.QueryRow(r.Context(), `INSERT INTO organizations(workspace_id,name,kind,settings,status)
					VALUES(client_workspace_id($1),$2,'customer',$3,'active') RETURNING id`, orgID, lead.CompanyName, settings).Scan(&newID); err != nil {
					return err
				}
				customerID = &newID
			}
			req.CustomerOrgID = customerID
		}
		var err error
		prepared, err = h.prepareOpportunity(r, q, scoped, req)
		if err != nil {
			return err
		}
		created, err = h.insertOpportunity(r, q, scoped, prepared, &lead.ID)
		if err != nil {
			return err
		}
		if cleanOptional(lead.ContactName) != nil {
			if _, err := q.Exec(r.Context(), `INSERT INTO opportunity_contacts(org_id,project_id,name,email,mobile,role,created_by)
				VALUES($1,$2,$3,$4,$5,$6,$7)`, orgID, created.ID, cleanOptional(lead.ContactName),
				cleanOptional(lead.Email), cleanOptional(lead.Phone), cleanOptional(lead.JobTitle), p.UserID); err != nil {
				return err
			}
		}
		if _, err := q.Exec(r.Context(), `UPDATE sales_leads SET status='converted',converted_customer_org_id=$3,
			converted_project_id=$4,converted_at=now(),converted_by=$5,next_follow_up_at=NULL,updated_by=$5,updated_at=now()
			WHERE id=$1::uuid AND org_id=$2`, leadID, orgID, req.CustomerOrgID, created.ID, p.UserID); err != nil {
			return err
		}
		if _, err := q.Exec(r.Context(), `INSERT INTO lead_activities(workspace_id,org_id,lead_id,kind,body,created_by)
			VALUES(client_workspace_id($1),$1,$2,'conversion',$3,$4)`, orgID, leadID,
			"Converted to opportunity "+created.Number+".", p.UserID); err != nil {
			return err
		}
		response.CustomerOrgID, response.ProjectID = *req.CustomerOrgID, created.ID
		response.OpportunityNumber, response.ApprovalStatus, response.ApprovalLevel = created.Number, created.ApprovalStatus, created.ApprovalLevel
		return nil
	})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if !response.AlreadyConverted {
		h.completeOpportunityCreation(r, scoped, prepared, created)
		response.ApprovalStatus, response.ApprovalLevel = created.ApprovalStatus, created.ApprovalLevel
		if lead.OwnerID != nil && *lead.OwnerID != p.UserID {
			_, _ = h.DB.Exec(r.Context(), `INSERT INTO notifications(org_id,user_id,kind,title,body,link)
				VALUES($1,$2,'approval',$3,$4,$5)`, orgID, *lead.OwnerID, "Lead converted",
				lead.CompanyName+" became opportunity "+created.Number+".", "/opportunities?highlight="+created.ID.String())
		}
		services.JSON(w, http.StatusCreated, response)
		return
	}
	services.JSON(w, http.StatusOK, response)
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
