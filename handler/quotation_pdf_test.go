package handler

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func sampleQuotationDocument() QuotationDocument {
	customer, sales := "Example Customer Pvt Ltd", "A. Salesperson"
	config := DefaultQuotationTemplateConfig()
	config.CompanyName = "SA Groups"
	config.CompanySubtitle = "Industrial solutions\nChennai, Tamil Nadu"
	config.HeaderNote = "Budgetary offer prepared for review."
	config.Terms = []string{"Payment according to the agreed commercial schedule.", "Delivery timeline begins after technical and commercial approval."}
	return QuotationDocument{
		ID: uuid.New(), QuoteNumber: "Q/O/130/2627/SA/D/0001", Status: "draft", Total: 147500,
		CreatedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC), ProjectID: uuid.New(),
		OpportunityNo: "O/130/2627/SA/D/0001", OpportunityName: "Plant modernization with a deliberately long opportunity name",
		CustomerName: &customer, SalesName: &sales, WorkspaceName: "SA Groups",
		CustomFields: map[string]any{"delivery_weeks": 6, "reference": "Customer RFQ-42"},
		Template:     QuotationTemplateSnapshot{Name: "Regression template", Version: 3, Config: config},
		Items: []QuotationDocumentItem{
			{ItemName: "Industrial controller with extended configuration and installation accessories for a long item description", ItemCode: "CTRL-001", Qty: 2, UnitPrice: 55000, LineTotal: 110000},
			{ItemName: "Commissioning", ItemCode: "SVC-002", Qty: 1, UnitPrice: 37500, LineTotal: 37500},
		},
	}
}

func TestRenderQuotationPDF(t *testing.T) {
	for _, layout := range []string{"modern", "classic", "compact"} {
		t.Run(layout, func(t *testing.T) {
			q := sampleQuotationDocument()
			q.Template.Config.Layout = layout
			q.Template.Config.TableStyle = map[string]string{"modern": "striped", "classic": "boxed", "compact": "minimal"}[layout]
			content, err := renderQuotationPDF(q)
			if err != nil {
				t.Fatalf("renderQuotationPDF: %v", err)
			}
			if !bytes.HasPrefix(content, []byte("%PDF-")) {
				t.Fatalf("missing PDF signature")
			}
			if len(content) < 10000 {
				t.Fatalf("unexpectedly small PDF: %d bytes", len(content))
			}
			if !bytes.Contains(content, []byte("%%EOF")) {
				t.Fatalf("missing PDF trailer")
			}
		})
	}
}

func TestRenderQuotationPDFManyItems(t *testing.T) {
	q := sampleQuotationDocument()
	for i := 0; i < 45; i++ {
		q.Items = append(q.Items, QuotationDocumentItem{ItemName: "Additional configured item with wrapping description", ItemCode: "ITEM-LONG-CODE", Qty: 1, UnitPrice: 1250.50, LineTotal: 1250.50})
	}
	content, err := renderQuotationPDF(q)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(content, []byte("%PDF-")) || len(content) < 20000 {
		t.Fatalf("invalid multipage PDF")
	}
}

func TestQuotationTemplateValidation(t *testing.T) {
	config := DefaultQuotationTemplateConfig()
	config.AccentColor = "red;script"
	if err := normalizeQuotationTemplateConfig(&config); err == nil {
		t.Fatal("expected invalid color")
	}
	config = DefaultQuotationTemplateConfig()
	config.Layout = "unknown"
	if err := normalizeQuotationTemplateConfig(&config); err == nil {
		t.Fatal("expected invalid layout")
	}
}

func TestSafeQuotationFilename(t *testing.T) {
	got := safeQuotationFilename("Q/130/..\\bad\r\nHeader")
	if strings.ContainsAny(got, "/\\\r\n") {
		t.Fatalf("unsafe filename %q", got)
	}
	if got == "quotation" {
		t.Fatal("expected normalized quote number")
	}
}
