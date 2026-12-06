package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"project/services"
)

// validateStageTransition enforces the target stage against current database
// values. It is used on request, approval and direct edits so none of those
// paths can bypass required fields or the caller's current workspace role.
func validateStageTransition(ctx context.Context, db services.Querier, orgID, userID uuid.UUID, projectID string, targetStageID uuid.UUID, closedAmountOverride ...*float64) error {
	var currentStageID *uuid.UUID
	var active bool
	var requiredRaw, allowedRaw, stageName, name, description, customRaw string
	var targetValue, closedAmount *float64
	var customerID, salespersonID, segmentID, verticalID *uuid.UUID
	var tentativeClose *string
	err := db.QueryRow(ctx, `SELECT pr.stage_id,sm.is_active,sm.required_fields::text,sm.allowed_roles::text,sm.name,
		pr.name,COALESCE(pr.description,''),pr.target_value,pr.customer_org_id,pr.salesperson_id,
		pr.tentative_close_date::text,pr.closed_amount,pr.segment_id,pr.vertical_id,pr.custom_fields::text
		FROM projects pr JOIN stage_master sm ON sm.id=$2 AND sm.workspace_id=client_workspace_id($3)
		WHERE pr.id=$1::uuid AND pr.org_id=$3`, projectID, targetStageID, orgID).Scan(
		&currentStageID, &active, &requiredRaw, &allowedRaw, &stageName, &name, &description,
		&targetValue, &customerID, &salespersonID, &tentativeClose, &closedAmount, &segmentID, &verticalID, &customRaw)
	if err != nil {
		return services.BadRequest("opportunity or active target stage was not found in your workspace")
	}
	if currentStageID != nil && *currentStageID == targetStageID {
		return nil
	}
	if !active {
		return services.BadRequest("the target stage is inactive")
	}
	var allowed []string
	if err := json.Unmarshal([]byte(allowedRaw), &allowed); err != nil {
		return services.BadRequest("the target stage has an invalid allowed-role configuration")
	}
	if len(allowed) > 0 {
		var permitted bool
		if err := db.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1 FROM users u LEFT JOIN roles ro ON ro.id=u.role_id AND ro.workspace_id=u.workspace_id
			WHERE u.id=$1 AND u.workspace_id=client_workspace_id($2) AND u.is_active
			  AND EXISTS (SELECT 1 FROM jsonb_array_elements_text((SELECT allowed_roles FROM stage_master WHERE id=$3)) configured
				WHERE configured.value IN (u.role::text,u.role_id::text,ro.name)))`, userID, orgID, targetStageID).Scan(&permitted); err != nil || !permitted {
			return services.Forbidden("your current role is not allowed to move opportunities into " + stageName)
		}
	}
	if len(closedAmountOverride) > 0 && closedAmountOverride[0] != nil {
		closedAmount = closedAmountOverride[0]
	}
	var required []string
	if err := json.Unmarshal([]byte(requiredRaw), &required); err != nil {
		return services.BadRequest("the target stage has an invalid required-field configuration")
	}
	custom := map[string]json.RawMessage{}
	_ = json.Unmarshal([]byte(customRaw), &custom)
	missing := []string{}
	for _, field := range required {
		present := false
		switch field {
		case "name":
			present = strings.TrimSpace(name) != ""
		case "description":
			present = strings.TrimSpace(description) != ""
		case "target_value":
			present = targetValue != nil
		case "customer_org_id":
			present = customerID != nil
		case "salesperson_id":
			present = salespersonID != nil
		case "tentative_close_date":
			present = tentativeClose != nil && *tentativeClose != ""
		case "closed_amount":
			present = closedAmount != nil
		case "segment_id":
			present = segmentID != nil
		case "vertical_id":
			present = verticalID != nil
		default:
			raw, ok := custom[field]
			present = ok && jsonValuePresent(raw)
		}
		if !present {
			missing = append(missing, field)
		}
	}
	if len(missing) > 0 {
		return services.BadRequest(fmt.Sprintf("stage %s requires: %s", stageName, strings.Join(missing, ", ")))
	}
	return nil
}

func jsonValuePresent(raw json.RawMessage) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return false
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed) != ""
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true // zero and false are deliberate, filled values.
	}
}
