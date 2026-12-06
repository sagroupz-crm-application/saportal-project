// Package routes — routes.go: project service endpoint registrations.
package routes

import (
	"net/http"

	"project/handler"
	"project/services"
)

// New builds the HTTP mux with all project routes wired.
func New(h *handler.Handler, jwtm *services.Manager) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", Health("project"))
	mux.HandleFunc("GET /openapi.yaml", OpenAPI)

	authed := func(next http.Handler) http.Handler {
		return Authn(jwtm)(RequireFeature(h.DB, "sales")(next))
	}
	editors := RequireRole(services.RoleHRAdmin, services.RoleManager, services.RoleLead)

	mux.Handle("GET /api/v1/clients", authed(http.HandlerFunc(h.ListClients)))
	mux.Handle("POST /api/v1/clients", authed(editors(http.HandlerFunc(h.CreateClient))))
	mux.Handle("PATCH /api/v1/clients/{id}", authed(editors(http.HandlerFunc(h.UpdateClient))))

	// Pre-opportunity lead lifecycle: capture, qualify, assign, follow up, convert.
	mux.Handle("GET /api/v1/leads", authed(http.HandlerFunc(h.ListLeads)))
	mux.Handle("POST /api/v1/leads", authed(http.HandlerFunc(h.CreateLead)))
	mux.Handle("GET /api/v1/leads/{id}", authed(http.HandlerFunc(h.GetLead)))
	mux.Handle("PATCH /api/v1/leads/{id}", authed(http.HandlerFunc(h.UpdateLead)))
	mux.Handle("POST /api/v1/leads/{id}/activities", authed(http.HandlerFunc(h.AddLeadActivity)))
	mux.Handle("POST /api/v1/leads/{id}/convert", authed(http.HandlerFunc(h.ConvertLead)))

	mux.Handle("GET /api/v1/projects", authed(http.HandlerFunc(h.ListProjects)))
	mux.Handle("POST /api/v1/projects", authed(http.HandlerFunc(h.CreateOpportunity))) // anyone can source; assigned to a salesperson
	mux.Handle("PATCH /api/v1/projects/{id}", authed(editors(http.HandlerFunc(h.UpdateProject))))
	mux.Handle("POST /api/v1/projects/{id}/assign", authed(
		RequireRole(services.RoleHRAdmin, services.RoleManager)(http.HandlerFunc(h.Assign))))
	mux.Handle("GET /api/v1/projects/{id}/members", authed(http.HandlerFunc(h.Members)))

	// Opportunity items: qty x price lines driving the target value.
	mux.Handle("GET /api/v1/projects/{id}/items", authed(http.HandlerFunc(h.ListOppItems)))
	mux.Handle("POST /api/v1/projects/{id}/items", authed(http.HandlerFunc(h.AddOppItem)))
	mux.Handle("PATCH /api/v1/opportunity-items/{id}", authed(http.HandlerFunc(h.UpdateOppItem)))
	mux.Handle("DELETE /api/v1/opportunity-items/{id}", authed(http.HandlerFunc(h.DeleteOppItem)))

	// Value-based approval matrix (vertical head / business head).
	mux.Handle("GET /api/v1/opportunity-approvals", authed(http.HandlerFunc(h.ListOppApprovals)))
	mux.Handle("POST /api/v1/opportunity-approvals/{id}/decide", authed(http.HandlerFunc(h.DecideOppApproval)))

	// Reusable quotation templates and immutable quotation documents.
	templateEditors := RequireRole(services.RoleHRAdmin)
	mux.Handle("GET /api/v1/quotation-templates", authed(http.HandlerFunc(h.ListQuotationTemplates)))
	mux.Handle("POST /api/v1/quotation-templates", authed(templateEditors(http.HandlerFunc(h.CreateQuotationTemplate))))
	mux.Handle("GET /api/v1/quotation-templates/{id}", authed(http.HandlerFunc(h.GetQuotationTemplate)))
	mux.Handle("GET /api/v1/quotation-templates/{id}/versions", authed(http.HandlerFunc(h.ListQuotationTemplateVersions)))
	mux.Handle("PATCH /api/v1/quotation-templates/{id}", authed(templateEditors(http.HandlerFunc(h.UpdateQuotationTemplate))))
	mux.Handle("DELETE /api/v1/quotation-templates/{id}", authed(templateEditors(http.HandlerFunc(h.DeleteQuotationTemplate))))
	mux.Handle("POST /api/v1/quotation-templates/{id}/status", authed(templateEditors(http.HandlerFunc(h.UpdateQuotationTemplateStatus))))
	mux.Handle("POST /api/v1/quotation-templates/{id}/restore", authed(templateEditors(http.HandlerFunc(h.RestoreQuotationTemplate))))
	mux.Handle("POST /api/v1/quotation-templates/{id}/default", authed(templateEditors(http.HandlerFunc(h.SetDefaultQuotationTemplate))))
	mux.Handle("POST /api/v1/projects/{id}/quotation", authed(http.HandlerFunc(h.CreateQuotation)))
	mux.Handle("GET /api/v1/projects/{id}/quotations", authed(http.HandlerFunc(h.ListQuotations)))
	mux.Handle("GET /api/v1/quotations/{id}", authed(http.HandlerFunc(h.GetQuotation)))
	mux.Handle("GET /api/v1/quotations/{id}/pdf", authed(http.HandlerFunc(h.DownloadQuotationPDF)))

	// Chat-style opportunity history.
	mux.Handle("GET /api/v1/projects/{id}/remarks", authed(http.HandlerFunc(h.ListRemarks)))
	mux.Handle("GET /api/v1/projects/{id}/approval-history", authed(http.HandlerFunc(h.ListOpportunityApprovalHistory)))
	mux.Handle("POST /api/v1/projects/{id}/remarks", authed(http.HandlerFunc(h.AddRemark)))

	mux.Handle("GET /api/v1/projects/{id}/contacts", authed(http.HandlerFunc(h.ListContacts)))
	mux.Handle("POST /api/v1/projects/{id}/contacts", authed(http.HandlerFunc(h.AddContact)))
	mux.Handle("DELETE /api/v1/contacts/{id}", authed(http.HandlerFunc(h.DeleteContact)))

	mux.Handle("GET /api/v1/projects/{id}/documents", authed(http.HandlerFunc(h.ListOppDocuments)))
	mux.Handle("POST /api/v1/projects/{id}/documents/sign-url", authed(http.HandlerFunc(h.SignOppUpload)))
	mux.Handle("GET /api/v1/opportunity-documents/{id}", authed(http.HandlerFunc(h.GetOppDocument)))
	mux.Handle("DELETE /api/v1/opportunity-documents/{id}", authed(http.HandlerFunc(h.DeleteOppDocument)))

	mux.Handle("POST /api/v1/projects/{id}/stage-request", authed(http.HandlerFunc(h.RequestStageChange)))
	mux.Handle("GET /api/v1/stage-requests", authed(http.HandlerFunc(h.ListStageRequests)))
	mux.Handle("POST /api/v1/stage-requests/{id}/decide", authed(
		RequireRole(services.RoleHRAdmin, services.RoleManager, services.RoleLead)(http.HandlerFunc(h.DecideStageRequest))))

	mux.Handle("GET /api/v1/projects/{id}/stages", authed(http.HandlerFunc(h.ListStages)))
	mux.Handle("POST /api/v1/projects/{id}/stages", authed(editors(http.HandlerFunc(h.CreateStage))))
	mux.Handle("PATCH /api/v1/stages/{id}", authed(editors(http.HandlerFunc(h.UpdateStage))))
	mux.Handle("POST /api/v1/stages/{id}/complete", authed(editors(http.HandlerFunc(h.CompleteStage))))

	mux.Handle("POST /api/v1/stages/{id}/documents/sign-url", authed(editors(http.HandlerFunc(h.SignUpload))))
	mux.Handle("GET /api/v1/documents/{id}", authed(http.HandlerFunc(h.GetDocument)))
	mux.Handle("DELETE /api/v1/documents/{id}", authed(editors(http.HandlerFunc(h.DeleteDocument))))

	// Product master: Segment → Vertical → Brand → Items.
	mux.Handle("GET /api/v1/products", authed(http.HandlerFunc(h.ListProductsTree)))
	mux.Handle("POST /api/v1/products", authed(editors(http.HandlerFunc(h.CreateProductNode))))
	mux.Handle("PATCH /api/v1/products/{id}", authed(editors(http.HandlerFunc(h.UpdateProductNode))))
	mux.Handle("DELETE /api/v1/products/{id}", authed(editors(http.HandlerFunc(h.DeleteProductNode))))

	// Unified record search for the command palette.
	mux.Handle("GET /api/v1/search", authed(http.HandlerFunc(h.Search)))

	// Salesperson targets (sales-feature gated like the rest of the sales API).
	mux.Handle("GET /api/v1/sales-targets/dashboard", authed(http.HandlerFunc(h.SalesTargetDashboard)))
	mux.Handle("GET /api/v1/sales-targets", authed(http.HandlerFunc(h.ListSalesTargets)))
	mux.Handle("POST /api/v1/sales-targets", authed(editors(http.HandlerFunc(h.CreateSalesTarget))))
	mux.Handle("PATCH /api/v1/sales-targets/{id}", authed(editors(http.HandlerFunc(h.UpdateSalesTarget))))
	mux.Handle("DELETE /api/v1/sales-targets/{id}", authed(editors(http.HandlerFunc(h.DeleteSalesTarget))))
	mux.Handle("PUT /api/v1/sales-targets/{id}/month-split", authed(editors(http.HandlerFunc(h.UpdateMonthSplit))))

	return Chain(mux, Logger, CORS, ClientIP)
}
