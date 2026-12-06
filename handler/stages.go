// Package handler — stages.go: dynamic project stages.
package handler

import (
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"project/services"
)

type StageDTO struct {
	ID            uuid.UUID  `json:"id"`
	Name          string     `json:"name"`
	Sequence      int16      `json:"sequence"`
	CompletionPct float64    `json:"completion_pct"`
	Status        string     `json:"status"`
	CompletedBy   *uuid.UUID `json:"completed_by,omitempty"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

// ListStages returns a project's stages ordered by sequence.
func (h *Handler) ListStages(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	rows, err := h.DB.Query(r.Context(), `
		SELECT id, name, sequence, completion_pct, status::text, completed_by, completed_at
		FROM project_stages WHERE project_id = $1 AND org_id = $2
		ORDER BY sequence`, services.IDFromPath(r, "id"), p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []StageDTO{}
	for rows.Next() {
		var s StageDTO
		if err := rows.Scan(&s.ID, &s.Name, &s.Sequence, &s.CompletionPct,
			&s.Status, &s.CompletedBy, &s.CompletedAt); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, s)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

type stageRequest struct {
	Name          string  `json:"name"`
	Sequence      int16   `json:"sequence"`
	CompletionPct float64 `json:"completion_pct"`
}

// CreateStage adds a stage; percentages must be strictly increasing (Q7).
func (h *Handler) CreateStage(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	var req stageRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Name == "" || req.CompletionPct <= 0 || req.CompletionPct > 100 {
		services.Error(w, r, services.BadRequest("name and completion_pct in (0,100] are required"))
		return
	}
	var maxPct float64
	_ = h.DB.QueryRow(r.Context(),
		`SELECT COALESCE(max(completion_pct),0) FROM project_stages WHERE project_id = $1`, projectID).Scan(&maxPct)
	if req.CompletionPct <= maxPct {
		services.Error(w, r, services.BadRequest(fmt.Sprintf("completion_pct must be greater than the previous stage (%.0f%%)", maxPct)))
		return
	}
	var id uuid.UUID
	err := h.DB.QueryRow(r.Context(), `
		INSERT INTO project_stages (org_id, project_id, name, sequence, completion_pct)
		VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		p.OrgID, projectID, req.Name, req.Sequence, req.CompletionPct).Scan(&id)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id})
}

// UpdateStage renames or re-sequences a stage (not after completion).
func (h *Handler) UpdateStage(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req stageRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE project_stages SET
		  name = COALESCE(NULLIF($3,''), name),
		  sequence = CASE WHEN $4 > 0 THEN $4 ELSE sequence END,
		  completion_pct = CASE WHEN $5 > 0 THEN $5 ELSE completion_pct END
		WHERE id = $1 AND org_id = $2 AND status <> 'completed'`,
		services.IDFromPath(r, "id"), p.OrgID, req.Name, req.Sequence, req.CompletionPct)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("stage not found or already completed"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// CompleteStage marks a stage complete; stages must complete in sequence.
func (h *Handler) CompleteStage(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE project_stages s SET status = 'completed', completed_by = $3, completed_at = now()
		WHERE s.id = $1 AND s.org_id = $2 AND s.status <> 'completed'
		  AND NOT EXISTS (
		    SELECT 1 FROM project_stages prev
		    WHERE prev.project_id = s.project_id AND prev.sequence < s.sequence
		      AND prev.status <> 'completed')`,
		services.IDFromPath(r, "id"), p.OrgID, p.UserID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.Conflict("stage cannot be completed (missing, done, or earlier stages incomplete)"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "completed"})
}
