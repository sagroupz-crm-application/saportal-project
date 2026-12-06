package handler

import (
	"net/http"
	"strings"

	"project/services"
)

type searchHit struct {
	Type     string `json:"type"`
	Label    string `json:"label"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Href     string `json:"href"`
}

// GET /api/v1/search?q= — unified record search across leads, opportunities,
// customers and users. Powers the command palette's Records section.
func (h *Handler) Search(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 {
		services.JSON(w, http.StatusOK, map[string]any{"data": []searchHit{}})
		return
	}
	// Escape ILIKE wildcards so a search for "50%" stays literal.
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"

	hits := []searchHit{}
	add := func(rows []searchHit, cap int) {
		for _, hit := range rows {
			if len(hits) >= cap {
				return
			}
			hits = append(hits, hit)
		}
	}

	leads := []searchHit{}
	rows, err := h.DB.Query(r.Context(), `SELECT sl.id::text, sl.company_name, COALESCE(sl.contact_name,''), COALESCE(sl.status,'')
		FROM sales_leads sl
		WHERE sl.workspace_id=client_workspace_id($1) AND (sl.company_name ILIKE $2 ESCAPE '\' OR COALESCE(sl.contact_name,'') ILIKE $2 ESCAPE '\' OR COALESCE(sl.email,'') ILIKE $2 ESCAPE '\')
		ORDER BY sl.updated_at DESC LIMIT 4`, p.OrgID, like)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var s searchHit
			var status string
			if rows.Scan(&s.ID, &s.Title, &s.Subtitle, &status) == nil {
				s.Type = "lead"
				s.Label = "Lead"
				s.Href = "/leads?highlight=" + s.ID
				if s.Subtitle == "" {
					s.Subtitle = status
				}
				leads = append(leads, s)
			}
		}
	}
	add(leads, 8)

	opps := []searchHit{}
	rows, err = h.DB.Query(r.Context(), `SELECT pr.id::text, COALESCE(pr.opportunity_number,''), pr.name, COALESCE(o.name,'')
		FROM projects pr JOIN organizations o ON o.id = pr.org_id
		WHERE client_workspace_id(pr.org_id)=client_workspace_id($1) AND (pr.name ILIKE $2 ESCAPE '\' OR COALESCE(pr.opportunity_number,'') ILIKE $2 ESCAPE '\')
		ORDER BY pr.updated_at DESC LIMIT 4`, p.OrgID, like)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var s searchHit
			var num string
			if rows.Scan(&s.ID, &num, &s.Title, &s.Subtitle) == nil {
				s.Type = "opportunity"
				s.Label = "Opportunity"
				s.Href = "/opportunities?highlight=" + s.ID
				if num != "" {
					s.Title = num + " · " + s.Title
				}
				opps = append(opps, s)
			}
		}
	}
	add(opps, 8)

	customers := []searchHit{}
	rows, err = h.DB.Query(r.Context(), `SELECT o.id::text, o.name, COALESCE(po.name,'')
		FROM organizations o LEFT JOIN organizations po ON po.id = o.parent_id
		WHERE o.status='active' AND o.name ILIKE $2 ESCAPE '\'
		ORDER BY o.name LIMIT 3`, p.OrgID, like)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var s searchHit
			if rows.Scan(&s.ID, &s.Title, &s.Subtitle) == nil {
				s.Type = "customer"
				s.Label = "Customer"
				s.Href = "/organizations?highlight=" + s.ID
				customers = append(customers, s)
			}
		}
	}
	add(customers, 10)

	people := []searchHit{}
	rows, err = h.DB.Query(r.Context(), `SELECT id::text, COALESCE(name, email, ''), COALESCE(email,''), COALESCE(role::text,'')
		FROM users
		WHERE workspace_id=client_workspace_id($1) AND is_active AND (COALESCE(name,'') ILIKE $2 ESCAPE '\' OR email ILIKE $2 ESCAPE '\')
		ORDER BY name LIMIT 3`, p.OrgID, like)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var s searchHit
			var role string
			if rows.Scan(&s.ID, &s.Title, &s.Subtitle, &role) == nil {
				s.Type = "user"
				s.Label = "User"
				s.Href = "/users?highlight=" + s.ID
				if role != "" {
					s.Subtitle = s.Subtitle + " · " + strings.ReplaceAll(role, "_", " ")
				}
				people = append(people, s)
			}
		}
	}
	add(people, 12)

	services.JSON(w, http.StatusOK, map[string]any{"data": hits})
}
