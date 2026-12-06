// Package handler — opp_documents.go: dynamic documents per opportunity via
// pre-signed blob URLs, with an optional remark per upload.
package handler

import (
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"project/services"
)

type OppDocDTO struct {
	ID         uuid.UUID  `json:"id"`
	Filename   string     `json:"filename"`
	Label      string     `json:"label"`
	Remark     *string    `json:"remark,omitempty"`
	SizeBytes  *int64     `json:"size_bytes,omitempty"`
	UploadedBy *uuid.UUID `json:"uploaded_by,omitempty"`
	Uploader   *string    `json:"uploader_name,omitempty"`
	UploadedAt time.Time  `json:"uploaded_at"`
}

// ListOppDocuments returns document metadata for an opportunity.
func (h *Handler) ListOppDocuments(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	rows, err := h.DB.Query(r.Context(), `SELECT d.id,d.filename,d.label,d.remark,d.size_bytes,d.uploaded_by,u.name,d.uploaded_at
		FROM opportunity_documents d LEFT JOIN users u ON u.id=d.uploaded_by
		WHERE d.project_id=$1 AND d.org_id=$2 ORDER BY d.uploaded_at DESC`, projectID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []OppDocDTO{}
	for rows.Next() {
		var d OppDocDTO
		if err := rows.Scan(&d.ID, &d.Filename, &d.Label, &d.Remark, &d.SizeBytes, &d.UploadedBy, &d.Uploader, &d.UploadedAt); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, d)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// SignOppUpload returns a pre-signed PUT URL and registers the document metadata.
func (h *Handler) SignOppUpload(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	projectID := services.IDFromPath(r, "id")
	var req struct {
		Filename    string `json:"filename"`
		Label       string `json:"label"`
		Remark      string `json:"remark"`
		ContentType string `json:"content_type"`
		SizeBytes   int64  `json:"size_bytes"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Filename == "" {
		services.Error(w, r, services.BadRequest("filename is required"))
		return
	}
	if req.Label == "" {
		req.Label = "other"
	}
	if req.ContentType == "" {
		req.ContentType = "application/octet-stream"
	}
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	key := fmt.Sprintf("%s/opportunities/%s/%s-%s", orgID, projectID, uuid.NewString()[:8], req.Filename)
	url, err := h.Blob.UploadURL(r.Context(), key, req.ContentType)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var docID uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `INSERT INTO opportunity_documents
		(org_id,project_id,filename,label,remark,blob_key,size_bytes,uploaded_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
		orgID, projectID, req.Filename, req.Label, req.Remark, key, req.SizeBytes, p.UserID).Scan(&docID); err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"document_id": docID, "upload_url": url, "blob_key": key, "expires_in": 900})
}

func (h *Handler) accessibleOppDocument(r *http.Request, p services.Principal, documentID string) (string, uuid.UUID, error) {
	var projectID string
	if err := h.DB.QueryRow(r.Context(), `SELECT d.project_id::text FROM opportunity_documents d
		JOIN organizations po ON po.id=d.org_id AND po.workspace_id=client_workspace_id($2)
		WHERE d.id=$1::uuid`, documentID, p.OrgID).Scan(&projectID); err != nil {
		return "", uuid.Nil, services.NotFound("document not found")
	}
	orgID, err := accessibleProjectOrg(r.Context(), h.DB, projectID, p)
	return projectID, orgID, err
}

// GetOppDocument returns a pre-signed download URL for an opportunity document.
func (h *Handler) GetOppDocument(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	documentID := services.IDFromPath(r, "id")
	_, orgID, err := h.accessibleOppDocument(r, p, documentID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var filename, label, key string
	if err := h.DB.QueryRow(r.Context(), `SELECT filename,label,blob_key FROM opportunity_documents
		WHERE id=$1 AND org_id=$2`, documentID, orgID).Scan(&filename, &label, &key); err != nil {
		services.Error(w, r, services.NotFound("document not found"))
		return
	}
	url, err := h.Blob.DownloadURL(r.Context(), key)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"filename": filename, "label": label, "download_url": url, "expires_in": 900})
}

// DeleteOppDocument removes document metadata (blob cleanup is async).
func (h *Handler) DeleteOppDocument(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	documentID := services.IDFromPath(r, "id")
	_, orgID, err := h.accessibleOppDocument(r, p, documentID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM opportunity_documents WHERE id=$1 AND org_id=$2`, documentID, orgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("document not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
