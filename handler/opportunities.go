// Package handler — opportunities.go: revamped opportunity create with
// generated opportunity number, value-based approval matrix, line items
// (qty x price driving the target value) and dynamic quotations.
package handler

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"project/services"
)

// Indian financial year label for a date: FY 2026-27 -> "2627".
func fyLabel(t time.Time) string {
	y := t.Year()
	if t.Month() < time.April {
		y--
	}
	return fmt.Sprintf("%02d%02d", y%100, (y+1)%100)
}

type salesApprovalBand struct {
	MaxAmount    *float64 `json:"max_amount"`
	ApproverType string   `json:"approver_type"`
	ApproverRef  string   `json:"approver_ref"`
	Label        string   `json:"label"`
	Level        string   `json:"level"` // legacy read fallback
}

func normalizeProjectBand(band salesApprovalBand) salesApprovalBand {
	if band.ApproverType == "" {
		band.ApproverType = band.Level
	}
	switch band.ApproverType {
	case "", "auto":
		band.ApproverType = "auto_approve"
	case "vertical_head":
		band.ApproverType, band.ApproverRef = "hierarchy_level", "manager"
	case "business_head":
		band.ApproverType, band.ApproverRef = "hierarchy_level", "director"
	}
	band.Level = ""
	return band
}

func (band salesApprovalBand) storageLevel() string {
	if band.ApproverType == "auto_approve" {
		return ""
	}
	if band.ApproverRef == "" {
		return band.ApproverType
	}
	return band.ApproverType + ":" + band.ApproverRef
}

func bandFromStorageLevel(level string) salesApprovalBand {
	parts := strings.SplitN(level, ":", 2)
	band := salesApprovalBand{ApproverType: parts[0]}
	if len(parts) == 2 {
		band.ApproverRef = parts[1]
	}
	return normalizeProjectBand(band)
}

// resolveApprover resolves a dynamic value-band approver in the caller's
// workspace. Missing people route to the requester's manager, then Super Admin.
func (h *Handler) resolveApprover(r *http.Request, q services.Querier, orgID uuid.UUID, band salesApprovalBand, segmentID, verticalID, creatorID, creatorManager *uuid.UUID) *uuid.UUID {
	pick := func(query string, args ...any) *uuid.UUID {
		var id uuid.UUID
		if err := q.QueryRow(r.Context(), query, args...).Scan(&id); err == nil {
			return &id
		}
		return nil
	}
	band = normalizeProjectBand(band)
	var id *uuid.UUID
	switch band.ApproverType {
	case "role":
		id = pick(`SELECT u.id FROM users u LEFT JOIN roles ro ON ro.id=u.role_id AND ro.workspace_id=u.workspace_id
			WHERE u.workspace_id=client_workspace_id($1) AND u.is_active
			  AND (ro.id::text=$2 OR ro.name=$2 OR ro.base_role::text=$2 OR u.role::text=$2)
			ORDER BY u.name LIMIT 1`, orgID, band.ApproverRef)
	case "person":
		id = pick(`SELECT id FROM users WHERE workspace_id=client_workspace_id($1)
			AND id::text=$2 AND is_active`, orgID, band.ApproverRef)
	case "reporting_manager":
		if creatorID != nil {
			id = pick(`SELECT manager.id FROM users owner JOIN users manager ON manager.id=owner.manager_id
				WHERE owner.id=$1 AND owner.workspace_id=client_workspace_id($2) AND manager.is_active`, *creatorID, orgID)
		}
	case "org_unit_manager":
		id = pick(`SELECT manager.id FROM user_unit_memberships m
			JOIN organization_units ou ON ou.id=m.unit_id AND ou.workspace_id=m.workspace_id AND ou.is_active
			JOIN users manager ON manager.id=ou.manager_id AND manager.is_active
			WHERE m.user_id=$1 AND m.workspace_id=client_workspace_id($2)
			  AND ($3='' OR ou.id::text=$3 OR ou.code=$3)
			  AND (m.valid_from IS NULL OR m.valid_from<=CURRENT_DATE)
			  AND (m.valid_to IS NULL OR m.valid_to>=CURRENT_DATE)
			ORDER BY m.is_primary DESC,ou.name LIMIT 1`, creatorID, orgID, band.ApproverRef)
	case "hierarchy_level":
		// The legacy value matrix maps vertical_head to manager and
		// business_head to director. Prefer the actual product owner before
		// falling back to a workspace hierarchy membership.
		productID := verticalID
		if band.ApproverRef == "director" {
			productID = segmentID
		}
		if productID != nil && (band.ApproverRef == "manager" || band.ApproverRef == "director") {
			id = pick(`SELECT u.id FROM product_master pm
				JOIN users u ON u.id=pm.head_user_id AND u.is_active
				JOIN organizations po ON po.id=pm.org_id AND po.workspace_id=client_workspace_id($2)
				WHERE pm.id=$1 AND pm.is_active`, *productID, orgID)
			if id == nil && band.ApproverRef == "manager" && segmentID != nil {
				id = pick(`SELECT u.id FROM product_master pm
					JOIN users u ON u.id=pm.head_user_id AND u.is_active
					JOIN organizations po ON po.id=pm.org_id AND po.workspace_id=client_workspace_id($2)
				WHERE pm.id=$1 AND pm.is_active`, *segmentID, orgID)
			}
		}
		if id == nil {
			id = pick(`SELECT u.id FROM user_unit_memberships m
				JOIN hierarchy_levels hl ON hl.id=m.level_id AND hl.workspace_id=m.workspace_id AND hl.is_active
				JOIN users u ON u.id=m.user_id AND u.is_active
				WHERE m.workspace_id=client_workspace_id($1) AND (hl.id::text=$2 OR hl.code=$2)
				  AND (m.valid_from IS NULL OR m.valid_from<=CURRENT_DATE)
				  AND (m.valid_to IS NULL OR m.valid_to>=CURRENT_DATE)
				ORDER BY m.is_primary DESC,u.name LIMIT 1`, orgID, band.ApproverRef)
		}
	}
	if id != nil && creatorID != nil && *id == *creatorID {
		id = nil // self-approval remains blocked by the decision endpoint.
	}
	if id != nil {
		return id
	}
	if creatorManager != nil {
		if valid := pick(`SELECT id FROM users WHERE id=$1 AND workspace_id=client_workspace_id($2) AND is_active`, *creatorManager, orgID); valid != nil && (creatorID == nil || *valid != *creatorID) {
			return valid
		}
	}
	return pick(`SELECT id FROM users WHERE workspace_id=client_workspace_id($1)
		AND role='super_admin' AND is_active ORDER BY created_at LIMIT 1`, orgID)
}

// approvalBand returns status, a stable descriptive level and the band rank.
// Legacy level-based matrices are normalized on every read.
func (h *Handler) approvalBand(r *http.Request, q services.Querier, orgID uuid.UUID, value float64) (status, level string, rank int) {
	bands := []salesApprovalBand{
		{MaxAmount: floatPointer(300000), Level: "auto"},
		{MaxAmount: floatPointer(500000), Level: "vertical_head"},
		{Level: "business_head"},
	}
	var raw *string
	if err := q.QueryRow(r.Context(), `SELECT value::text FROM org_settings
		WHERE org_id=$1 AND key='approval_matrix'`, orgID).Scan(&raw); err == nil && raw != nil {
		var configured []salesApprovalBand
		if json.Unmarshal([]byte(*raw), &configured) == nil && len(configured) > 0 {
			bands = configured
		}
	}
	for index := range bands {
		bands[index] = normalizeProjectBand(bands[index])
	}
	for i := 0; i < len(bands); i++ {
		for j := i + 1; j < len(bands); j++ {
			imax, jmax := math.Inf(1), math.Inf(1)
			if bands[i].MaxAmount != nil {
				imax = *bands[i].MaxAmount
			}
			if bands[j].MaxAmount != nil {
				jmax = *bands[j].MaxAmount
			}
			if jmax < imax {
				bands[i], bands[j] = bands[j], bands[i]
			}
		}
	}
	for index, band := range bands {
		if band.MaxAmount == nil || value <= *band.MaxAmount {
			if band.ApproverType == "auto_approve" {
				return "auto", "", index
			}
			return "pending", band.storageLevel(), index
		}
	}
	// Older configurations may contain only finite bands. Never leave a value
	// above the last limit without a valid approver: use a reporting-manager
	// catch-all until an administrator saves an explicit unlimited final band.
	catchAll := salesApprovalBand{ApproverType: "reporting_manager"}
	return "pending", catchAll.storageLevel(), len(bands)
}

func floatPointer(value float64) *float64 { return &value }

func (h *Handler) approvalLevelRank(r *http.Request, q services.Querier, orgID uuid.UUID, level string) int {
	if level == "" || level == "auto" {
		return 0
	}
	// Unknown historical levels retain their previous conservative ranking.
	legacy := map[string]int{"vertical_head": 1, "business_head": 2}
	if rank, ok := legacy[level]; ok {
		return rank
	}
	var raw *string
	if err := q.QueryRow(r.Context(), `SELECT value::text FROM org_settings
		WHERE org_id=$1 AND key='approval_matrix'`, orgID).Scan(&raw); err == nil && raw != nil {
		var bands []salesApprovalBand
		if json.Unmarshal([]byte(*raw), &bands) == nil {
			for index, band := range bands {
				if normalizeProjectBand(band).storageLevel() == level {
					return index
				}
			}
		}
	}
	return 0
}

type opportunityDefaults struct {
	Prefix       string `json:"prefix"`
	CompanyCode  string `json:"company_code"`
	DefaultStage string `json:"default_stage"`
	Currency     string `json:"currency"`
	AllowSupport bool   `json:"allow_support_salespeople"`
}

func numberPart(value, fallback string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	var b strings.Builder
	for _, r := range value {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

func (h *Handler) opportunityDefaults(r *http.Request, q services.Querier, orgID uuid.UUID) opportunityDefaults {
	cfg := opportunityDefaults{Prefix: "O", CompanyCode: "SA", Currency: "INR", AllowSupport: true}
	var raw *string
	if err := q.QueryRow(r.Context(), `SELECT value::text FROM org_settings WHERE org_id=$1 AND key='opportunity_defaults'`, orgID).Scan(&raw); err == nil && raw != nil {
		_ = json.Unmarshal([]byte(*raw), &cfg)
	}
	cfg.Prefix, cfg.CompanyCode = numberPart(cfg.Prefix, "O"), numberPart(cfg.CompanyCode, "SA")
	return cfg
}

// nextOppNumber uses client-configured prefix/company code and an atomic
// per-organization counter. Existing numeric suffixes are honored on first use.
func (h *Handler) nextOppNumber(r *http.Request, q services.Querier, orgID uuid.UUID, salespersonID *uuid.UUID, segmentName *string) (string, error) {
	emp := "000"
	if salespersonID != nil {
		var code *string
		_ = q.QueryRow(r.Context(),
			`SELECT employee_code FROM users WHERE id = $1 AND workspace_id=client_workspace_id($2)`, *salespersonID, orgID).Scan(&code)
		if code != nil && *code != "" {
			emp = numberPart(*code, "000")
		}
	}
	seg := "G"
	if segmentName != nil && *segmentName != "" {
		seg = numberPart(string([]rune(*segmentName)[0:1]), "G")
	}
	var configured *string
	if err := q.QueryRow(r.Context(), `SELECT allocate_number_series($1,'opportunity',$2)`,
		orgID, map[string]string{"employee_code": emp, "segment": seg}).Scan(&configured); err != nil {
		return "", err
	}
	if configured != nil {
		return *configured, nil
	}
	cfg := h.opportunityDefaults(r, q, orgID)
	prefix := fmt.Sprintf("%s-%s-%s-%s-%s-", cfg.Prefix, emp, fyLabel(time.Now()), cfg.CompanyCode, seg)
	var n int
	if err := q.QueryRow(r.Context(), `WITH existing AS (
		SELECT COALESCE(max((substring(opportunity_number from '([0-9]+)$'))::int),0)+2 AS start
		FROM projects WHERE org_id=$1 AND opportunity_number LIKE $3
	), upsert AS (
		INSERT INTO opportunity_number_counters(org_id,prefix,next_number)
		SELECT $1,$2,start FROM existing
		ON CONFLICT(org_id,prefix) DO UPDATE SET next_number=opportunity_number_counters.next_number+1,updated_at=now()
		RETURNING (next_number-1) AS next_number
	) SELECT next_number FROM upsert`, orgID, prefix, prefix+"%").Scan(&n); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%04d", prefix, n), nil
}

type createOppRequest struct {
	CustomerOrgID      *uuid.UUID  `json:"customer_org_id"`
	Name               string      `json:"name"`
	Description        *string     `json:"description"`
	SegmentID          *uuid.UUID  `json:"segment_id"`
	VerticalID         *uuid.UUID  `json:"vertical_id"`
	SalespersonID      *uuid.UUID  `json:"salesperson_id"` // main salesperson
	SupportIDs         []uuid.UUID `json:"support_ids"`    // up to two more salespeople
	TentativeCloseDate *string     `json:"tentative_close_date"`
	StageID            *uuid.UUID  `json:"stage_id"`
	InitialItems       []struct {
		ItemID    uuid.UUID `json:"item_id"`
		Qty       float64   `json:"qty"`
		UnitPrice float64   `json:"unit_price"`
	} `json:"items"`
	CustomFields *map[string]any `json:"custom_fields"`
}

type opportunityLine struct {
	itemID uuid.UUID
	qty    float64
	price  float64
}

type preparedOpportunity struct {
	request     createOppRequest
	lines       []opportunityLine
	total       float64
	target      *float64
	status      string
	level       string
	approverID  *uuid.UUID
	segmentName *string
}

type createOppResult struct {
	ID             uuid.UUID `json:"id"`
	Number         string    `json:"opportunity_number"`
	ApprovalStatus string    `json:"approval_status"`
	ApprovalLevel  string    `json:"approval_level"`
}

// prepareOpportunity is the single validation and approval-policy path used by
// direct creation and qualified-lead conversion. The querier may be a transaction.
func (h *Handler) prepareOpportunity(r *http.Request, q services.Querier, p services.Principal, req createOppRequest) (*preparedOpportunity, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return nil, services.BadRequest("name is required")
	}
	if req.CustomerOrgID == nil {
		return nil, services.BadRequest("external customer is required")
	}
	if req.SalespersonID == nil {
		return nil, services.BadRequest("assign a main salesperson")
	}
	var validCustomer bool
	if err := q.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM organizations
		WHERE id=$1 AND workspace_id=client_workspace_id($2) AND kind='customer')`, *req.CustomerOrgID, p.OrgID).Scan(&validCustomer); err != nil || !validCustomer {
		return nil, services.BadRequest("customer must reference an external customer organization in your workspace")
	}
	if req.StageID == nil {
		if configured := h.opportunityDefaults(r, q, p.OrgID).DefaultStage; configured != "" {
			if parsed, err := uuid.Parse(configured); err == nil {
				req.StageID = &parsed
			}
		}
	}
	if req.StageID != nil {
		var validStage bool
		if err := q.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM stage_master
			WHERE id=$1 AND workspace_id=client_workspace_id($2) AND is_active)`, *req.StageID, p.OrgID).Scan(&validStage); err != nil || !validStage {
			return nil, services.BadRequest("stage must be active and belong to your workspace")
		}
	}
	var segmentName *string
	if req.SegmentID != nil {
		var lvl int
		if err := q.QueryRow(r.Context(),
			`SELECT level, name FROM product_master WHERE id = $1 AND org_in_subtree(org_id, $2)`,
			*req.SegmentID, p.OrgID).Scan(&lvl, &segmentName); err != nil || lvl != 1 {
			return nil, services.BadRequest("segment must be a level-1 product master node")
		}
	}
	if req.VerticalID != nil {
		var lvl int
		if err := q.QueryRow(r.Context(),
			`SELECT level FROM product_master WHERE id = $1 AND org_in_subtree(org_id, $2)`,
			*req.VerticalID, p.OrgID).Scan(&lvl); err != nil || lvl != 2 {
			return nil, services.BadRequest("vertical must be a level-2 product master node")
		}
	}
	for _, uid := range append([]uuid.UUID{*req.SalespersonID}, req.SupportIDs...) {
		var ok bool
		if err := q.QueryRow(r.Context(), `
			SELECT EXISTS(SELECT 1 FROM users
			              WHERE id = $1 AND org_in_subtree(org_id, $2)
			                AND role IN ('marketing_user','employee') AND is_active)`,
			uid, p.OrgID).Scan(&ok); err != nil || !ok {
			return nil, services.BadRequest("salespeople must be active employees of your organization")
		}
	}

	prepared := &preparedOpportunity{request: req, lines: []opportunityLine{}, segmentName: segmentName}
	for _, it := range req.InitialItems {
		if it.Qty <= 0 || it.UnitPrice < 0 {
			return nil, services.BadRequest("item qty must be > 0 and price >= 0")
		}
		var lvl int
		if err := q.QueryRow(r.Context(),
			`SELECT level FROM product_master WHERE id = $1 AND org_in_subtree(org_id, $2)`,
			it.ItemID, p.OrgID).Scan(&lvl); err != nil || lvl != 4 {
			return nil, services.BadRequest("items must be level-4 product master entries")
		}
		prepared.lines = append(prepared.lines, opportunityLine{it.ItemID, it.Qty, it.UnitPrice})
		prepared.total += it.Qty * it.UnitPrice
	}
	prepared.status, prepared.level, _ = h.approvalBand(r, q, p.OrgID, prepared.total)
	var creatorManager *uuid.UUID
	_ = q.QueryRow(r.Context(), `SELECT manager_id FROM users WHERE id = $1`, p.UserID).Scan(&creatorManager)
	if prepared.status == "pending" {
		prepared.approverID = h.resolveApprover(r, q, p.OrgID, bandFromStorageLevel(prepared.level), req.SegmentID, req.VerticalID, &p.UserID, creatorManager)
		if prepared.approverID == nil {
			return nil, services.BadRequest("the selected approval rule has no available approver; configure an active Super Admin fallback")
		}
	}
	if len(prepared.lines) > 0 {
		prepared.target = &prepared.total
	}
	return prepared, nil
}

// insertOpportunity runs inside the caller's organization transaction so lead
// conversion can atomically connect all resulting records.
func (h *Handler) insertOpportunity(r *http.Request, q services.Querier, p services.Principal, prepared *preparedOpportunity, sourceLeadID *uuid.UUID) (*createOppResult, error) {
	req := prepared.request
	result := &createOppResult{ApprovalStatus: prepared.status, ApprovalLevel: prepared.level}
	oppNo, err := h.nextOppNumber(r, q, p.OrgID, req.SalespersonID, prepared.segmentName)
	if err != nil {
		return nil, err
	}
	result.Number = oppNo
	if err := q.QueryRow(r.Context(), `
		INSERT INTO projects (org_id, customer_org_id, name, description, target_value,
		                      segment_id, vertical_id, salesperson_id,
		                      tentative_close_date, stage_id, opportunity_number,
		                      approval_status, approval_level, approver_id, approved_at,
		                      lead_source_user_id, created_by, custom_fields, source_lead_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,
		        CASE WHEN $12 = 'auto' THEN now() ELSE NULL END, $15, $15, COALESCE($16,'{}'::jsonb),$17) RETURNING id`,
		p.OrgID, req.CustomerOrgID, req.Name, req.Description, prepared.target,
		req.SegmentID, req.VerticalID, req.SalespersonID,
		req.TentativeCloseDate, req.StageID, oppNo,
		prepared.status, nullIfEmpty(prepared.level), prepared.approverID, p.UserID, req.CustomFields, sourceLeadID).Scan(&result.ID); err != nil {
		return nil, err
	}
	if _, err := q.Exec(r.Context(), `INSERT INTO approval_history(workspace_id,org_id,entity_type,entity_id,step_order,step_label,actor_id,action,remarks)
		VALUES(client_workspace_id($1),$1,'opportunity',$2,0,'Opportunity created',$3,'submitted',$4)`, p.OrgID, result.ID, p.UserID, req.Description); err != nil {
		return nil, err
	}
	for _, ln := range prepared.lines {
		if _, err := q.Exec(r.Context(), `
			INSERT INTO opportunity_items (org_id, project_id, item_id, qty, unit_price)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT (project_id, item_id)
			DO UPDATE SET qty = EXCLUDED.qty, unit_price = EXCLUDED.unit_price, updated_at = now()`,
			p.OrgID, result.ID, ln.itemID, ln.qty, ln.price); err != nil {
			return nil, err
		}
	}
	for _, uid := range req.SupportIDs {
		if _, err := q.Exec(r.Context(), `
			INSERT INTO project_members (project_id, user_id, org_id, role)
			SELECT $1, id, org_id, role FROM users
			WHERE id = $2 AND org_in_subtree(org_id, $3)
			ON CONFLICT DO NOTHING`, result.ID, uid, p.OrgID); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (h *Handler) completeOpportunityCreation(r *http.Request, p services.Principal, prepared *preparedOpportunity, result *createOppResult) {
	if prepared.status == "pending" && prepared.approverID != nil {
		kind := "opportunity approval"
		if prepared.level == "business_head" {
			kind = "business head approval"
		}
		_, _ = h.DB.Exec(r.Context(), `
			INSERT INTO notifications (org_id, user_id, kind, title, body, link)
			VALUES ($1, $2, 'approval', $3, $4, $5)`,
			p.OrgID, *prepared.approverID,
			fmt.Sprintf("Opportunity %s awaits %s", result.Number, kind),
			fmt.Sprintf("%s — target value ₹%.2f", prepared.request.Name, prepared.total),
			fmt.Sprintf("/opportunities?highlight=%s", result.ID))
	}
	if prepared.status == "auto" {
		if _, routed := h.routeExtendedApproval(r, result.ID, p.OrgID, p.UserID); routed {
			result.ApprovalStatus, result.ApprovalLevel = "pending", "extended"
		}
	}
}

// CreateOpportunity preserves the existing direct-create API while sharing its
// complete implementation with qualified-lead conversion.
func (h *Handler) CreateOpportunity(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req createOppRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	var prepared *preparedOpportunity
	var result *createOppResult
	err := h.DB.OrgTx(r.Context(), p.OrgID, p.UserID, func(q services.Querier) error {
		var err error
		prepared, err = h.prepareOpportunity(r, q, p, req)
		if err != nil {
			return err
		}
		result, err = h.insertOpportunity(r, q, p, prepared, nil)
		return err
	})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	h.completeOpportunityCreation(r, p, prepared, result)
	services.JSON(w, http.StatusCreated, result)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ── Line items ─────────────────────────────────────────────────────────────

type oppItemDTO struct {
	ID        uuid.UUID `json:"id"`
	ItemID    uuid.UUID `json:"item_id"`
	ItemName  string    `json:"item_name"`
	ItemCode  *string   `json:"item_code"`
	BrandName *string   `json:"brand_name"`
	Qty       float64   `json:"qty"`
	UnitPrice float64   `json:"unit_price"`
	LineTotal float64   `json:"line_total"`
}

// ListOppItems returns the line items of an opportunity.
func (h *Handler) ListOppItems(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	items, err := h.oppItems(r, projectID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": items})
}

func (h *Handler) oppItems(r *http.Request, projectID string, orgID uuid.UUID) ([]oppItemDTO, error) {
	rows, err := h.DB.Query(r.Context(), `
		SELECT oi.id, oi.item_id, pm.name, pm.item_code,
		       (SELECT b.name FROM product_master b WHERE b.id = pm.parent_id),
		       oi.qty, oi.unit_price, oi.qty * oi.unit_price
		FROM opportunity_items oi
		JOIN product_master pm ON pm.id = oi.item_id
		WHERE oi.project_id = $1::uuid AND oi.org_id = $2
		ORDER BY pm.name`,
		projectID, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []oppItemDTO{}
	for rows.Next() {
		var it oppItemDTO
		if err := rows.Scan(&it.ID, &it.ItemID, &it.ItemName, &it.ItemCode,
			&it.BrandName, &it.Qty, &it.UnitPrice, &it.LineTotal); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}

// refreshOppTotal recomputes projects.target_value from the line items.
func (h *Handler) refreshOppTotal(r *http.Request, projectID string, orgID uuid.UUID) (float64, error) {
	var total float64
	err := h.DB.QueryRow(r.Context(), `
		UPDATE projects SET target_value = COALESCE((
			SELECT sum(qty * unit_price) FROM opportunity_items WHERE project_id = $1::uuid
		), 0), updated_at = now()
		WHERE id = $1::uuid AND org_id = $2
		RETURNING target_value`, projectID, orgID).Scan(&total)
	return total, err
}

// reassessApproval re-runs the value approval band after line items change.
// An approved opportunity is re-opened only when it enters a higher band.
// Unresolved approvers route to a manager or Super Admin, never to auto-approval.
func (h *Handler) reassessApproval(r *http.Request, projectID string, orgID uuid.UUID) {
	var total float64
	var curStatus, curLevel, oppNo, name string
	var segmentID, verticalID, creatorManager, curApprover *uuid.UUID
	var creatorID uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `
		SELECT target_value, approval_status, COALESCE(approval_level,''), approver_id,
		       segment_id, vertical_id, COALESCE(created_by,'00000000-0000-0000-0000-000000000000'), opportunity_number, name
		FROM projects WHERE id = $1::uuid AND org_id = $2`,
		projectID, orgID).Scan(&total, &curStatus, &curLevel, &curApprover,
		&segmentID, &verticalID, &creatorID, &oppNo, &name); err != nil {
		return
	}
	_ = h.DB.QueryRow(r.Context(),
		`SELECT manager_id FROM users WHERE id = $1`, creatorID).Scan(&creatorManager)

	status, level, newRank := h.approvalBand(r, h.DB, orgID, total)
	if curStatus == "approved" {
		// Value shrank or stayed within the approved band: leave it approved.
		if newRank <= h.approvalLevelRank(r, h.DB, orgID, curLevel) {
			return
		}
	}

	approverID := (*uuid.UUID)(nil)
	if status == "pending" {
		approverID = h.resolveApprover(r, h.DB, orgID, bandFromStorageLevel(level), segmentID, verticalID, &creatorID, creatorManager)
		if approverID == nil {
			return // preserve the previous state until a valid fallback exists.
		}
	}
	if curStatus != "approved" && curStatus == status && curLevel == level &&
		((curApprover == nil && approverID == nil) ||
			(curApprover != nil && approverID != nil && *curApprover == *approverID)) {
		return
	}
	approvedAt := any(nil)
	if status == "auto" {
		approvedAt = time.Now()
	}
	_, _ = h.DB.Exec(r.Context(), `
		UPDATE projects
		SET approval_status = $3, approval_level = NULLIF($4,''), approver_id = $5,
		    approved_at = COALESCE($6::timestamptz, CASE WHEN $3 = 'auto' THEN now() ELSE NULL END),
		    updated_at = now()
		WHERE id = $1::uuid AND org_id = $2`,
		projectID, orgID, status, level, approverID, approvedAt)

	if pid, err := uuid.Parse(projectID); err == nil {
		label := "auto-approved"
		if status == "pending" {
			label = fmt.Sprintf("awaits %s approval after value change", level)
		}
		h.logRemark(r, pid, orgID, creatorID,
			fmt.Sprintf("Value %s — ₹%.2f", label, total))
	}
	if status == "pending" && approverID != nil &&
		(curStatus != "pending" || curApprover == nil || *curApprover != *approverID || curLevel != level) {
		kind := "opportunity approval"
		if level == "business_head" {
			kind = "business head approval"
		}
		_, _ = h.DB.Exec(r.Context(), `
			INSERT INTO notifications (org_id, user_id, kind, title, body, link)
			VALUES ($1, $2, 'approval', $3, $4, $5)`,
			orgID, *approverID,
			fmt.Sprintf("Opportunity %s awaits %s", oppNo, kind),
			fmt.Sprintf("%s — target value ₹%.2f", name, total),
			fmt.Sprintf("/opportunities?highlight=%s", projectID))
	}
}

type upsertOppItemRequest struct {
	ItemID    uuid.UUID `json:"item_id"`
	Qty       float64   `json:"qty"`
	UnitPrice float64   `json:"unit_price"`
}

// AddOppItem adds a line item; the opportunity target value is refreshed.
func (h *Handler) AddOppItem(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	var req upsertOppItemRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Qty <= 0 || req.UnitPrice < 0 {
		services.Error(w, r, services.BadRequest("qty must be > 0 and price >= 0"))
		return
	}
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var lvl int
	if err := h.DB.QueryRow(r.Context(), `SELECT level FROM product_master pm
		WHERE pm.id=$1 AND EXISTS(SELECT 1 FROM organizations po
		  WHERE po.id=pm.org_id AND po.workspace_id=client_workspace_id($2))`,
		req.ItemID, orgID).Scan(&lvl); err != nil || lvl != 4 {
		services.Error(w, r, services.BadRequest("item must be a level-4 product master entry"))
		return
	}
	_, err = h.DB.Exec(r.Context(), `
		INSERT INTO opportunity_items (org_id,project_id,item_id,qty,unit_price)
		VALUES ($1,$2::uuid,$3,$4,$5) ON CONFLICT (project_id,item_id)
		DO UPDATE SET qty=EXCLUDED.qty,unit_price=EXCLUDED.unit_price,updated_at=now()`,
		orgID, projectID, req.ItemID, req.Qty, req.UnitPrice)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	total, err := h.refreshOppTotal(r, projectID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	h.reassessApproval(r, projectID, orgID)
	items, _ := h.oppItems(r, projectID, orgID)
	services.JSON(w, http.StatusOK, map[string]any{"data": items, "target_value": total})
}

// UpdateOppItem edits qty / unit price of a line item.
func (h *Handler) UpdateOppItem(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req upsertOppItemRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Qty <= 0 || req.UnitPrice < 0 {
		services.Error(w, r, services.BadRequest("qty must be > 0 and price >= 0"))
		return
	}
	itemID := services.IDFromPath(r, "id")
	var projectID string
	if err := h.DB.QueryRow(r.Context(), `SELECT oi.project_id::text FROM opportunity_items oi
		JOIN projects pr ON pr.id=oi.project_id
		JOIN organizations po ON po.id=pr.org_id AND po.workspace_id=client_workspace_id($2)
		WHERE oi.id=$1::uuid`, itemID, p.OrgID).Scan(&projectID); err != nil {
		services.Error(w, r, services.NotFound("item not found"))
		return
	}
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if _, err = h.DB.Exec(r.Context(), `UPDATE opportunity_items SET qty=$3,unit_price=$4,updated_at=now()
		WHERE id=$1::uuid AND org_id=$2`, itemID, orgID, req.Qty, req.UnitPrice); err != nil {
		services.Error(w, r, err)
		return
	}
	total, err := h.refreshOppTotal(r, projectID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	h.reassessApproval(r, projectID, orgID)
	items, _ := h.oppItems(r, projectID, orgID)
	services.JSON(w, http.StatusOK, map[string]any{"data": items, "target_value": total})
}

// DeleteOppItem removes a line item and refreshes the target value.
func (h *Handler) DeleteOppItem(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	itemID := services.IDFromPath(r, "id")
	var projectID string
	if err := h.DB.QueryRow(r.Context(), `SELECT oi.project_id::text FROM opportunity_items oi
		JOIN projects pr ON pr.id=oi.project_id
		JOIN organizations po ON po.id=pr.org_id AND po.workspace_id=client_workspace_id($2)
		WHERE oi.id=$1::uuid`, itemID, p.OrgID).Scan(&projectID); err != nil {
		services.Error(w, r, services.NotFound("item not found"))
		return
	}
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if _, err = h.DB.Exec(r.Context(), `DELETE FROM opportunity_items WHERE id=$1::uuid AND org_id=$2`, itemID, orgID); err != nil {
		services.Error(w, r, err)
		return
	}
	total, _ := h.refreshOppTotal(r, projectID, orgID)
	h.reassessApproval(r, projectID, orgID)
	services.JSON(w, http.StatusOK, map[string]any{"target_value": total})
}

// ── Approval queue ─────────────────────────────────────────────────────────

type oppApprovalDTO struct {
	ID                uuid.UUID `json:"id"`
	OpportunityNumber string    `json:"opportunity_number"`
	Name              string    `json:"name"`
	TargetValue       float64   `json:"target_value"`
	ApprovalLevel     string    `json:"approval_level"`
	RequesterName     *string   `json:"requester_name"`
	SalespersonName   *string   `json:"salesperson_name"`
	CreatedAt         time.Time `json:"created_at"`
}

// ListOppApprovals returns opportunities pending approval for the caller
// (admins see the whole org queue).
func (h *Handler) ListOppApprovals(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	all := p.Role == services.RoleSuperAdmin || p.Role == services.RoleHRAdmin || p.Role == services.RoleMD
	rows, err := h.DB.Query(r.Context(), `
		SELECT pr.id, pr.opportunity_number, pr.name, COALESCE(pr.target_value, 0),
		       pr.approval_level, cu.name, su.name, pr.created_at
		FROM projects pr
		JOIN organizations pro ON pro.id=pr.org_id AND pro.workspace_id=client_workspace_id($1)
		LEFT JOIN users cu ON cu.id = pr.created_by
		LEFT JOIN users su ON su.id = pr.salesperson_id
		WHERE pr.approval_status = 'pending'
		  AND (($2 AND org_in_subtree(pr.org_id,$1)) OR pr.approver_id = $3)
		  AND NOT EXISTS (SELECT 1 FROM workflow_instance wi WHERE wi.workspace_id=client_workspace_id(pr.org_id)
		    AND wi.subject='opportunity' AND wi.record_id=pr.id AND wi.state IN ('pending','sent_back','escalated'))
		ORDER BY pr.created_at`,
		p.OrgID, all, p.UserID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []oppApprovalDTO{}
	for rows.Next() {
		var a oppApprovalDTO
		if err := rows.Scan(&a.ID, &a.OpportunityNumber, &a.Name, &a.TargetValue,
			&a.ApprovalLevel, &a.RequesterName, &a.SalespersonName, &a.CreatedAt); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, a)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// DecideOppApproval approves or rejects a pending opportunity.
func (h *Handler) DecideOppApproval(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req struct {
		Decision string  `json:"decision"`
		Note     *string `json:"note"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Decision != "approved" && req.Decision != "rejected" {
		services.Error(w, r, services.BadRequest("decision must be approved or rejected"))
		return
	}
	projectID := services.IDFromPath(r, "id")
	var projectOrgID uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `SELECT pr.org_id FROM projects pr
		JOIN organizations po ON po.id=pr.org_id AND po.workspace_id=client_workspace_id($2)
		WHERE pr.id=$1::uuid`, projectID, p.OrgID).Scan(&projectOrgID); err != nil {
		services.Error(w, r, services.NotFound("opportunity not found in your workspace"))
		return
	}
	managed, err := centralWorkflowOpen(r.Context(), h.DB, projectOrgID, "opportunity", projectID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if managed {
		services.Error(w, r, services.Conflict("this opportunity is managed by the central approval inbox"))
		return
	}
	adminOverride := p.Role == services.RoleSuperAdmin || p.Role == services.RoleHRAdmin
	var oppNo, level string
	var owner uuid.UUID
	var currentStep int
	err = h.DB.QueryRow(r.Context(), `
		UPDATE projects SET
		  approval_status = $4::text,
		  approval_note   = $5,
		  approved_at     = now(),
		  updated_at      = now()
		WHERE id = $1::uuid AND org_id = $2 AND approval_status = 'pending'
		  AND (approver_id = $3 OR ($6 AND org_in_subtree(org_id,$7)))
		  AND (created_by IS NULL OR created_by <> $3 OR $6)
		RETURNING opportunity_number,COALESCE(created_by,'00000000-0000-0000-0000-000000000000'),workflow_step,COALESCE(approval_level,'')`,
		projectID, projectOrgID, p.UserID, req.Decision, req.Note,
		adminOverride, p.OrgID).Scan(&oppNo, &owner, &currentStep, &level)
	if err != nil {
		services.Error(w, r, services.NotFound("no pending approval for you on this opportunity (self-approval is blocked)"))
		return
	}
	if pid, perr := uuid.Parse(projectID); perr == nil {
		note := ""
		if req.Note != nil && *req.Note != "" {
			note = fmt.Sprintf(" — note: %s", *req.Note)
		}
		h.logRemark(r, pid, projectOrgID, p.UserID, fmt.Sprintf("Value approval %s by %s%s", req.Decision, p.Email, note))
		var label *string
		if currentStep > 0 {
			_ = h.DB.QueryRow(r.Context(), `SELECT label FROM workflow_rules WHERE org_id=$1 AND request_type='opportunity' AND step_order=$2`, projectOrgID, currentStep).Scan(&label)
		} else {
			valueLabel := "Value matrix: " + level
			label = &valueLabel
		}
		_, _ = h.DB.Exec(r.Context(), `INSERT INTO approval_history(workspace_id,org_id,entity_type,entity_id,step_order,step_label,actor_id,action,remarks)
			VALUES(client_workspace_id($1),$1,'opportunity',$2,$3,$4,$5,$6,$7)`, projectOrgID, pid, currentStep, label, p.UserID, req.Decision, req.Note)
		if req.Decision == "approved" {
			if nextEmail, handled := h.routeExtendedApproval(r, pid, projectOrgID, p.UserID); handled {
				h.logRemark(r, pid, projectOrgID, p.UserID, fmt.Sprintf("Routed to extended approval — %s", nextEmail))
				services.JSON(w, http.StatusOK, map[string]string{"status": "pending", "next_approver": nextEmail})
				return
			}
		}
	}
	var salesID *uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `SELECT salesperson_id FROM projects WHERE id = $1::uuid`, projectID).Scan(&salesID); err == nil && salesID != nil {
		_, _ = h.DB.Exec(r.Context(), `INSERT INTO notifications (org_id, user_id, kind, title, body, link)
			VALUES ($1, $2, 'approval', $3, $4, $5)`, projectOrgID, *salesID,
			fmt.Sprintf("Opportunity %s %s", oppNo, req.Decision), fmt.Sprintf("Decision by %s", p.Email),
			fmt.Sprintf("/opportunities?highlight=%s", projectID))
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": req.Decision})
}

// routeExtendedApproval advances monotonically to the next matching client
// rule. Missing/inactive approvers fall back to the client super admin.
func (h *Handler) routeExtendedApproval(r *http.Request, projectID, orgID, requesterID uuid.UUID) (string, bool) {
	// Value-band approval is deliberately complete before the central workflow.
	// No active central definition preserves the existing linear behavior.
	var centralRequester uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `SELECT COALESCE(salesperson_id,created_by,$3) FROM projects WHERE id=$1 AND org_id=$2`, projectID, orgID, requesterID).Scan(&centralRequester); err != nil {
		return "", false
	}
	central, err := startCentralWorkflow(r.Context(), h.DB, orgID, "opportunity", projectID, centralRequester)
	if err != nil {
		return "", false
	}
	if central {
		tag, err := h.DB.Exec(r.Context(), `UPDATE projects SET approval_status='pending',approval_level='extended',approver_id=NULL,
			workflow_step=0,approved_at=NULL,updated_at=now() WHERE id=$1 AND org_id=$2 AND approval_status IN ('auto','approved')`, projectID, orgID)
		if err == nil && tag.RowsAffected() == 1 {
			return "Central approval workflow", true
		}
		return "", false
	}
	var value float64
	var currentStep int
	var owner uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `SELECT COALESCE(target_value,0),workflow_step,COALESCE(salesperson_id,created_by,'00000000-0000-0000-0000-000000000000')
		FROM projects WHERE id=$1 AND org_id=$2`, projectID, orgID).Scan(&value, &currentStep, &owner); err != nil {
		return "", false
	}
	type rule struct {
		step         int
		approverType string
		user         *uuid.UUID
		role         *string
		unit         *uuid.UUID
	}
	var rl rule
	if err := h.DB.QueryRow(r.Context(), `SELECT step_order,approver_type,approver_user_id,approver_role,unit_id
		FROM workflow_rules WHERE org_id=$1 AND request_type='opportunity' AND is_active
		  AND step_order>$3 AND (min_amount IS NULL OR min_amount<=$2)
		ORDER BY step_order LIMIT 1`, orgID, value, currentStep).
		Scan(&rl.step, &rl.approverType, &rl.user, &rl.role, &rl.unit); err != nil {
		return "", false
	}
	var next uuid.UUID
	var email string
	var resolveErr error
	switch rl.approverType {
	case "user":
		if rl.user == nil {
			resolveErr = fmt.Errorf("workflow user step has no user reference")
			break
		}
		resolveErr = h.DB.QueryRow(r.Context(), `SELECT id,email::text FROM users
			WHERE id=$1 AND workspace_id=client_workspace_id($2) AND is_active`, *rl.user, orgID).Scan(&next, &email)
	case "role":
		if rl.role == nil || strings.TrimSpace(*rl.role) == "" {
			resolveErr = fmt.Errorf("workflow role step has no role reference")
			break
		}
		resolveErr = h.DB.QueryRow(r.Context(), `SELECT u.id,u.email::text FROM users u LEFT JOIN roles ro ON ro.id=u.role_id
			WHERE u.workspace_id=client_workspace_id($1) AND org_in_subtree(u.org_id,$1) AND u.is_active
			  AND (u.role::text=$2 OR ro.name=$2) ORDER BY u.created_at LIMIT 1`, orgID, *rl.role).Scan(&next, &email)
	case "manager":
		resolveErr = h.DB.QueryRow(r.Context(), `SELECT manager.id,manager.email::text FROM users owner
			JOIN users manager ON manager.id=owner.manager_id AND manager.is_active
			WHERE owner.id=$1 AND owner.workspace_id=client_workspace_id($2)`, owner, orgID).Scan(&next, &email)
	case "unit_manager":
		resolveErr = h.DB.QueryRow(r.Context(), `SELECT manager.id,manager.email::text FROM user_unit_memberships m
			JOIN organization_units ou ON ou.id=m.unit_id AND ou.is_active
			JOIN users manager ON manager.id=ou.manager_id AND manager.is_active
			WHERE m.user_id=$1 AND m.workspace_id=client_workspace_id($2)
			  AND ($3::uuid IS NULL OR ou.id=$3::uuid)
			  AND (m.valid_from IS NULL OR m.valid_from<=CURRENT_DATE)
			  AND (m.valid_to IS NULL OR m.valid_to>=CURRENT_DATE)
			ORDER BY ou.name LIMIT 1`, owner, orgID, rl.unit).Scan(&next, &email)
	default:
		resolveErr = fmt.Errorf("unsupported workflow approver type")
	}
	if resolveErr != nil {
		// Never auto-approve a configured step whose approver cannot be resolved.
		if err := h.DB.QueryRow(r.Context(), `SELECT id,email::text FROM users
			WHERE workspace_id=client_workspace_id($1) AND role='super_admin' AND is_active
			ORDER BY created_at LIMIT 1`, orgID).Scan(&next, &email); err != nil {
			return "", false
		}
	}
	tag, err := h.DB.Exec(r.Context(), `UPDATE projects SET approval_status='pending',approver_id=$3,
		approval_level='extended',approved_at=NULL,workflow_step=$4,updated_at=now()
		WHERE id=$1 AND org_id=$2 AND approval_status IN ('auto','approved')`, projectID, orgID, next, rl.step)
	if err != nil || tag.RowsAffected() == 0 {
		return "", false
	}
	var oppNo string
	_ = h.DB.QueryRow(r.Context(), `SELECT opportunity_number FROM projects WHERE id=$1`, projectID).Scan(&oppNo)
	_, _ = h.DB.Exec(r.Context(), `INSERT INTO notifications (org_id,user_id,kind,title,body,link)
		VALUES($1,$2,'approval',$3,$4,$5)`, orgID, next,
		fmt.Sprintf("Opportunity %s awaits workflow step %d", oppNo, rl.step),
		"A client-defined approval rule routed this opportunity to you.",
		fmt.Sprintf("/opportunities?highlight=%s", projectID))
	return email, true
}

// ── Remarks: chat-style opportunity history ────────────────────────────────

// ListRemarks returns the chat history of an opportunity (oldest first).
func (h *Handler) ListRemarks(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT r.id,r.body,r.created_at,u.id,u.name FROM opportunity_remarks r
		JOIN users u ON u.id=r.user_id WHERE r.project_id=$1::uuid AND r.org_id=$2
		ORDER BY r.created_at`, projectID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, userID uuid.UUID
		var body, userName string
		var createdAt time.Time
		if err := rows.Scan(&id, &body, &createdAt, &userID, &userName); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, map[string]any{"id": id, "body": body, "created_at": createdAt, "user_id": userID, "user_name": userName})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// AddRemark posts a chat message to the opportunity history.
func (h *Handler) AddRemark(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req struct {
		Body string `json:"body"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		services.Error(w, r, services.BadRequest("message cannot be empty"))
		return
	}
	projectID := services.IDFromPath(r, "id")
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var id uuid.UUID
	err = h.DB.QueryRow(r.Context(), `INSERT INTO opportunity_remarks (org_id,project_id,user_id,body)
		VALUES ($1,$2::uuid,$3,$4) RETURNING id`, orgID, projectID, p.UserID, body).Scan(&id)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id})
}

// logRemark is an internal helper that writes a system line into the
// opportunity chat (stage changes, approvals, quotes) so the history is
// complete in one place.
func (h *Handler) logRemark(r *http.Request, projectID uuid.UUID, orgID uuid.UUID, userID uuid.UUID, body string) {
	_, _ = h.DB.Exec(r.Context(), `
		INSERT INTO opportunity_remarks (org_id, project_id, user_id, body)
		VALUES ($1,$2,$3,$4)`, orgID, projectID, userID, body)
}

// ── Quotations ─────────────────────────────────────────────────────────────

// CreateQuotation snapshots the current items and selected template. Later
// template edits create a new template version but never alter this quotation.
func (h *Handler) CreateQuotation(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req struct {
		CustomFields map[string]any `json:"custom_fields"`
		TemplateID   *uuid.UUID     `json:"template_id"`
	}
	if r.ContentLength != 0 {
		if err := services.Decode(r, &req); err != nil {
			services.Error(w, r, err)
			return
		}
	}
	projectID := services.IDFromPath(r, "id")
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	template, err := h.resolveQuotationTemplate(r, orgID, p.UserID, req.TemplateID)
	if err != nil {
		services.Error(w, r, services.BadRequest("select an active quotation template"))
		return
	}
	snapshotRaw, _ := json.Marshal(QuotationTemplateSnapshot{Name: template.Name, Version: template.Version, Config: template.Config})
	items, err := h.oppItems(r, projectID, orgID)
	if err != nil || len(items) == 0 {
		services.Error(w, r, services.BadRequest("add at least one item before creating a quotation"))
		return
	}
	var oppNo string
	if err := h.DB.QueryRow(r.Context(), `SELECT opportunity_number FROM projects WHERE id=$1::uuid AND org_id=$2`, projectID, orgID).Scan(&oppNo); err != nil {
		services.Error(w, r, services.NotFound("opportunity not found"))
		return
	}
	total := 0.0
	for _, it := range items {
		total += it.LineTotal
	}
	var quoteNo string
	var id uuid.UUID
	err = h.DB.OrgTx(r.Context(), orgID, p.UserID, func(q services.Querier) error {
		var configured *string
		if err := q.QueryRow(r.Context(), `SELECT allocate_number_series($1,'quotation','{}'::jsonb)`, orgID).Scan(&configured); err != nil {
			return err
		}
		if configured != nil {
			quoteNo = *configured
		} else {
			if _, err := q.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, projectID); err != nil {
				return err
			}
			var rev int
			if err := q.QueryRow(r.Context(), `SELECT count(*) FROM quotations WHERE project_id=$1::uuid`, projectID).Scan(&rev); err != nil {
				return err
			}
			quoteNo = fmt.Sprintf("Q/%s/%02d", oppNo, rev+1)
		}
		if err := q.QueryRow(r.Context(), `INSERT INTO quotations
			(org_id,project_id,quote_number,total,created_by,custom_fields,template_id,template_snapshot)
			VALUES ($1,$2::uuid,$3,$4,$5,COALESCE($6,'{}'::jsonb),$7,$8::jsonb) RETURNING id`,
			orgID, projectID, quoteNo, total, p.UserID, req.CustomFields, template.ID, string(snapshotRaw)).Scan(&id); err != nil {
			return err
		}
		for _, it := range items {
			if _, err := q.Exec(r.Context(), `INSERT INTO quotation_items
				(quotation_id,item_id,item_name,item_code,qty,unit_price,line_total) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
				id, it.ItemID, it.ItemName, it.ItemCode, it.Qty, it.UnitPrice, it.LineTotal); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if pid, err := uuid.Parse(projectID); err == nil {
		h.logRemark(r, pid, orgID, p.UserID, fmt.Sprintf("Quotation %s created using %s v%d — ₹%.2f", quoteNo, template.Name, template.Version, total))
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id, "quote_number": quoteNo, "total": total, "template_id": template.ID})
}

// ListQuotations returns the quotations of an opportunity.
func (h *Handler) ListQuotations(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	rows, err := h.DB.Query(r.Context(), `SELECT q.id,q.quote_number,q.status,q.total,q.created_at,q.custom_fields,q.template_id,
		COALESCE(q.template_snapshot->>'name','Standard quotation') FROM quotations q
		WHERE q.project_id=$1::uuid AND q.org_id=$2 ORDER BY q.created_at DESC`, projectID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id uuid.UUID
		var no, status, templateName string
		var total float64
		var createdAt time.Time
		var customFields map[string]any
		var templateID *uuid.UUID
		if err := rows.Scan(&id, &no, &status, &total, &createdAt, &customFields, &templateID, &templateName); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, map[string]any{"id": id, "quote_number": no, "status": status, "total": total, "created_at": createdAt,
			"custom_fields": customFields, "template_id": templateID, "template_name": templateName})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// GetQuotation returns the same immutable document consumed by the PDF renderer.
func (h *Handler) GetQuotation(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	quotationID := services.IDFromPath(r, "id")
	orgID, err := accessibleQuotationOrg(r.Context(), h.DB, quotationID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	q, err := h.loadQuotationDocument(r, quotationID, orgID)
	if err != nil {
		if err.Error() == "quotation not found" {
			services.Error(w, r, services.NotFound("quotation not found"))
		} else {
			services.Error(w, r, err)
		}
		return
	}
	services.JSON(w, http.StatusOK, q)
}
