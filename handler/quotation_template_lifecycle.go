package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"project/services"
)

// QuotationTemplateVersion is an immutable content revision. Lifecycle changes
// intentionally do not create revisions because they do not alter the document.
type QuotationTemplateVersion struct {
	ID          uuid.UUID               `json:"id"`
	TemplateID  uuid.UUID               `json:"template_id"`
	Version     int                     `json:"version"`
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Config      QuotationTemplateConfig `json:"config"`
	CreatedBy   *uuid.UUID              `json:"created_by"`
	CreatorName string                  `json:"creator_name"`
	CreatedAt   time.Time               `json:"created_at"`
}

func quotationTemplateID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(services.IDFromPath(r, "id"))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, services.BadRequest("invalid quotation template id")
	}
	return id, nil
}

func (h *Handler) quotationTemplateForRequest(r *http.Request, orgID uuid.UUID) (QuotationTemplate, error) {
	id, err := quotationTemplateID(r)
	if err != nil {
		return QuotationTemplate{}, err
	}
	template, err := scanQuotationTemplate(h.DB.QueryRow(r.Context(), `SELECT `+quotationTemplateColumns+`
		FROM quotation_templates WHERE id=$1 AND workspace_id=client_workspace_id($2)`, id, orgID))
	if errors.Is(err, pgx.ErrNoRows) {
		return QuotationTemplate{}, services.NotFound("quotation template not found")
	}
	return template, err
}

func (h *Handler) GetQuotationTemplate(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	template, err := h.quotationTemplateForRequest(r, p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": template})
}

func (h *Handler) UpdateQuotationTemplateStatus(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	template, err := h.quotationTemplateForRequest(r, p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if !template.IsActive {
		services.Error(w, r, services.Conflict("restore this quotation template before changing its status"))
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Status != "active" && req.Status != "inactive" {
		services.Error(w, r, services.BadRequest("status must be active or inactive"))
		return
	}
	if template.IsDefault && req.Status == "inactive" {
		services.Error(w, r, services.BadRequest("the default template cannot be deactivated; choose another default first"))
		return
	}
	if template.Status != req.Status {
		tag, err := h.DB.Exec(r.Context(), `UPDATE quotation_templates SET status=$3,updated_by=$4,updated_at=now()
			WHERE id=$1 AND workspace_id=client_workspace_id($2) AND is_active`, template.ID, p.OrgID, req.Status, p.UserID)
		if err != nil {
			services.Error(w, r, err)
			return
		}
		if tag.RowsAffected() == 0 {
			services.Error(w, r, services.Conflict("the template lifecycle changed; reload and try again"))
			return
		}
		h.DB.Audit(r.Context(), p.OrgID, p.UserID, "quotation_template", template.ID, "status_changed",
			quotationTemplateAudit(map[string]any{"status": template.Status}),
			quotationTemplateAudit(map[string]any{"status": req.Status}))
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": map[string]any{"id": template.ID, "status": req.Status}})
}

func (h *Handler) RestoreQuotationTemplate(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	template, err := h.quotationTemplateForRequest(r, p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if template.IsActive {
		services.Error(w, r, services.Conflict("this quotation template is not in Trash"))
		return
	}
	tag, err := h.DB.Exec(r.Context(), `UPDATE quotation_templates SET
		is_active=true,status='inactive',deleted_at=NULL,deleted_by=NULL,updated_by=$3,updated_at=now()
		WHERE id=$1 AND workspace_id=client_workspace_id($2) AND NOT is_active`, template.ID, p.OrgID, p.UserID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.Conflict("the template lifecycle changed; reload and try again"))
		return
	}
	h.DB.Audit(r.Context(), p.OrgID, p.UserID, "quotation_template", template.ID, "restored",
		`{"is_active":false}`, `{"is_active":true,"status":"inactive"}`)
	services.JSON(w, http.StatusOK, map[string]any{"data": map[string]any{"id": template.ID, "is_active": true, "status": "inactive"}})
}

func (h *Handler) ListQuotationTemplateVersions(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	template, err := h.quotationTemplateForRequest(r, p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	rows, err := h.DB.Query(r.Context(), `SELECT v.id,v.template_id,v.version,v.name,v.description,v.config,
		v.created_by,COALESCE(u.name,''),v.created_at
		FROM quotation_template_versions v LEFT JOIN users u ON u.id=v.created_by
		WHERE v.template_id=$1 AND v.workspace_id=client_workspace_id($2)
		ORDER BY v.version DESC`, template.ID, p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	versions := []QuotationTemplateVersion{}
	for rows.Next() {
		var version QuotationTemplateVersion
		var raw []byte
		if err := rows.Scan(&version.ID, &version.TemplateID, &version.Version, &version.Name, &version.Description,
			&raw, &version.CreatedBy, &version.CreatorName, &version.CreatedAt); err != nil {
			services.Error(w, r, err)
			return
		}
		if err := json.Unmarshal(raw, &version.Config); err != nil {
			services.Error(w, r, err)
			return
		}
		if err := normalizeQuotationTemplateConfig(&version.Config); err != nil {
			services.Error(w, r, err)
			return
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": versions})
}
