// Package handler — clients.go: client (customer) management.
package handler

import (
	"net/http"

	"github.com/google/uuid"

	"project/services"
)

// Handler bundles project service dependencies.
type Handler struct {
	DB   *services.Pool
	Blob *services.Blob
}

type ClientDTO struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name"`
	ContactPerson *string   `json:"contact_person,omitempty"`
	Phone         *string   `json:"phone,omitempty"`
	Email         *string   `json:"email,omitempty"`
	Address       *string   `json:"address,omitempty"`
	Lat           *float64  `json:"lat,omitempty"`
	Lng           *float64  `json:"lng,omitempty"`
	Industry      *string   `json:"industry,omitempty"`
}

// ListClients returns organization clients, optional ?q= filter.
func (h *Handler) ListClients(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	pg := services.ParsePage(r)
	rows, err := h.DB.Query(r.Context(), `
		SELECT id, name, contact_person, phone, email, address, lat, lng, industry
		FROM clients
		WHERE org_id IN (SELECT id FROM organizations WHERE workspace_id=client_workspace_id($1))
		  AND ($2::text = '' OR name ILIKE '%' || $2 || '%')
		ORDER BY name LIMIT $3 OFFSET $4`,
		p.OrgID, r.URL.Query().Get("q"), pg.Limit, pg.Offset)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []ClientDTO{}
	for rows.Next() {
		var c ClientDTO
		if err := rows.Scan(&c.ID, &c.Name, &c.ContactPerson, &c.Phone, &c.Email,
			&c.Address, &c.Lat, &c.Lng, &c.Industry); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, c)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

type clientRequest struct {
	Name          string   `json:"name"`
	ContactPerson *string  `json:"contact_person"`
	Phone         *string  `json:"phone"`
	Email         *string  `json:"email"`
	Address       *string  `json:"address"`
	Lat           *float64 `json:"lat"`
	Lng           *float64 `json:"lng"`
	Industry      *string  `json:"industry"`
}

// CreateClient adds a client to the organization.
func (h *Handler) CreateClient(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req clientRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Name == "" {
		services.Error(w, r, services.BadRequest("name is required"))
		return
	}
	var id uuid.UUID
	err := h.DB.QueryRow(r.Context(), `
		INSERT INTO clients (org_id, name, contact_person, phone, email, address, lat, lng, industry, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		p.OrgID, req.Name, req.ContactPerson, req.Phone, req.Email,
		req.Address, req.Lat, req.Lng, req.Industry, p.UserID).Scan(&id)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id})
}

// UpdateClient edits a client record.
func (h *Handler) UpdateClient(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req clientRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE clients SET
		  name = COALESCE(NULLIF($3,''), name),
		  contact_person = COALESCE($4, contact_person),
		  phone = COALESCE($5, phone),
		  email = COALESCE($6, email),
		  address = COALESCE($7, address),
		  lat = COALESCE($8, lat),
		  lng = COALESCE($9, lng),
		  industry = COALESCE($10, industry)
		WHERE id = $1 AND org_id = $2`,
		services.IDFromPath(r, "id"), p.OrgID, req.Name, req.ContactPerson, req.Phone,
		req.Email, req.Address, req.Lat, req.Lng, req.Industry)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("client not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "updated"})
}
