// Package handler — products.go: Product Master tree (Segment → Vertical →
// Brand → Items), self-referencing rows scoped to the org subtree.
package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"project/services"
)

type ProductDTO struct {
	ID             uuid.UUID       `json:"id"`
	ParentID       *uuid.UUID      `json:"parent_id,omitempty"`
	Level          int             `json:"level"`
	Name           string          `json:"name"`
	HeadName       *string         `json:"head_name,omitempty"`
	HeadUserID     *uuid.UUID      `json:"head_user_id,omitempty"`
	HeadEmpCode    *string         `json:"head_employee_code,omitempty"`
	ItemCode       *string         `json:"item_code,omitempty"`
	UnitPrice      *float64        `json:"unit_price,omitempty"`
	PriceDeviation *float64        `json:"price_deviation,omitempty"` // ±% allowed on list price
	Attributes     json.RawMessage `json:"attributes,omitempty"`      // free-form key-values
	CustomFields   json.RawMessage `json:"custom_fields,omitempty"`
	SortOrder      int             `json:"sort_order"`
	IsActive       bool            `json:"is_active"`
}

// ListProductsTree returns the whole product master for the org subtree;
// the client renders the Segment → Vertical → Brand → Items tree.
func (h *Handler) ListProductsTree(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	rows, err := h.DB.Query(r.Context(), `
		SELECT pm.id, pm.parent_id, pm.level::int, pm.name, pm.head_name, pm.head_user_id,
		       u.employee_code,
		       pm.item_code, pm.unit_price, pm.price_deviation, pm.attributes, pm.custom_fields,
		       pm.sort_order, pm.is_active
		FROM product_master pm
		LEFT JOIN users u ON u.id = pm.head_user_id
		WHERE EXISTS(SELECT 1 FROM organizations po
		             WHERE po.id=pm.org_id AND po.workspace_id=client_workspace_id($1))
		ORDER BY pm.level, pm.sort_order, pm.name
		LIMIT 2000`,
		p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []ProductDTO{}
	for rows.Next() {
		var pm ProductDTO
		if err := rows.Scan(&pm.ID, &pm.ParentID, &pm.Level, &pm.Name, &pm.HeadName, &pm.HeadUserID,
			&pm.HeadEmpCode,
			&pm.ItemCode, &pm.UnitPrice, &pm.PriceDeviation, &pm.Attributes, &pm.CustomFields,
			&pm.SortOrder, &pm.IsActive); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, pm)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

type productRequest struct {
	ParentID       *uuid.UUID      `json:"parent_id"`
	Level          int             `json:"level"`
	Name           string          `json:"name"`
	HeadName       *string         `json:"head_name"`
	HeadUserID     json.RawMessage `json:"head_user_id"` // absent = untouched; null = clear; uuid = set
	ItemCode       *string         `json:"item_code"`
	UnitPrice      *float64        `json:"unit_price"`
	PriceDeviation *float64        `json:"price_deviation"`
	Attributes     json.RawMessage `json:"attributes"` // absent = untouched; object = replace
	CustomFields   json.RawMessage `json:"custom_fields"`
	SortOrder      int             `json:"sort_order"`
	IsActive       *bool           `json:"is_active"`
}

// headUserParam converts the raw head_user_id field into a SQL value plus an
// apply flag: absent = (nil,false) keep current; null = (nil,true) clear;
// uuid = (id,true) set. The DB trigger syncs head_name from the chosen user.
func headUserParam(raw json.RawMessage) (any, bool, error) {
	if raw == nil {
		return nil, false, nil // field not sent — leave untouched
	}
	var s *string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, false, services.BadRequest("head_user_id must be a uuid or null")
	}
	if s == nil || *s == "" {
		return nil, true, nil // explicit clear
	}
	id, err := uuid.Parse(*s)
	if err != nil {
		return nil, false, services.BadRequest("head_user_id must be a uuid or null")
	}
	return id, true, nil
}

// CreateProductNode adds a node at the requested level, validating the
// parent chain (level 1 = Segment, no parent; deeper levels need a parent
// one level up).
func (h *Handler) CreateProductNode(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req productRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.Name = strings.TrimSpace(req.Name); req.Name == "" {
		services.Error(w, r, services.BadRequest("name is required"))
		return
	}
	if req.Level < 1 || req.Level > 4 {
		services.Error(w, r, services.BadRequest("level must be 1..4"))
		return
	}
	if req.Level > 1 && req.ParentID == nil {
		services.Error(w, r, services.BadRequest("parent_id is required below segment level"))
		return
	}

	headParam, _, err := headUserParam(req.HeadUserID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	attrParam, err := attrParam(req.Attributes)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	customParam, err := jsonObjectParam(req.CustomFields, "custom_fields")
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var parentLevel int
	var parentOrgID string
	// Level 1 (Segment) has no product parent: the organization itself acts
	// as the virtual level-0 parent. Deeper levels must name a real parent
	// node exactly one level up, in the caller's organization.
	if req.ParentID == nil {
		err = h.DB.QueryRow(r.Context(), `
			SELECT 0, id::text FROM organizations WHERE id = $1`,
			p.OrgID).Scan(&parentLevel, &parentOrgID)
	} else {
		err = h.DB.QueryRow(r.Context(), `
			SELECT level::int, org_id::text FROM product_master
			WHERE id = $1 AND org_in_subtree(org_id, $2)`,
			req.ParentID, p.OrgID).Scan(&parentLevel, &parentOrgID)
	}
	if err != nil {
		services.Error(w, r, services.BadRequest("parent not found in your organization"))
		return
	}
	if req.Level != parentLevel+1 {
		services.Error(w, r, services.BadRequest("parent must be exactly one level up"))
		return
	}
	var inserted string
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO product_master (org_id, parent_id, level, name, head_user_id, head_name, item_code, unit_price, price_deviation, attributes, custom_fields, sort_order, is_active)
		SELECT $1::uuid, $2::uuid, $3::int, $4,
		       CASE WHEN $3::int <= 2 THEN $5::uuid ELSE NULL END,
		       CASE WHEN $3::int <= 2 THEN NULLIF($6,'') ELSE NULL END,
		       NULLIF($7,''), $8::numeric, $9::numeric, COALESCE($10, '{}'::jsonb), COALESCE($13, '{}'::jsonb), $11::int, COALESCE($12, true)
		RETURNING id::text`,
		parentOrgID, req.ParentID, req.Level, req.Name, headParam, deref(req.HeadName), deref(req.ItemCode),
		req.UnitPrice, req.PriceDeviation, attrParam, req.SortOrder, req.IsActive, customParam).Scan(&inserted)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusCreated, map[string]any{"status": "created"})
}

// UpdateProductNode edits name/head/code/price/deviation/sort/active.
func (h *Handler) UpdateProductNode(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id := services.IDFromPath(r, "id")
	var req productRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	// Head: head_user_id absent = keep current; null = clear; uuid = set. The
	// trigger syncs head_name from the chosen user, overriding any head_name
	// text sent in the same request.
	headParam, headApply, err := headUserParam(req.HeadUserID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	attrParam, err := attrParam(req.Attributes)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	customParam, err := jsonObjectParam(req.CustomFields, "custom_fields")
	if err != nil {
		services.Error(w, r, err)
		return
	}
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE product_master pm
		SET name             = COALESCE(NULLIF($2,''), pm.name),
		    head_user_id     = CASE WHEN pm.level <= 2 AND $3 THEN $4 ELSE pm.head_user_id END,
		    head_name        = CASE WHEN pm.level <= 2 THEN COALESCE(NULLIF($5,''), pm.head_name) ELSE pm.head_name END,
		    item_code        = CASE WHEN pm.level = 4 THEN COALESCE(NULLIF($6,''), pm.item_code) ELSE pm.item_code END,
		    unit_price       = CASE WHEN pm.level = 4 THEN COALESCE($7, pm.unit_price) ELSE pm.unit_price END,
		    price_deviation  = CASE WHEN pm.level = 4 THEN COALESCE($8, pm.price_deviation) ELSE pm.price_deviation END,
		    attributes       = COALESCE($9, pm.attributes),
		    custom_fields    = COALESCE($13, pm.custom_fields),
		    sort_order       = COALESCE(NULLIF($10, 0), pm.sort_order),
		    is_active        = COALESCE($11, pm.is_active),
		    updated_at       = now()
		FROM organizations o
		WHERE pm.id = $1 AND pm.org_id = o.id AND org_in_subtree(o.id, $12)`,
		id, strings.TrimSpace(req.Name), headApply, headParam, deref(req.HeadName), deref(req.ItemCode),
		req.UnitPrice, req.PriceDeviation, attrParam, req.SortOrder, req.IsActive, p.OrgID, customParam)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("product node not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// DeleteProductNode removes a node; children cascade via FK.
func (h *Handler) DeleteProductNode(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id := services.IDFromPath(r, "id")
	tag, err := h.DB.Exec(r.Context(), `
		DELETE FROM product_master pm
		USING organizations o
		WHERE pm.id = $1 AND pm.org_id = o.id AND org_in_subtree(o.id, $2)`,
		id, p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("product node not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// deref returns the string behind a possibly-nil pointer ("" for nil).
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// attrParam normalizes the raw attributes field: absent = nil (keep/default);
// object = replace with the compact JSON. Non-object values are rejected.
func attrParam(raw json.RawMessage) (any, error) {
	return jsonObjectParam(raw, "attributes")
}

func jsonObjectParam(raw json.RawMessage, name string) (any, error) {
	if raw == nil {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, services.BadRequest(name + " must be a JSON object")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, services.BadRequest(name + " must be a JSON object")
	}
	return string(b), nil
}
