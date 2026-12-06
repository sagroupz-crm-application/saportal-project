package handler

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"project/services"
)

// ListOpportunityApprovalHistory exposes the immutable workflow timeline to
// administrators, participants and the currently assigned approver.
func (h *Handler) ListOpportunityApprovalHistory(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	if _, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p); err != nil {
		services.Error(w, r, err)
		return
	}
	rows, err := h.DB.Query(r.Context(), `SELECT ah.id,ah.step_order,ah.step_label,ah.actor_id,u.name,ah.action,ah.remarks,ah.created_at
		FROM approval_history ah LEFT JOIN users u ON u.id=ah.actor_id
		WHERE ah.workspace_id=client_workspace_id($1) AND ah.entity_type='opportunity' AND ah.entity_id=$2::uuid ORDER BY ah.created_at`, p.OrgID, projectID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, actorID *uuid.UUID
		var step int
		var label, actorName, remarks *string
		var action string
		var createdAt time.Time
		if err := rows.Scan(&id, &step, &label, &actorID, &actorName, &action, &remarks, &createdAt); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, map[string]any{"id": id, "step_order": step, "step_label": label, "actor_id": actorID, "actor_name": actorName, "action": action, "remarks": remarks, "created_at": createdAt})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}
