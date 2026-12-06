package handler

import (
	"context"

	"github.com/google/uuid"

	"project/services"
)

// accessibleProjectOrg resolves the opportunity's owning organization after
// verifying workspace and participant access. A user's home division must not
// hide a deal to which they are explicitly assigned.
func accessibleProjectOrg(ctx context.Context, db services.Querier, projectID string, p services.Principal) (uuid.UUID, error) {
	var orgID uuid.UUID
	restricted := p.Role == services.RoleLead || p.Role.IsFieldStaff()
	err := db.QueryRow(ctx, `
		SELECT pr.org_id FROM projects pr
		JOIN organizations po ON po.id=pr.org_id AND po.workspace_id=client_workspace_id($2)
		WHERE pr.id=$1::uuid AND (
		  pr.approver_id=$3 OR pr.salesperson_id=$3 OR pr.lead_source_user_id=$3 OR pr.created_by=$3
		  OR EXISTS(SELECT 1 FROM project_members own WHERE own.project_id=pr.id AND own.user_id=$3)
		  OR (NOT $4 AND org_in_subtree(pr.org_id,$2))
		)`, projectID, p.OrgID, p.UserID, restricted).Scan(&orgID)
	if err != nil {
		return uuid.Nil, services.NotFound("opportunity not found or not accessible")
	}
	return orgID, nil
}

// accessibleQuotationOrg applies the same participant rules to a quotation's
// parent opportunity and returns the organization used by the document tables.
func accessibleQuotationOrg(ctx context.Context, db services.Querier, quotationID string, p services.Principal) (uuid.UUID, error) {
	var projectID string
	if err := db.QueryRow(ctx, `SELECT q.project_id::text FROM quotations q
		JOIN organizations po ON po.id=q.org_id AND po.workspace_id=client_workspace_id($2)
		WHERE q.id=$1::uuid`, quotationID, p.OrgID).Scan(&projectID); err != nil {
		return uuid.Nil, services.NotFound("quotation not found")
	}
	return accessibleProjectOrg(ctx, db, projectID, p)
}
