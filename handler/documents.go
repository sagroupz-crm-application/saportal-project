// Package handler — documents.go: stage documents via signed blob URLs.
package handler

import (
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"project/services"
)

// SignUpload returns a pre-signed PUT URL for a stage document.
func (h *Handler) SignUpload(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	stageID := services.IDFromPath(r, "id")
	var req struct {
		Filename    string `json:"filename"`
		DocType     string `json:"doc_type"` // quotation | contract | other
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
	if req.DocType != "quotation" && req.DocType != "contract" {
		req.DocType = "other"
	}
	if req.ContentType == "" {
		req.ContentType = "application/octet-stream"
	}
	var exists bool
	if err := h.DB.QueryRow(r.Context(),
		`SELECT EXISTS(SELECT 1 FROM project_stages WHERE id = $1 AND org_id = $2)`,
		stageID, p.OrgID).Scan(&exists); err != nil || !exists {
		services.Error(w, r, services.NotFound("stage not found"))
		return
	}
	key := fmt.Sprintf("%s/stages/%s/%s-%s", p.OrgID, stageID, uuid.NewString()[:8], req.Filename)
	url, err := h.Blob.UploadURL(r.Context(), key, req.ContentType)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var docID uuid.UUID
	if err := h.DB.QueryRow(r.Context(), `
		INSERT INTO stage_documents (org_id, stage_id, filename, doc_type, blob_key, size_bytes, uploaded_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		p.OrgID, stageID, req.Filename, req.DocType, key, req.SizeBytes, p.UserID).Scan(&docID); err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{
		"document_id": docID, "upload_url": url, "blob_key": key, "expires_in": 900,
	})
}

// GetDocument returns document metadata plus a pre-signed download URL.
func (h *Handler) GetDocument(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var (
		filename, docType, key string
		size                   *int64
		uploadedBy             uuid.UUID
		uploadedAt             time.Time
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT filename, doc_type::text, blob_key, size_bytes, uploaded_by, uploaded_at
		FROM stage_documents WHERE id = $1 AND org_id = $2`,
		services.IDFromPath(r, "id"), p.OrgID).
		Scan(&filename, &docType, &key, &size, &uploadedBy, &uploadedAt)
	if err != nil {
		services.Error(w, r, services.NotFound("document not found"))
		return
	}
	url, err := h.Blob.DownloadURL(r.Context(), key)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{
		"filename": filename, "doc_type": docType, "size_bytes": size,
		"uploaded_by": uploadedBy, "uploaded_at": uploadedAt,
		"download_url": url, "expires_in": 900,
	})
}

// DeleteDocument removes document metadata (blob object cleanup is async).
func (h *Handler) DeleteDocument(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	tag, err := h.DB.Exec(r.Context(),
		`DELETE FROM stage_documents WHERE id = $1 AND org_id = $2`,
		services.IDFromPath(r, "id"), p.OrgID)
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
