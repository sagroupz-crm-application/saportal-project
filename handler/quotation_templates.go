package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"project/services"
)

// QuotationTemplateConfig is intentionally data-only: clients can change the
// document without deploying code, while the renderer remains deterministic.
type QuotationTemplateConfig struct {
	DocumentTitle    string   `json:"document_title"`
	CompanyName      string   `json:"company_name"`
	CompanySubtitle  string   `json:"company_subtitle"`
	AccentColor      string   `json:"accent_color"`
	Layout           string   `json:"layout"`
	TableStyle       string   `json:"table_style"`
	PageSize         string   `json:"page_size"`
	CurrencyCode     string   `json:"currency_code"`
	ValidityDays     int      `json:"validity_days"`
	HeaderNote       string   `json:"header_note"`
	FooterNote       string   `json:"footer_note"`
	Terms            []string `json:"terms"`
	ShowItemCode     bool     `json:"show_item_code"`
	ShowOpportunity  bool     `json:"show_opportunity"`
	ShowSalesperson  bool     `json:"show_salesperson"`
	ShowCustomFields bool     `json:"show_custom_fields"`
	ShowSignature    bool     `json:"show_signature"`
	SignatureLabel   string   `json:"signature_label"`
}

func DefaultQuotationTemplateConfig() QuotationTemplateConfig {
	return QuotationTemplateConfig{
		DocumentTitle: "Sales Quotation", AccentColor: "#C81E32", Layout: "modern",
		TableStyle: "striped", PageSize: "A4", CurrencyCode: "INR", ValidityDays: 30,
		FooterNote: "Thank you for your business.",
		Terms: []string{
			"Prices are subject to the approved price deviation policy.",
			"This quotation reflects the items and prices at the time of creation.",
		},
		ShowItemCode: true, ShowOpportunity: true, ShowSalesperson: true,
		ShowCustomFields: true, ShowSignature: true, SignatureLabel: "Authorized signatory",
	}
}

// UnmarshalJSON applies defaults before reading supplied fields. This lets AI
// and older clients omit optional fields without unintentionally hiding them.
func (c *QuotationTemplateConfig) UnmarshalJSON(data []byte) error {
	type configAlias QuotationTemplateConfig
	defaults := DefaultQuotationTemplateConfig()
	if err := json.Unmarshal(data, (*configAlias)(&defaults)); err != nil {
		return err
	}
	*c = QuotationTemplateConfig(defaults)
	return nil
}

var hexColorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
var currencyPattern = regexp.MustCompile(`^[A-Za-z]{3}$`)

func normalizeQuotationTemplateConfig(c *QuotationTemplateConfig) error {
	defaults := DefaultQuotationTemplateConfig()
	c.DocumentTitle = strings.TrimSpace(c.DocumentTitle)
	c.CompanyName = strings.TrimSpace(c.CompanyName)
	c.CompanySubtitle = strings.TrimSpace(c.CompanySubtitle)
	c.AccentColor = strings.ToUpper(strings.TrimSpace(c.AccentColor))
	c.Layout = strings.ToLower(strings.TrimSpace(c.Layout))
	c.TableStyle = strings.ToLower(strings.TrimSpace(c.TableStyle))
	c.PageSize = strings.ToUpper(strings.TrimSpace(c.PageSize))
	c.CurrencyCode = strings.ToUpper(strings.TrimSpace(c.CurrencyCode))
	c.HeaderNote = strings.TrimSpace(c.HeaderNote)
	c.FooterNote = strings.TrimSpace(c.FooterNote)
	c.SignatureLabel = strings.TrimSpace(c.SignatureLabel)
	if c.DocumentTitle == "" {
		c.DocumentTitle = defaults.DocumentTitle
	}
	if c.AccentColor == "" {
		c.AccentColor = defaults.AccentColor
	}
	if c.Layout == "" {
		c.Layout = defaults.Layout
	}
	if c.TableStyle == "" {
		c.TableStyle = defaults.TableStyle
	}
	if c.PageSize == "" {
		c.PageSize = defaults.PageSize
	}
	if c.CurrencyCode == "" {
		c.CurrencyCode = defaults.CurrencyCode
	}
	if c.SignatureLabel == "" {
		c.SignatureLabel = defaults.SignatureLabel
	}
	if utf8.RuneCountInString(c.DocumentTitle) > 120 || utf8.RuneCountInString(c.CompanyName) > 160 ||
		utf8.RuneCountInString(c.CompanySubtitle) > 240 || utf8.RuneCountInString(c.HeaderNote) > 500 ||
		utf8.RuneCountInString(c.FooterNote) > 300 || utf8.RuneCountInString(c.SignatureLabel) > 120 {
		return fmt.Errorf("one or more template text fields exceed their allowed length")
	}
	if !hexColorPattern.MatchString(c.AccentColor) {
		return fmt.Errorf("accent_color must be a six-digit hex color such as #C81E32")
	}
	if c.Layout != "modern" && c.Layout != "classic" && c.Layout != "compact" {
		return fmt.Errorf("layout must be modern, classic or compact")
	}
	if c.TableStyle != "minimal" && c.TableStyle != "boxed" && c.TableStyle != "striped" {
		return fmt.Errorf("table_style must be minimal, boxed or striped")
	}
	if c.PageSize != "A4" && c.PageSize != "LETTER" {
		return fmt.Errorf("page_size must be A4 or LETTER")
	}
	if !currencyPattern.MatchString(c.CurrencyCode) {
		return fmt.Errorf("currency_code must contain exactly three letters")
	}
	if c.ValidityDays < 0 || c.ValidityDays > 365 {
		return fmt.Errorf("validity_days must be between 0 and 365")
	}
	terms := make([]string, 0, len(c.Terms))
	for _, term := range c.Terms {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if utf8.RuneCountInString(term) > 500 {
			return fmt.Errorf("each term must contain 500 characters or fewer")
		}
		terms = append(terms, term)
	}
	if len(terms) > 20 {
		return fmt.Errorf("a template can contain at most 20 terms")
	}
	c.Terms = terms
	return nil
}

type QuotationTemplate struct {
	ID          uuid.UUID               `json:"id"`
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Config      QuotationTemplateConfig `json:"config"`
	IsDefault   bool                    `json:"is_default"`
	IsActive    bool                    `json:"is_active"`
	Status      string                  `json:"status"`
	Version     int                     `json:"version"`
	CreatedAt   time.Time               `json:"created_at"`
	UpdatedAt   time.Time               `json:"updated_at"`
	DeletedAt   *time.Time              `json:"deleted_at"`
	DeletedBy   *uuid.UUID              `json:"deleted_by"`
	CreatedBy   *uuid.UUID              `json:"created_by"`
	UpdatedBy   *uuid.UUID              `json:"updated_by"`
	CreatorName string                  `json:"creator_name"`
	UpdaterName string                  `json:"updater_name"`
}

type QuotationTemplateSnapshot struct {
	Name    string                  `json:"name"`
	Version int                     `json:"version"`
	Config  QuotationTemplateConfig `json:"config"`
}

func defaultQuotationTemplateSnapshot() QuotationTemplateSnapshot {
	return QuotationTemplateSnapshot{Name: "Standard quotation", Version: 1, Config: DefaultQuotationTemplateConfig()}
}

func scanQuotationTemplate(row services.Row) (QuotationTemplate, error) {
	var template QuotationTemplate
	var raw []byte
	err := row.Scan(&template.ID, &template.Name, &template.Description, &raw, &template.IsDefault,
		&template.IsActive, &template.Version, &template.CreatedAt, &template.UpdatedAt, &template.Status,
		&template.DeletedAt, &template.DeletedBy, &template.CreatedBy, &template.UpdatedBy,
		&template.CreatorName, &template.UpdaterName)
	if err != nil {
		return template, err
	}
	if err := json.Unmarshal(raw, &template.Config); err != nil {
		return template, fmt.Errorf("invalid stored quotation template: %w", err)
	}
	if err := normalizeQuotationTemplateConfig(&template.Config); err != nil {
		return template, err
	}
	return template, nil
}

const quotationTemplateColumns = `id,name,description,config,is_default,is_active,version,created_at,updated_at,
	status,deleted_at,deleted_by,created_by,updated_by,
	COALESCE((SELECT name FROM users WHERE users.id=quotation_templates.created_by),''),
	COALESCE((SELECT name FROM users WHERE users.id=quotation_templates.updated_by),'')`

func quotationTemplateAudit(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return `{}`
	}
	return string(raw)
}

func (h *Handler) ensureDefaultQuotationTemplate(r *http.Request, orgID, userID uuid.UUID) error {
	config := DefaultQuotationTemplateConfig()
	raw, _ := json.Marshal(config)
	return h.DB.OrgTx(r.Context(), orgID, userID, func(q services.Querier) error {
		_, err := q.Exec(r.Context(), `
			WITH inserted AS (
				INSERT INTO quotation_templates(workspace_id,name,description,config,is_default,is_active,status,created_by,updated_by)
				SELECT client_workspace_id($1),'Standard quotation',
				       'Professional quotation with item pricing, terms and signature blocks.',
				       $2::jsonb,true,true,'active',$3,$3
				WHERE NOT EXISTS(SELECT 1 FROM quotation_templates WHERE workspace_id=client_workspace_id($1))
				ON CONFLICT DO NOTHING
				RETURNING workspace_id,id,name,description,config,created_by
			)
			INSERT INTO quotation_template_versions
				(workspace_id,template_id,version,name,description,config,created_by)
			SELECT workspace_id,id,1,name,description,config,created_by FROM inserted`, orgID, string(raw), userID)
		return err
	})
}

func (h *Handler) resolveQuotationTemplate(r *http.Request, orgID, userID uuid.UUID, templateID *uuid.UUID) (QuotationTemplate, error) {
	if err := h.ensureDefaultQuotationTemplate(r, orgID, userID); err != nil {
		return QuotationTemplate{}, err
	}
	query := `SELECT ` + quotationTemplateColumns + ` FROM quotation_templates
		WHERE workspace_id=client_workspace_id($1) AND is_active AND status='active' AND is_default=true
		ORDER BY updated_at DESC LIMIT 1`
	args := []any{orgID}
	if templateID != nil {
		query = `SELECT ` + quotationTemplateColumns + ` FROM quotation_templates
			WHERE workspace_id=client_workspace_id($1) AND id=$2 AND is_active AND status='active'`
		args = append(args, *templateID)
	}
	template, err := scanQuotationTemplate(h.DB.QueryRow(r.Context(), query, args...))
	if err != nil {
		return template, errors.New("quotation template not found or inactive")
	}
	return template, nil
}

func (h *Handler) ListQuotationTemplates(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	view := r.URL.Query().Get("view")
	if view == "" {
		view = "all"
	}
	if view != "all" && view != "active" && view != "inactive" && view != "deleted" {
		services.Error(w, r, services.BadRequest("view must be all, active, inactive, or deleted"))
		return
	}
	if err := h.ensureDefaultQuotationTemplate(r, p.OrgID, p.UserID); err != nil {
		services.Error(w, r, err)
		return
	}
	rows, err := h.DB.Query(r.Context(), `SELECT `+quotationTemplateColumns+`
		FROM quotation_templates WHERE workspace_id=client_workspace_id($1)
		  AND (($2='deleted' AND NOT is_active) OR ($2<>'deleted' AND is_active))
		  AND ($2 NOT IN ('active','inactive') OR status=$2)
		ORDER BY is_default DESC,status,name`, p.OrgID, view)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []QuotationTemplate{}
	for rows.Next() {
		template, scanErr := scanQuotationTemplate(rows)
		if scanErr != nil {
			services.Error(w, r, scanErr)
			return
		}
		out = append(out, template)
	}
	if err := rows.Err(); err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

func validQuotationTemplateName(name string) bool {
	length := utf8.RuneCountInString(strings.TrimSpace(name))
	return length >= 2 && length <= 120
}

func (h *Handler) CreateQuotationTemplate(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req struct {
		Name        string                  `json:"name"`
		Description string                  `json:"description"`
		Config      QuotationTemplateConfig `json:"config"`
		IsDefault   bool                    `json:"is_default"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	req.Name, req.Description = strings.TrimSpace(req.Name), strings.TrimSpace(req.Description)
	if !validQuotationTemplateName(req.Name) || utf8.RuneCountInString(req.Description) > 500 {
		services.Error(w, r, services.BadRequest("name must contain 2–120 characters and description at most 500"))
		return
	}
	if err := normalizeQuotationTemplateConfig(&req.Config); err != nil {
		services.Error(w, r, services.BadRequest(err.Error()))
		return
	}
	raw, _ := json.Marshal(req.Config)
	var id uuid.UUID
	err := h.DB.OrgTx(r.Context(), p.OrgID, p.UserID, func(q services.Querier) error {
		if req.IsDefault {
			if _, err := q.Exec(r.Context(), `UPDATE quotation_templates SET is_default=false,updated_at=now()
				WHERE workspace_id=client_workspace_id($1) AND is_default`, p.OrgID); err != nil {
				return err
			}
		}
		if err := q.QueryRow(r.Context(), `INSERT INTO quotation_templates
			(workspace_id,name,description,config,is_default,is_active,status,created_by,updated_by)
			VALUES(client_workspace_id($1),$2,$3,$4::jsonb,$5,true,'active',$6,$6) RETURNING id`,
			p.OrgID, req.Name, req.Description, string(raw), req.IsDefault, p.UserID).Scan(&id); err != nil {
			return err
		}
		_, err := q.Exec(r.Context(), `INSERT INTO quotation_template_versions
			(workspace_id,template_id,version,name,description,config,created_by)
			VALUES(client_workspace_id($1),$2,1,$3,$4,$5::jsonb,$6)`,
			p.OrgID, id, req.Name, req.Description, string(raw), p.UserID)
		return err
	})
	if err != nil {
		if strings.Contains(err.Error(), "23505") {
			services.Error(w, r, services.Conflict("a quotation template with this name already exists"))
		} else {
			services.Error(w, r, err)
		}
		return
	}
	h.DB.Audit(r.Context(), p.OrgID, p.UserID, "quotation_template", id, "created", `{}`,
		quotationTemplateAudit(map[string]any{"name": req.Name, "version": 1, "is_default": req.IsDefault}))
	services.JSON(w, http.StatusCreated, map[string]any{"id": id, "version": 1})
}

func (h *Handler) UpdateQuotationTemplate(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	templateID := services.IDFromPath(r, "id")
	var req struct {
		Name            string                  `json:"name"`
		Description     string                  `json:"description"`
		Config          QuotationTemplateConfig `json:"config"`
		ExpectedVersion int                     `json:"expected_version"`
	}
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	req.Name, req.Description = strings.TrimSpace(req.Name), strings.TrimSpace(req.Description)
	if !validQuotationTemplateName(req.Name) || utf8.RuneCountInString(req.Description) > 500 {
		services.Error(w, r, services.BadRequest("name must contain 2–120 characters and description at most 500"))
		return
	}
	if req.ExpectedVersion < 1 {
		services.Error(w, r, services.BadRequest("expected_version is required when editing a quotation template"))
		return
	}
	if err := normalizeQuotationTemplateConfig(&req.Config); err != nil {
		services.Error(w, r, services.BadRequest(err.Error()))
		return
	}
	current, err := scanQuotationTemplate(h.DB.QueryRow(r.Context(), `SELECT `+quotationTemplateColumns+`
		FROM quotation_templates WHERE id=$1 AND workspace_id=client_workspace_id($2)`, templateID, p.OrgID))
	if err != nil {
		services.Error(w, r, services.NotFound("quotation template not found"))
		return
	}
	if !current.IsActive {
		services.Error(w, r, services.Conflict("restore this quotation template before editing it"))
		return
	}
	if current.Version != req.ExpectedVersion {
		services.Error(w, r, services.Conflict("this template changed after you opened it; reload the latest version before saving"))
		return
	}
	raw, _ := json.Marshal(req.Config)
	nextVersion := req.ExpectedVersion + 1
	err = h.DB.OrgTx(r.Context(), p.OrgID, p.UserID, func(q services.Querier) error {
		tag, err := q.Exec(r.Context(), `UPDATE quotation_templates SET
			name=$3,description=$4,config=$5::jsonb,version=version+1,updated_by=$6,updated_at=now()
			WHERE id=$1 AND workspace_id=client_workspace_id($2) AND version=$7 AND is_active`,
			templateID, p.OrgID, req.Name, req.Description, string(raw), p.UserID, req.ExpectedVersion)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return services.Conflict("this template changed after you opened it; reload the latest version before saving")
		}
		_, err = q.Exec(r.Context(), `INSERT INTO quotation_template_versions
			(workspace_id,template_id,version,name,description,config,created_by)
			VALUES(client_workspace_id($1),$2,$3,$4,$5,$6::jsonb,$7)`,
			p.OrgID, templateID, nextVersion, req.Name, req.Description, string(raw), p.UserID)
		return err
	})
	if err != nil {
		if strings.Contains(err.Error(), "23505") {
			services.Error(w, r, services.Conflict("a quotation template with this name or version already exists"))
		} else {
			services.Error(w, r, err)
		}
		return
	}
	h.DB.Audit(r.Context(), p.OrgID, p.UserID, "quotation_template", current.ID, "updated",
		quotationTemplateAudit(map[string]any{"name": current.Name, "version": current.Version}),
		quotationTemplateAudit(map[string]any{"name": req.Name, "version": nextVersion}))
	services.JSON(w, http.StatusOK, map[string]any{"id": current.ID, "version": nextVersion})
}

func (h *Handler) SetDefaultQuotationTemplate(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	templateID := services.IDFromPath(r, "id")
	err := h.DB.OrgTx(r.Context(), p.OrgID, p.UserID, func(q services.Querier) error {
		if _, err := q.Exec(r.Context(), `UPDATE quotation_templates SET is_default=false,updated_at=now()
			WHERE workspace_id=client_workspace_id($1) AND is_default`, p.OrgID); err != nil {
			return err
		}
		tag, err := q.Exec(r.Context(), `UPDATE quotation_templates SET is_default=true,
			updated_by=$3,updated_at=now() WHERE id=$1 AND workspace_id=client_workspace_id($2)
			AND is_active AND status='active'`, templateID, p.OrgID, p.UserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return services.NotFound("active quotation template not found")
		}
		return nil
	})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if id, parseErr := uuid.Parse(templateID); parseErr == nil {
		h.DB.Audit(r.Context(), p.OrgID, p.UserID, "quotation_template", id, "default_changed", `{}`, `{"is_default":true}`)
	}
	services.JSON(w, http.StatusOK, map[string]any{"status": "default_updated"})
}

func (h *Handler) DeleteQuotationTemplate(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	templateID := services.IDFromPath(r, "id")
	current, err := scanQuotationTemplate(h.DB.QueryRow(r.Context(), `SELECT `+quotationTemplateColumns+`
		FROM quotation_templates WHERE id=$1 AND workspace_id=client_workspace_id($2)`, templateID, p.OrgID))
	if err != nil {
		services.Error(w, r, services.NotFound("quotation template not found"))
		return
	}
	if current.IsDefault {
		services.Error(w, r, services.BadRequest("the default template cannot be deleted; choose another default first"))
		return
	}
	if !current.IsActive {
		services.Error(w, r, services.Conflict("this quotation template is already in Trash"))
		return
	}
	tag, err := h.DB.Exec(r.Context(), `UPDATE quotation_templates SET
		is_active=false,deleted_at=now(),deleted_by=$3,updated_by=$3,updated_at=now()
		WHERE id=$1 AND workspace_id=client_workspace_id($2) AND is_active`, templateID, p.OrgID, p.UserID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.Conflict("this quotation template is already in Trash"))
		return
	}
	h.DB.Audit(r.Context(), p.OrgID, p.UserID, "quotation_template", current.ID, "soft_deleted",
		quotationTemplateAudit(map[string]any{"is_active": true}), quotationTemplateAudit(map[string]any{"is_active": false}))
	services.JSON(w, http.StatusOK, map[string]any{"id": current.ID, "is_active": false})
}
