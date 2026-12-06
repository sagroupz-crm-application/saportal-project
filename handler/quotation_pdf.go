package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jung-kurt/gofpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"

	"project/services"
)

// QuotationDocument is the shared API and PDF representation. Items and the
// template are immutable snapshots captured when the quotation is created.
type QuotationDocument struct {
	ID              uuid.UUID                 `json:"id"`
	QuoteNumber     string                    `json:"quote_number"`
	Status          string                    `json:"status"`
	Total           float64                   `json:"total"`
	CreatedAt       time.Time                 `json:"created_at"`
	ProjectID       uuid.UUID                 `json:"project_id"`
	OpportunityNo   string                    `json:"opportunity_number"`
	OpportunityName string                    `json:"opportunity_name"`
	CustomerName    *string                   `json:"customer_name"`
	SalesName       *string                   `json:"salesperson_name"`
	WorkspaceName   string                    `json:"workspace_name"`
	CustomFields    map[string]any            `json:"custom_fields"`
	Items           []QuotationDocumentItem   `json:"items"`
	TemplateID      *uuid.UUID                `json:"template_id"`
	Template        QuotationTemplateSnapshot `json:"template"`
}

type QuotationDocumentItem struct {
	ItemName  string  `json:"item_name"`
	ItemCode  string  `json:"item_code"`
	Qty       float64 `json:"qty"`
	UnitPrice float64 `json:"unit_price"`
	LineTotal float64 `json:"line_total"`
}

func (h *Handler) loadQuotationDocument(r *http.Request, quoteID string, orgID uuid.UUID) (QuotationDocument, error) {
	var q QuotationDocument
	var snapshot []byte
	err := h.DB.QueryRow(r.Context(), `
		SELECT q.id,q.quote_number,q.status,q.total,q.created_at,q.project_id,
		       pr.opportunity_number,pr.name,co.name,su.name,cw.name,q.custom_fields,
		       q.template_id,q.template_snapshot
		FROM quotations q
		JOIN projects pr ON pr.id=q.project_id
		JOIN organizations owner ON owner.id=q.org_id
		JOIN client_workspaces cw ON cw.id=owner.workspace_id
		LEFT JOIN organizations co ON co.id=pr.customer_org_id
		LEFT JOIN users su ON su.id=pr.salesperson_id
		WHERE q.id=$1::uuid AND q.org_id=$2`, quoteID, orgID).Scan(
		&q.ID, &q.QuoteNumber, &q.Status, &q.Total, &q.CreatedAt, &q.ProjectID,
		&q.OpportunityNo, &q.OpportunityName, &q.CustomerName, &q.SalesName,
		&q.WorkspaceName, &q.CustomFields, &q.TemplateID, &snapshot)
	if err != nil {
		return q, errors.New("quotation not found")
	}
	q.Template = defaultQuotationTemplateSnapshot()
	if len(snapshot) > 0 {
		if err := json.Unmarshal(snapshot, &q.Template); err != nil {
			return q, fmt.Errorf("invalid quotation template snapshot: %w", err)
		}
	}
	if err := normalizeQuotationTemplateConfig(&q.Template.Config); err != nil {
		return q, fmt.Errorf("invalid quotation template snapshot: %w", err)
	}
	if q.CustomFields == nil {
		q.CustomFields = map[string]any{}
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT item_name,COALESCE(item_code,''),qty,unit_price,line_total
		FROM quotation_items WHERE quotation_id=$1 ORDER BY item_name,item_code`, q.ID)
	if err != nil {
		return q, err
	}
	defer rows.Close()
	q.Items = []QuotationDocumentItem{}
	for rows.Next() {
		var item QuotationDocumentItem
		if err := rows.Scan(&item.ItemName, &item.ItemCode, &item.Qty, &item.UnitPrice, &item.LineTotal); err != nil {
			return q, err
		}
		q.Items = append(q.Items, item)
	}
	return q, rows.Err()
}

// DownloadQuotationPDF renders a real PDF inside this independently deployable
// Go service. No external HTML renderer, browser or Python runtime is required.
func (h *Handler) DownloadQuotationPDF(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	quotationID := services.IDFromPath(r, "id")
	orgID, err := accessibleQuotationOrg(r.Context(), h.DB, quotationID, p)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	q, err := h.loadQuotationDocument(r, quotationID, orgID)
	if err != nil {
		if err.Error() == "quotation not found" {
			services.Error(w, r, services.NotFound("quotation not found"))
		} else {
			services.Error(w, r, err)
		}
		return
	}
	content, err := renderQuotationPDF(q)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	filename := safeQuotationFilename(q.QuoteNumber) + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(content)
}

func safeQuotationFilename(number string) string {
	var b strings.Builder
	for _, r := range number {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), "-_")
	if name == "" {
		return "quotation"
	}
	if utf8.RuneCountInString(name) > 100 {
		return string([]rune(name)[:100])
	}
	return name
}

type quotationPDF struct {
	pdf          *gofpdf.Fpdf
	cfg          QuotationTemplateConfig
	accent       [3]int
	left, right  float64
	tableColumns []pdfColumn
}

type pdfColumn struct {
	label string
	width float64
	align string
}

func renderQuotationPDF(q QuotationDocument) ([]byte, error) {
	cfg := q.Template.Config
	if err := normalizeQuotationTemplateConfig(&cfg); err != nil {
		return nil, err
	}
	size := "A4"
	if cfg.PageSize == "LETTER" {
		size = "Letter"
	}
	pdf := gofpdf.New("P", "mm", size, "")
	pdf.SetTitle(cfg.DocumentTitle+" "+q.QuoteNumber, true)
	pdf.SetCreator("SA Portal", true)
	pdf.SetMargins(14, 12, 14)
	pdf.SetAutoPageBreak(false, 0)
	pdf.AddUTF8FontFromBytes("SAPGo", "", goregular.TTF)
	pdf.AddUTF8FontFromBytes("SAPGo", "B", gobold.TTF)
	if pdf.Error() != nil {
		return nil, fmt.Errorf("load embedded PDF fonts: %w", pdf.Error())
	}
	pdf.AddPage()
	pageWidth, _ := pdf.GetPageSize()
	r, g, b := accentRGB(cfg.AccentColor)
	d := &quotationPDF{pdf: pdf, cfg: cfg, accent: [3]int{r, g, b}, left: 14, right: pageWidth - 14}
	pdf.AliasNbPages("{nb}")
	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont("SAPGo", "", 7.5)
		pdf.SetTextColor(110, 118, 130)
		pdf.CellFormat(0, 5, fmt.Sprintf("%s  |  %s  |  Page %d of {nb}", q.QuoteNumber, cfg.FooterNote, pdf.PageNo()), "", 0, "C", false, 0, "")
	})
	d.renderHeader(q)
	d.renderParties(q)
	d.renderCustomFields(q.CustomFields)
	d.renderItems(q)
	d.renderTotal(q.Total)
	d.renderTerms(q)
	if cfg.ShowSignature {
		d.renderSignatures(q)
	}
	if pdf.Error() != nil {
		return nil, pdf.Error()
	}
	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func accentRGB(hex string) (int, int, int) {
	var r, g, b int
	_, _ = fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b)
	return r, g, b
}

func (d *quotationPDF) ensure(height float64) {
	_, h := d.pdf.GetPageSize()
	if d.pdf.GetY()+height > h-17 {
		d.pdf.AddPage()
	}
}

func (d *quotationPDF) setFont(style string, size float64, dark bool) {
	d.pdf.SetFont("SAPGo", style, size)
	if dark {
		d.pdf.SetTextColor(28, 35, 45)
	} else {
		d.pdf.SetTextColor(100, 110, 124)
	}
}

func (d *quotationPDF) renderHeader(q QuotationDocument) {
	company := d.cfg.CompanyName
	if company == "" {
		company = q.WorkspaceName
	}
	if company == "" {
		company = "SA Portal"
	}
	if d.cfg.Layout == "modern" {
		d.pdf.SetFillColor(d.accent[0], d.accent[1], d.accent[2])
		d.pdf.Rect(d.left, 12, d.right-d.left, 2.2, "F")
		d.pdf.SetY(19)
	} else {
		d.pdf.SetY(16)
	}
	d.setFont("B", 16, true)
	d.pdf.SetTextColor(d.accent[0], d.accent[1], d.accent[2])
	d.pdf.CellFormat(112, 8, company, "", 0, "L", false, 0, "")
	d.setFont("B", 14, true)
	d.pdf.CellFormat(0, 8, d.cfg.DocumentTitle, "", 1, "R", false, 0, "")
	if d.cfg.CompanySubtitle != "" {
		d.pdf.SetX(d.left)
		d.setFont("", 8.5, false)
		d.pdf.MultiCell(112, 4.5, d.cfg.CompanySubtitle, "", "L", false)
	}
	y := d.pdf.GetY()
	d.pdf.SetXY(d.right-62, y)
	d.setFont("B", 9, true)
	d.pdf.CellFormat(62, 5, q.QuoteNumber, "", 1, "R", false, 0, "")
	d.pdf.SetX(d.right - 62)
	d.setFont("", 8, false)
	d.pdf.CellFormat(62, 4.5, "Issued: "+q.CreatedAt.Format("02 Jan 2006"), "", 1, "R", false, 0, "")
	if d.cfg.ValidityDays > 0 {
		d.pdf.SetX(d.right - 62)
		d.pdf.CellFormat(62, 4.5, "Valid until: "+q.CreatedAt.AddDate(0, 0, d.cfg.ValidityDays).Format("02 Jan 2006"), "", 1, "R", false, 0, "")
	}
	d.pdf.SetX(d.right - 62)
	d.pdf.CellFormat(62, 4.5, "Status: "+strings.ToUpper(q.Status), "", 1, "R", false, 0, "")
	if d.cfg.HeaderNote != "" {
		d.ensure(14)
		d.pdf.Ln(3)
		d.pdf.SetX(d.left)
		d.setFont("", 8.5, false)
		d.pdf.MultiCell(d.right-d.left, 4.5, d.cfg.HeaderNote, "", "L", false)
	}
	d.pdf.Ln(4)
	d.pdf.SetDrawColor(220, 225, 232)
	d.pdf.Line(d.left, d.pdf.GetY(), d.right, d.pdf.GetY())
	d.pdf.Ln(5)
}

func valueOrDash(v *string) string {
	if v == nil || strings.TrimSpace(*v) == "" {
		return "—"
	}
	return *v
}

func (d *quotationPDF) renderParties(q QuotationDocument) {
	start := d.pdf.GetY()
	d.setFont("B", 7.5, false)
	d.pdf.CellFormat(88, 4.5, "QUOTATION FOR", "", 0, "L", false, 0, "")
	d.pdf.CellFormat(0, 4.5, "OPPORTUNITY REFERENCE", "", 1, "L", false, 0, "")
	d.pdf.SetX(d.left)
	d.setFont("B", 10, true)
	d.pdf.MultiCell(88, 5, valueOrDash(q.CustomerName), "", "L", false)
	leftBottom := d.pdf.GetY()
	d.pdf.SetXY(d.left+94, start+4.5)
	d.setFont("", 8.5, true)
	if d.cfg.ShowOpportunity {
		d.pdf.MultiCell(d.right-d.left-94, 4.8, q.OpportunityNo+"\n"+q.OpportunityName, "", "L", false)
	}
	if d.cfg.ShowSalesperson {
		d.pdf.SetX(d.left + 94)
		d.pdf.MultiCell(d.right-d.left-94, 4.8, "Salesperson: "+valueOrDash(q.SalesName), "", "L", false)
	}
	if leftBottom > d.pdf.GetY() {
		d.pdf.SetY(leftBottom)
	}
	d.pdf.Ln(5)
}

func customFieldText(value any) string {
	switch v := value.(type) {
	case nil:
		return "—"
	case string:
		if strings.TrimSpace(v) == "" {
			return "—"
		}
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(raw)
	}
}

func (d *quotationPDF) renderCustomFields(fields map[string]any) {
	if !d.cfg.ShowCustomFields || len(fields) == 0 {
		return
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	d.setFont("B", 8, true)
	d.pdf.CellFormat(0, 5, "Additional details", "", 1, "L", false, 0, "")
	for _, key := range keys {
		label := strings.TrimSpace(strings.ReplaceAll(key, "_", " "))
		text := label + ": " + customFieldText(fields[key])
		lines := d.pdf.SplitLines([]byte(text), d.right-d.left)
		d.ensure(float64(len(lines))*4.4 + 1)
		d.pdf.SetX(d.left)
		d.setFont("", 8, false)
		d.pdf.MultiCell(d.right-d.left, 4.4, text, "", "L", false)
	}
	d.pdf.Ln(4)
}

func (d *quotationPDF) renderItems(q QuotationDocument) {
	available := d.right - d.left
	if d.cfg.ShowItemCode {
		d.tableColumns = []pdfColumn{{"ITEM", available - 96, "L"}, {"CODE", 26, "L"}, {"QTY", 16, "R"}, {"RATE", 27, "R"}, {"AMOUNT", 27, "R"}}
	} else {
		d.tableColumns = []pdfColumn{{"ITEM", available - 70, "L"}, {"QTY", 16, "R"}, {"RATE", 27, "R"}, {"AMOUNT", 27, "R"}}
	}
	d.itemHeader()
	for i, item := range q.Items {
		values := []string{item.ItemName, formatQuantity(item.Qty), quotationMoney(d.cfg.CurrencyCode, item.UnitPrice), quotationMoney(d.cfg.CurrencyCode, item.LineTotal)}
		if d.cfg.ShowItemCode {
			values = []string{item.ItemName, valueOrDash(&item.ItemCode), formatQuantity(item.Qty), quotationMoney(d.cfg.CurrencyCode, item.UnitPrice), quotationMoney(d.cfg.CurrencyCode, item.LineTotal)}
		}
		maxLines := 1
		for j, value := range values {
			if n := len(d.pdf.SplitLines([]byte(value), d.tableColumns[j].width-3)); n > maxLines {
				maxLines = n
			}
		}
		lineHeight := 4.8
		if d.cfg.Layout == "compact" {
			lineHeight = 4.2
		}
		rowHeight := float64(maxLines)*lineHeight + 2
		if _, h := d.pdf.GetPageSize(); d.pdf.GetY()+rowHeight > h-17 {
			d.pdf.AddPage()
			d.itemHeader()
		}
		y := d.pdf.GetY()
		fill := d.cfg.TableStyle == "striped" && i%2 == 1
		if fill {
			d.pdf.SetFillColor(246, 248, 251)
		}
		for j, value := range values {
			col := d.tableColumns[j]
			x := d.left
			for k := 0; k < j; k++ {
				x += d.tableColumns[k].width
			}
			d.pdf.SetXY(x, y)
			d.setFont("", 8, true)
			border := "B"
			if d.cfg.TableStyle == "boxed" {
				border = "1"
			} else if d.cfg.TableStyle == "minimal" {
				border = "B"
			}
			if j == 0 {
				d.pdf.MultiCell(col.width, lineHeight, value, border, "L", fill)
			} else {
				d.pdf.CellFormat(col.width, rowHeight, value, border, 0, col.align, fill, 0, "")
			}
		}
		d.pdf.SetXY(d.left, y+rowHeight)
	}
	d.pdf.Ln(3)
}

func (d *quotationPDF) itemHeader() {
	d.ensure(11)
	d.pdf.SetX(d.left)
	d.pdf.SetFillColor(d.accent[0], d.accent[1], d.accent[2])
	d.pdf.SetTextColor(255, 255, 255)
	d.pdf.SetFont("SAPGo", "B", 7.5)
	for _, col := range d.tableColumns {
		d.pdf.CellFormat(col.width, 7, col.label, "", 0, col.align, true, 0, "")
	}
	d.pdf.Ln(7)
}

func (d *quotationPDF) renderTotal(total float64) {
	d.ensure(13)
	d.pdf.SetX(d.right - 78)
	d.setFont("B", 10, true)
	d.pdf.SetFillColor(241, 244, 248)
	d.pdf.CellFormat(38, 10, "TOTAL", "", 0, "R", true, 0, "")
	d.pdf.SetTextColor(d.accent[0], d.accent[1], d.accent[2])
	d.pdf.CellFormat(40, 10, quotationMoney(d.cfg.CurrencyCode, total), "", 1, "R", true, 0, "")
	d.pdf.Ln(5)
}

func (d *quotationPDF) renderTerms(q QuotationDocument) {
	if len(d.cfg.Terms) == 0 {
		return
	}
	d.ensure(16)
	d.setFont("B", 8.5, true)
	d.pdf.CellFormat(0, 5, "Terms & conditions", "", 1, "L", false, 0, "")
	for i, term := range d.cfg.Terms {
		text := fmt.Sprintf("%d. %s", i+1, term)
		lines := d.pdf.SplitLines([]byte(text), d.right-d.left-4)
		d.ensure(float64(len(lines))*4.3 + 1)
		d.pdf.SetX(d.left)
		d.setFont("", 7.8, false)
		d.pdf.MultiCell(d.right-d.left, 4.3, text, "", "L", false)
	}
}

func (d *quotationPDF) renderSignatures(q QuotationDocument) {
	d.ensure(34)
	d.pdf.Ln(13)
	y := d.pdf.GetY()
	d.pdf.SetDrawColor(150, 158, 170)
	d.pdf.Line(d.left, y, d.left+66, y)
	d.pdf.Line(d.right-66, y, d.right, y)
	d.pdf.Ln(2)
	d.setFont("", 8, false)
	d.pdf.CellFormat(82, 5, "Customer signature & seal", "", 0, "L", false, 0, "")
	company := d.cfg.CompanyName
	if company == "" {
		company = q.WorkspaceName
	}
	d.pdf.CellFormat(0, 5, "For "+company+" — "+d.cfg.SignatureLabel, "", 1, "R", false, 0, "")
}

func quotationMoney(currency string, amount float64) string {
	return fmt.Sprintf("%s %s", currency, strconv.FormatFloat(amount, 'f', 2, 64))
}

func formatQuantity(qty float64) string {
	return strconv.FormatFloat(qty, 'f', -1, 64)
}
