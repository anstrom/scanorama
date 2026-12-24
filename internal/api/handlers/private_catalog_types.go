package handlers

import (
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

type privateCatalogRuleInput struct {
	ID       string             `json:"id" validate:"required"`
	YAML     string             `json:"yaml" validate:"required"`
	Override *products.Override `json:"override,omitempty"`
}

type privateCatalogRuleResponse struct {
	ID       string             `json:"id"`
	YAML     string             `json:"yaml"`
	Override *products.Override `json:"override,omitempty"`
	Disabled bool               `json:"disabled"`
}

type privateCatalogDiagnostic struct {
	Source  products.Source `json:"source" validate:"required"`
	Message string          `json:"message" validate:"required"`
	// Recovery says how to repair a rejected rule or layer. It is absent when
	// the message is only a notice.
	Recovery string `json:"recovery,omitempty"`
}

type privateCatalogEntry struct {
	Source  products.Source `json:"source"`
	Version string          `json:"version"`
}

type privateCatalogListResponse struct {
	Revision    string                         `json:"revision"`
	Rules       []privateCatalogRuleResponse   `json:"rules"`
	Diagnostics []privateCatalogDiagnostic     `json:"diagnostics"`
	Entries     map[string]privateCatalogEntry `json:"entries"`
	CanRollback bool                           `json:"can_rollback"`
}

type privateCatalogPreviewRequest struct {
	Revision string `json:"revision" validate:"required"`
	Action   string `json:"action" validate:"required" enums:"upsert,disable,disable-all,enable,rollback"`

	Rule       *privateCatalogRuleInput `json:"rule,omitempty"`
	RuleID     string                   `json:"rule_id,omitempty"`
	TargetHost *uuid.UUID               `json:"target_host,omitempty" format:"uuid"`
}

type privateCatalogMatch struct {
	ProductID string          `json:"product_id"`
	Source    products.Source `json:"source"`
	Ambiguous bool            `json:"ambiguous"`
	Platforms []string        `json:"platforms"`
}

type privateCatalogLookupResponse struct {
	Revision           string                `json:"revision"`
	Match              privateCatalogMatch   `json:"match"`
	PlatformCandidates []products.ProductRef `json:"platform_candidates"`
	// Manual is true when a user set or confirmed the host's device type.
	Manual bool `json:"manual"`
}

type privateCatalogTarget struct {
	HostID uuid.UUID           `json:"host_id" format:"uuid"`
	Before privateCatalogMatch `json:"before"`
	After  privateCatalogMatch `json:"after"`
	// Manual is true when a user set or confirmed the host's device type.
	Manual bool `json:"manual"`
}

type privateCatalogImpact struct {
	Evaluated         int `json:"evaluated"`
	Affected          int `json:"affected"`
	UnrelatedAffected int `json:"unrelated_affected"`
	// ManualAffected counts the affected hosts whose device type a user set or
	// confirmed.
	ManualAffected int `json:"manual_affected"`
}

type privateCatalogChange struct {
	ID     string                      `json:"id"`
	Before *privateCatalogRuleResponse `json:"before,omitempty"`
	After  *privateCatalogRuleResponse `json:"after,omitempty"`
}

type privateCatalogPreviewResponse struct {
	Handle    string                        `json:"handle"`
	ExpiresAt time.Time                     `json:"expires_at"`
	Revision  string                        `json:"revision"`
	Action    services.PrivateCatalogAction `json:"action"`
	Changes   []privateCatalogChange        `json:"changes"`
	Impact    privateCatalogImpact          `json:"impact"`
	Target    *privateCatalogTarget         `json:"target,omitempty"`
	// Diagnostics describes the catalog after saving. An entry with a recovery
	// is a rule that would not take effect; the others are notices.
	Diagnostics []privateCatalogDiagnostic `json:"diagnostics" validate:"required"`
}

type privateCatalogConfirmRequest struct {
	Handle string `json:"handle" validate:"required"`
}

type privateCatalogConfirmResponse struct {
	Revision string `json:"revision"`
}

func (p *privateCatalogPreviewRequest) input() services.PrivateCatalogRequest {
	input := services.PrivateCatalogRequest{
		Revision: p.Revision, Action: services.PrivateCatalogAction(p.Action), RuleID: p.RuleID,
	}
	if p.Rule != nil {
		input.Rule = &products.LocalRule{ID: p.Rule.ID, YAML: p.Rule.YAML, Override: p.Rule.Override}
	}
	if p.TargetHost != nil {
		input.TargetHost = *p.TargetHost
	}
	return input
}

func privateCatalogRuleFrom(rule *products.LocalRule) *privateCatalogRuleResponse {
	if rule == nil {
		return nil
	}
	return &privateCatalogRuleResponse{ID: rule.ID, YAML: rule.YAML, Override: rule.Override, Disabled: rule.Disabled}
}

func catalogDiagnosticsFrom(list []products.Diagnostic) []privateCatalogDiagnostic {
	diagnostics := make([]privateCatalogDiagnostic, 0, len(list))
	for _, diagnostic := range list {
		diagnostics = append(diagnostics, privateCatalogDiagnostic{
			Source: diagnostic.Source, Message: diagnostic.SafeMessage(), Recovery: diagnostic.Recovery,
		})
	}
	return diagnostics
}

func privateCatalogListFrom(list services.PrivateCatalogList) privateCatalogListResponse {
	rules := make([]privateCatalogRuleResponse, 0, len(list.Rules))
	for i := range list.Rules {
		rules = append(rules, *privateCatalogRuleFrom(&list.Rules[i]))
	}
	entries := make(map[string]privateCatalogEntry, len(list.Entries))
	for id, entry := range list.Entries {
		entries[id] = privateCatalogEntry{Source: entry.Source, Version: entry.Version}
	}
	return privateCatalogListResponse{
		Revision: list.Revision, Rules: rules, Diagnostics: catalogDiagnosticsFrom(list.Diagnostics),
		Entries: entries, CanRollback: list.CanRollback,
	}
}

func privateMatchFrom(match services.PrivateProductMatch) privateCatalogMatch {
	platforms := match.Platforms
	if platforms == nil {
		platforms = make([]string, 0)
	}
	return privateCatalogMatch{
		ProductID: match.ProductID, Source: match.Source, Ambiguous: match.Ambiguous, Platforms: platforms,
	}
}

func privateCatalogPreviewFrom(result *services.PrivateCatalogProposal) privateCatalogPreviewResponse {
	changes := make([]privateCatalogChange, 0, len(result.Changes))
	for _, change := range result.Changes {
		changes = append(changes, privateCatalogChange{
			ID: change.ID, Before: privateCatalogRuleFrom(change.Before), After: privateCatalogRuleFrom(change.After),
		})
	}
	response := privateCatalogPreviewResponse{
		Handle: result.Handle, ExpiresAt: result.ExpiresAt, Revision: result.Revision, Action: result.Action,
		Changes: changes, Impact: privateCatalogImpact(result.Impact),
		Diagnostics: catalogDiagnosticsFrom(result.Diagnostics),
	}
	if target := result.Target; target != nil {
		response.Target = &privateCatalogTarget{
			HostID: target.HostID, Before: privateMatchFrom(target.Before),
			After: privateMatchFrom(target.After), Manual: target.Manual,
		}
	}
	return response
}
