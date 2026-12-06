// Salesperson target setting with admin-controlled monthly split, plus the
// target-vs-achievement aggregation that powers the segment / vertical /
// brand / division dashboards.
//
// Financial year format: "2026-27" = April 2026 – March 2027. Month index 1
// is April; the admin monthly split percentages must total 100.
package handler

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"project/services"
)

// fyStart parses "2026-27" into 1 April 2026.
func fyStart(fy string) (time.Time, error) {
	var y int
	if _, err := fmt.Sscanf(fy, "%d-", &y); err != nil {
		return time.Time{}, fmt.Errorf("fy_year must look like 2026-27")
	}
	return time.Date(y, time.April, 1, 0, 0, 0, 0, time.UTC), nil
}

var monthLabels = [12]string{"Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec", "Jan", "Feb", "Mar"}

type monthPct struct {
	Month int     `json:"month"`
	Pct   float64 `json:"pct"`
}

type targetRow struct {
	ID           uuid.UUID  `json:"id"`
	UserID       uuid.UUID  `json:"user_id"`
	UserName     string     `json:"user_name"`
	FYYear       string     `json:"fy_year"`
	SegmentID    *uuid.UUID `json:"segment_id"`
	SegmentName  string     `json:"segment_name"`
	VerticalID   *uuid.UUID `json:"vertical_id"`
	VerticalName string     `json:"vertical_name"`
	BrandID      *uuid.UUID `json:"brand_id"`
	BrandName    string     `json:"brand_name"`
	AnnualAmount float64    `json:"annual_amount"`
	MonthSplit   []monthPct `json:"month_split"`
	CreatedAt    time.Time  `json:"created_at"`
}

const targetSelect = `SELECT t.id, t.user_id, COALESCE(u.name, u.email, ''), t.fy_year,
	t.segment_id, COALESCE(seg.name,''), t.vertical_id, COALESCE(vert.name,''),
	t.brand_id, COALESCE(br.name,''), t.annual_amount, t.created_at
FROM sales_targets t
JOIN users u ON u.id = t.user_id
LEFT JOIN product_master seg ON seg.id = t.segment_id
LEFT JOIN product_master vert ON vert.id = t.vertical_id
LEFT JOIN product_master br ON br.id = t.brand_id`

func (h *Handler) targetSplit(ctx context.Context, targetID uuid.UUID) ([]monthPct, error) {
	rows, err := h.DB.Query(ctx, `SELECT month, pct FROM sales_target_month_split WHERE target_id=$1 ORDER BY month`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []monthPct{}
	for rows.Next() {
		var m monthPct
		if err := rows.Scan(&m.Month, &m.Pct); err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, nil
}

// GET /api/v1/sales-targets?fy_year=&user_id=
func (h *Handler) ListSalesTargets(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	q := r.URL.Query()
	where := `t.is_active AND t.workspace_id = client_workspace_id($1)`
	args := []any{p.OrgID}
	n := 1
	if v := q.Get("fy_year"); v != "" {
		n++
		where += " AND t.fy_year = $" + strconv.Itoa(n)
		args = append(args, v)
	}
	if v := q.Get("user_id"); v != "" {
		uid, err := uuid.Parse(v)
		if err != nil {
			services.Error(w, r, services.BadRequest("invalid user_id"))
			return
		}
		n++
		where += " AND t.user_id = $" + strconv.Itoa(n)
		args = append(args, uid)
	}
	rows, err := h.DB.Query(r.Context(), targetSelect+" WHERE "+where+" ORDER BY t.fy_year DESC, u.name", args...)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	items := []targetRow{}
	for rows.Next() {
		var t targetRow
		if err := rows.Scan(&t.ID, &t.UserID, &t.UserName, &t.FYYear, &t.SegmentID, &t.SegmentName,
			&t.VerticalID, &t.VerticalName, &t.BrandID, &t.BrandName, &t.AnnualAmount, &t.CreatedAt); err != nil {
			services.Error(w, r, err)
			return
		}
		t.MonthSplit = []monthPct{}
		if split, err := h.targetSplit(r.Context(), t.ID); err == nil {
			t.MonthSplit = split
		}
		items = append(items, t)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": items})
}

func validSplit(split []monthPct) bool {
	if len(split) == 0 {
		return true
	}
	seen := map[int]bool{}
	total := 0.0
	for _, m := range split {
		if m.Month < 1 || m.Month > 12 || seen[m.Month] || m.Pct < 0 {
			return false
		}
		seen[m.Month] = true
		total += m.Pct
	}
	return total > 99.9 && total < 100.1
}

func (h *Handler) saveSplit(ctx context.Context, targetID uuid.UUID, split []monthPct) error {
	if _, err := h.DB.Exec(ctx, `DELETE FROM sales_target_month_split WHERE target_id=$1`, targetID); err != nil {
		return err
	}
	for _, m := range split {
		if _, err := h.DB.Exec(ctx, `INSERT INTO sales_target_month_split (target_id, month, pct) VALUES ($1,$2,$3)`, targetID, m.Month, m.Pct); err != nil {
			return err
		}
	}
	return nil
}

// POST /api/v1/sales-targets
func (h *Handler) CreateSalesTarget(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req struct {
		UserID       uuid.UUID  `json:"user_id"`
		FYYear       string     `json:"fy_year"`
		SegmentID    *uuid.UUID `json:"segment_id"`
		VerticalID   *uuid.UUID `json:"vertical_id"`
		BrandID      *uuid.UUID `json:"brand_id"`
		AnnualAmount float64    `json:"annual_amount"`
		MonthSplit   []monthPct `json:"month_split"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	req.FYYear = strings.TrimSpace(req.FYYear)
	if req.UserID == uuid.Nil || req.FYYear == "" || req.AnnualAmount <= 0 {
		services.Error(w, r, services.BadRequest("user_id, fy_year and a positive annual_amount are required"))
		return
	}
	if _, err := fyStart(req.FYYear); err != nil {
		services.Error(w, r, services.BadRequest(err.Error()))
		return
	}
	if !validSplit(req.MonthSplit) {
		services.Error(w, r, services.BadRequest("month split must list months 1-12 exactly once with percentages totalling 100"))
		return
	}
	var exists bool
	if err := h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM sales_targets
		WHERE user_id=$1 AND fy_year=$2 AND is_active AND workspace_id=client_workspace_id($3)
		  AND segment_id IS NOT DISTINCT FROM $4 AND vertical_id IS NOT DISTINCT FROM $5 AND brand_id IS NOT DISTINCT FROM $6)`,
		req.UserID, req.FYYear, p.OrgID, req.SegmentID, req.VerticalID, req.BrandID).Scan(&exists); err != nil || exists {
		if err != nil {
			services.Error(w, r, err)
		} else {
			services.Error(w, r, services.Conflict("an identical active target already exists for this user and node"))
		}
		return
	}
	var id uuid.UUID
	err := h.DB.QueryRow(r.Context(), `INSERT INTO sales_targets
		(workspace_id, user_id, fy_year, segment_id, vertical_id, brand_id, annual_amount, created_by)
		VALUES (client_workspace_id($1), $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		p.OrgID, req.UserID, req.FYYear, req.SegmentID, req.VerticalID, req.BrandID, req.AnnualAmount, p.UserID).Scan(&id)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if len(req.MonthSplit) > 0 {
		if err := h.saveSplit(r.Context(), id, req.MonthSplit); err != nil {
			services.Error(w, r, err)
			return
		}
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id})
}

// PATCH /api/v1/sales-targets/{id}
func (h *Handler) UpdateSalesTarget(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id, err := uuid.Parse(services.IDFromPath(r, "id"))
	if err != nil {
		services.Error(w, r, services.BadRequest("invalid id"))
		return
	}
	var req struct {
		SegmentID    *uuid.UUID `json:"segment_id"`
		VerticalID   *uuid.UUID `json:"vertical_id"`
		BrandID      *uuid.UUID `json:"brand_id"`
		AnnualAmount *float64   `json:"annual_amount"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if req.AnnualAmount != nil && *req.AnnualAmount <= 0 {
		services.Error(w, r, services.BadRequest("annual_amount must be positive"))
		return
	}
	tag, err := h.DB.Exec(r.Context(), `UPDATE sales_targets SET
		segment_id=$3, vertical_id=$4, brand_id=$5, annual_amount=COALESCE($6, annual_amount), updated_at=now()
		WHERE id=$1 AND is_active AND workspace_id=client_workspace_id($2)`,
		id, p.OrgID, req.SegmentID, req.VerticalID, req.BrandID, req.AnnualAmount)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("target not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"updated": true})
}

// DELETE /api/v1/sales-targets/{id} — soft delete.
func (h *Handler) DeleteSalesTarget(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id, err := uuid.Parse(services.IDFromPath(r, "id"))
	if err != nil {
		services.Error(w, r, services.BadRequest("invalid id"))
		return
	}
	tag, err := h.DB.Exec(r.Context(), `UPDATE sales_targets SET is_active=false, updated_at=now()
		WHERE id=$1 AND is_active AND workspace_id=client_workspace_id($2)`, id, p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("target not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// PUT /api/v1/sales-targets/{id}/month-split
func (h *Handler) UpdateMonthSplit(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id, err := uuid.Parse(services.IDFromPath(r, "id"))
	if err != nil {
		services.Error(w, r, services.BadRequest("invalid id"))
		return
	}
	var req struct {
		MonthSplit []monthPct `json:"month_split"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if !validSplit(req.MonthSplit) || len(req.MonthSplit) != 12 {
		services.Error(w, r, services.BadRequest("provide all 12 months with percentages totalling 100"))
		return
	}
	var exists bool
	if err := h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM sales_targets WHERE id=$1 AND is_active AND workspace_id=client_workspace_id($2))`, id, p.OrgID).Scan(&exists); err != nil || !exists {
		if err != nil {
			services.Error(w, r, err)
		} else {
			services.Error(w, r, services.NotFound("target not found"))
		}
		return
	}
	if err := h.saveSplit(r.Context(), id, req.MonthSplit); err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"updated": true})
}

// ---- Dashboard aggregation --------------------------------------------------

type userDash struct {
	UserID            uuid.UUID `json:"user_id"`
	UserName          string    `json:"user_name"`
	Division          string    `json:"division"`
	AnnualTarget      float64   `json:"annual_target"`
	MonthlyTarget     [12]float64 `json:"monthly_target"`
	MonthlyAchieved   [12]float64 `json:"monthly_achieved"`
	CumulativeTarget  [12]float64 `json:"cumulative_target"`
	CumulativeAchieved [12]float64 `json:"cumulative_achieved"`
	Achieved          float64   `json:"achieved"`
	AttainmentPct     float64   `json:"attainment_pct"`
}

type nodeDash struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name"`
	Target        float64   `json:"target"`
	Achieved      float64   `json:"achieved"`
	AttainmentPct float64   `json:"attainment_pct"`
}

// GET /api/v1/sales-targets/dashboard?fy_year=
func (h *Handler) SalesTargetDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	fy := strings.TrimSpace(r.URL.Query().Get("fy_year"))
	if fy == "" {
		services.Error(w, r, services.BadRequest("fy_year is required"))
		return
	}
	start, err := fyStart(fy)
	if err != nil {
		services.Error(w, r, services.BadRequest(err.Error()))
		return
	}
	end := start.AddDate(1, 0, 0)

	ctx := r.Context()

	// --- active targets with user + division names -------------------------
	trows, err := h.DB.Query(ctx, targetSelect+` WHERE t.is_active AND t.fy_year=$2
		AND t.workspace_id = client_workspace_id($1) ORDER BY u.name`, p.OrgID, fy)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	targets := []targetRow{}
	for trows.Next() {
		var t targetRow
		if err := trows.Scan(&t.ID, &t.UserID, &t.UserName, &t.FYYear, &t.SegmentID, &t.SegmentName,
			&t.VerticalID, &t.VerticalName, &t.BrandID, &t.BrandName, &t.AnnualAmount, &t.CreatedAt); err != nil {
			services.Error(w, r, err)
			return
		}
		t.MonthSplit = []monthPct{}
		if split, err := h.targetSplit(ctx, t.ID); err == nil {
			t.MonthSplit = split
		}
		targets = append(targets, t)
	}
	trows.Close()

	// --- closed business per salesperson per FY month ----------------------
	achByUser := map[uuid.UUID]*[12]float64{}
	arows, err := h.DB.Query(ctx, `SELECT p.salesperson_id,
			((extract(year FROM p.closed_at)::int - $2) * 12 + extract(month FROM p.closed_at)::int - 3) AS fy_month,
			SUM(p.closed_amount)
		FROM projects p
		WHERE p.closed_at >= $3 AND p.closed_at < $4 AND p.closed_amount > 0 AND p.salesperson_id IS NOT NULL
		  AND client_workspace_id(p.org_id) = client_workspace_id($1)
		GROUP BY 1, 2`, p.OrgID, start.Year(), start, end)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	for arows.Next() {
		var uid uuid.UUID
		var m int
		var amt float64
		if err := arows.Scan(&uid, &m, &amt); err != nil {
			services.Error(w, r, err)
			return
		}
		if m >= 1 && m <= 12 {
			bucket, ok := achByUser[uid]
			if !ok {
				bucket = &[12]float64{}
				achByUser[uid] = bucket
			}
			bucket[m-1] += amt
		}
	}
	arows.Close()

	// --- per-user dashboard rows -------------------------------------------
	userPtrs := []*userDash{}
	byUser := map[uuid.UUID]*userDash{}
	for _, t := range targets {
		d, ok := byUser[t.UserID]
		if !ok {
			var division string
			_ = h.DB.QueryRow(ctx, `SELECT COALESCE(o.name,'') FROM users u LEFT JOIN organizations o ON o.id=u.org_id WHERE u.id=$1`, t.UserID).Scan(&division)
			d = &userDash{UserID: t.UserID, UserName: t.UserName, Division: division}
			byUser[t.UserID] = d
			userPtrs = append(userPtrs, d)
		}
		d.AnnualTarget += t.AnnualAmount
		if len(t.MonthSplit) == 12 {
			for _, sp := range t.MonthSplit {
				d.MonthlyTarget[sp.Month-1] += t.AnnualAmount * sp.Pct / 100
			}
		} else {
			for i := range d.MonthlyTarget {
				d.MonthlyTarget[i] += t.AnnualAmount / 12
			}
		}
	}
	users := make([]userDash, 0, len(userPtrs))
	for _, d := range userPtrs {
		if bucket, ok := achByUser[d.UserID]; ok {
			d.MonthlyAchieved = *bucket
		}
		runT, runA := 0.0, 0.0
		for m := 0; m < 12; m++ {
			runT += d.MonthlyTarget[m]
			runA += d.MonthlyAchieved[m]
			d.CumulativeTarget[m] = runT
			d.CumulativeAchieved[m] = runA
			d.Achieved += d.MonthlyAchieved[m]
		}
		if d.AnnualTarget > 0 {
			d.AttainmentPct = d.Achieved / d.AnnualTarget * 100
		}
		users = append(users, *d)
	}

	// --- node (segment / vertical / brand) target vs achieved ---------------
	segT, vertT, brandT := map[uuid.UUID]float64{}, map[uuid.UUID]float64{}, map[uuid.UUID]float64{}
	for _, t := range targets {
		if t.SegmentID != nil {
			segT[*t.SegmentID] += t.AnnualAmount
		}
		if t.VerticalID != nil {
			vertT[*t.VerticalID] += t.AnnualAmount
		}
		if t.BrandID != nil {
			brandT[*t.BrandID] += t.AnnualAmount
		}
	}
	segA := map[uuid.UUID]float64{}
	srows, err := h.DB.Query(ctx, `SELECT p.segment_id, SUM(p.closed_amount) FROM projects p
		WHERE p.closed_at >= $2 AND p.closed_at < $3 AND p.closed_amount > 0 AND p.segment_id IS NOT NULL
		  AND client_workspace_id(p.org_id) = client_workspace_id($1) GROUP BY 1`, p.OrgID, start, end)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	for srows.Next() {
		var id uuid.UUID
		var amt float64
		if err := srows.Scan(&id, &amt); err != nil {
			services.Error(w, r, err)
			return
		}
		segA[id] = amt
	}
	srows.Close()
	vertA := map[uuid.UUID]float64{}
	vrows, err := h.DB.Query(ctx, `SELECT p.vertical_id, SUM(p.closed_amount) FROM projects p
		WHERE p.closed_at >= $2 AND p.closed_at < $3 AND p.closed_amount > 0 AND p.vertical_id IS NOT NULL
		  AND client_workspace_id(p.org_id) = client_workspace_id($1) GROUP BY 1`, p.OrgID, start, end)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	for vrows.Next() {
		var id uuid.UUID
		var amt float64
		if err := vrows.Scan(&id, &amt); err != nil {
			services.Error(w, r, err)
			return
		}
		vertA[id] = amt
	}
	vrows.Close()
	// Brand achievement: order line totals rolled up through the product tree.
	brandA := map[uuid.UUID]float64{}
	brows, err := h.DB.Query(ctx, `WITH RECURSIVE anc AS (
			SELECT pm.id AS node_id, pm.id, pm.parent_id, pm.level FROM product_master pm
			UNION ALL
			SELECT a.node_id, p.id, p.parent_id, p.level FROM anc a JOIN product_master p ON p.id = a.parent_id
		)
		SELECT a.id, SUM(i.line_total) FROM sales_order_items i
		JOIN sales_orders o ON o.id = i.order_id
		JOIN anc a ON a.node_id = i.product_id AND a.level = 3
		WHERE o.created_at >= $2 AND o.created_at < $3
		  AND client_workspace_id(o.org_id) = client_workspace_id($1)
		GROUP BY 1`, p.OrgID, start, end)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	for brows.Next() {
		var id uuid.UUID
		var amt float64
		if err := brows.Scan(&id, &amt); err != nil {
			services.Error(w, r, err)
			return
		}
		brandA[id] = amt
	}
	brows.Close()

	nodeList := func(targets, achieved map[uuid.UUID]float64) []nodeDash {
		out := []nodeDash{}
		for id, tgt := range targets {
			a := achieved[id]
			pct := 0.0
			if tgt > 0 {
				pct = a / tgt * 100
			}
			var name string
			_ = h.DB.QueryRow(ctx, `SELECT name FROM product_master WHERE id=$1`, id).Scan(&name)
			out = append(out, nodeDash{ID: id, Name: name, Target: tgt, Achieved: a, AttainmentPct: pct})
		}
		for i := range out {
			for j := i + 1; j < len(out); j++ {
				if out[j].Achieved > out[i].Achieved {
					out[i], out[j] = out[j], out[i]
				}
			}
		}
		return out
	}

	// --- division roll-up ----------------------------------------------------
	divMap := map[string]*nodeDash{}
	divPtrs := []*nodeDash{}
	for i := range users {
		d := &users[i]
		key := d.Division
		if key == "" {
			key = "Unassigned"
		}
		nd, ok := divMap[key]
		if !ok {
			nd = &nodeDash{Name: key}
			divMap[key] = nd
			divPtrs = append(divPtrs, nd)
		}
		nd.Target += d.AnnualTarget
		nd.Achieved += d.Achieved
	}
	divs := make([]nodeDash, 0, len(divPtrs))
	for _, nd := range divPtrs {
		if nd.Target > 0 {
			nd.AttainmentPct = nd.Achieved / nd.Target * 100
		}
		divs = append(divs, *nd)
	}

	totalTarget, totalAchieved := 0.0, 0.0
	for i := range users {
		totalTarget += users[i].AnnualTarget
		totalAchieved += users[i].Achieved
	}
	totPct := 0.0
	if totalTarget > 0 {
		totPct = totalAchieved / totalTarget * 100
	}

	services.JSON(w, http.StatusOK, map[string]any{
		"fy_year":      fy,
		"month_labels": monthLabels[:],
		"users":        users,
		"segments":     nodeList(segT, segA),
		"verticals":    nodeList(vertT, vertA),
		"brands":       nodeList(brandT, brandA),
		"divisions":    divs,
		"totals":       map[string]float64{"target": totalTarget, "achieved": totalAchieved, "attainment_pct": totPct},
	})
}
