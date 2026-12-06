// Package handler — contacts.go: dynamic contact persons per opportunity.
package handler

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	"project/services"
)

type ContactDTO struct {
	ID        uuid.UUID `json:"id"`
	ProjectID uuid.UUID `json:"project_id"`
	Name      string    `json:"name"`
	Email     *string   `json:"email,omitempty"`
	Mobile    *string   `json:"mobile,omitempty"`
	Role      *string   `json:"role,omitempty"`
	Dept      *string   `json:"dept,omitempty"`
}

// ListContacts returns all contact persons of an accessible opportunity.
func (h *Handler) ListContacts(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT id,project_id,name,email,mobile,role,dept FROM opportunity_contacts
		WHERE project_id=$1 AND org_id=$2 ORDER BY created_at`, projectID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []ContactDTO{}
	for rows.Next() {
		var c ContactDTO
		if err := rows.Scan(&c.ID, &c.ProjectID, &c.Name, &c.Email, &c.Mobile, &c.Role, &c.Dept); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, c)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

type contactRequest struct {
	Name   string  `json:"name"`
	Email  *string `json:"email"`
	Mobile *string `json:"mobile"`
	Role   *string `json:"role"`
	Dept   *string `json:"dept"`
}

// AddContact attaches a contact person to an opportunity.
func (h *Handler) AddContact(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	var req contactRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		services.Error(w, r, services.BadRequest("contact name is required"))
		return
	}
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var id uuid.UUID
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO opportunity_contacts (org_id,project_id,name,email,mobile,role,dept,created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
		orgID, projectID, strings.TrimSpace(req.Name), req.Email, req.Mobile, req.Role, req.Dept, p.UserID).Scan(&id)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id})
}

// DeleteContact removes a contact person from an accessible opportunity.
func (h *Handler) DeleteContact(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	contactID := services.IDFromPath(r, "id")
	var projectID string
	if err := h.DB.QueryRow(r.Context(), `
		SELECT c.project_id::text FROM opportunity_contacts c
		JOIN projects pr ON pr.id=c.project_id
		JOIN organizations po ON po.id=pr.org_id AND po.workspace_id=client_workspace_id($2)
		WHERE c.id=$1::uuid`, contactID, p.OrgID).Scan(&projectID); err != nil {
		services.Error(w, r, services.NotFound("contact not found"))
		return
	}
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM opportunity_contacts WHERE id=$1 AND org_id=$2`, contactID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("contact not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
