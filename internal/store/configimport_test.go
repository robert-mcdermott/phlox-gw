package store

import (
	"context"
	"errors"
	"testing"
)

func configChangeTestStore(t *testing.T) *Store {
	t.Helper()
	s := openSecretTestStore(t)
	s.SetSecretBox(secretTestBox(t, 1))
	ctx := context.Background()
	if err := s.CreateProvider(ctx, Provider{ID: "keep", Name: "Keep", Type: "openai", BaseURL: "https://keep.example/v1", APIKey: "sk-keep", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if err := s.CreateProvider(ctx, Provider{ID: "drop", Name: "Drop", Type: "openai", BaseURL: "https://drop.example/v1", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if err := s.CreateModel(ctx, Model{ID: "m_keep", ProviderID: "keep", ModelID: "a", Route: "keep/a", Enabled: true}); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	if err := s.CreateModel(ctx, Model{ID: "m_drop", ProviderID: "drop", ModelID: "b", Route: "drop/b", Enabled: true}); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	if err := s.CreateBudget(ctx, Budget{ID: "b_drop", ScopeType: "department", ScopeValue: "Sales", LimitUSD: 1, WarnPct: 90, IsActive: true}); err != nil {
		t.Fatalf("CreateBudget: %v", err)
	}
	if err := s.CreateRateLimit(ctx, RateLimit{ID: "l_drop", ScopeType: "provider", ScopeValue: "drop", RPMLimit: 1, IsActive: true}); err != nil {
		t.Fatalf("CreateRateLimit: %v", err)
	}
	return s
}

func configChangeTestSet() ConfigChangeSet {
	policy := DefaultGuardrailPolicy()
	policy.Enabled = true
	policy.OutputAction = "block"
	return ConfigChangeSet{
		DeleteRateLimitIDs: []string{"l_drop"},
		DeleteBudgetIDs:    []string{"b_drop"},
		DeleteModelIDs:     []string{"m_drop"},
		DeleteProviderIDs:  []string{"drop"},
		CreateProviders:    []Provider{{ID: "new", Name: "New", Type: "anthropic", BaseURL: "https://new.example", Enabled: true}},
		UpdateProviders:    []ProviderChange{{Provider: Provider{ID: "keep", Name: "Kept", Type: "openai", BaseURL: "https://kept.example/v1", Enabled: false}}},
		// Reuses the route and the scopes that the removals free.
		CreateModels:     []Model{{ID: "m_new", ProviderID: "new", ModelID: "c", Route: "drop/b", Enabled: true}},
		UpdateModels:     []Model{{ID: "m_keep", ProviderID: "keep", ModelID: "a2", Route: "keep/a", Enabled: true}},
		CreateBudgets:    []Budget{{ID: "b_new", ScopeType: "department", ScopeValue: "Sales", LimitUSD: 7, WarnPct: 90, IsActive: true}},
		CreateRateLimits: []RateLimit{{ID: "l_new", ScopeType: "provider", ScopeValue: "drop", RPMLimit: 9, IsActive: true}},
		Guardrails:       &policy,
	}
}

func TestApplyConfigChangeSetAppliesEveryChange(t *testing.T) {
	ctx := context.Background()
	s := configChangeTestStore(t)
	if err := s.ApplyConfigChangeSet(ctx, configChangeTestSet()); err != nil {
		t.Fatalf("ApplyConfigChangeSet: %v", err)
	}

	if _, err := s.GetProvider(ctx, "drop"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed provider lookup err = %v", err)
	}
	kept, err := s.GetProvider(ctx, "keep")
	if err != nil {
		t.Fatalf("GetProvider: %v", err)
	}
	if kept.Name != "Kept" || kept.BaseURL != "https://kept.example/v1" || kept.Enabled {
		t.Fatalf("updated provider = %+v", kept)
	}
	if kept.APIKey != "sk-keep" {
		t.Fatalf("an update that did not replace the stored key changed it to %q", kept.APIKey)
	}
	if raw := rawProviderSecrets(t, s, "keep")["api_key"]; raw == "sk-keep" {
		t.Fatal("the stored key is no longer encrypted")
	}
	route, err := s.ResolveModel(ctx, "drop/b")
	if err != nil || route.Model.ID != "m_new" || route.Provider.ID != "new" {
		t.Fatalf("route reused by a new model = %+v err = %v", route.Model, err)
	}
	updated, err := s.ResolveModelByID(ctx, "m_keep", false)
	if err != nil || updated.Model.ModelID != "a2" {
		t.Fatalf("updated model = %+v err = %v", updated.Model, err)
	}
	budgets, _ := s.ListBudgets(ctx)
	if len(budgets) != 1 || budgets[0].ID != "b_new" || budgets[0].LimitUSD != 7 {
		t.Fatalf("budgets = %+v", budgets)
	}
	limits, _ := s.ListRateLimits(ctx)
	if len(limits) != 1 || limits[0].ID != "l_new" || limits[0].RPMLimit != 9 {
		t.Fatalf("rate limits = %+v", limits)
	}
	policy, _ := s.GetGuardrailPolicy(ctx)
	if !policy.Enabled || policy.OutputAction != "block" {
		t.Fatalf("guardrail policy = %+v", policy)
	}
}

func TestApplyConfigChangeSetChangesNothingWhenOneChangeFails(t *testing.T) {
	ctx := context.Background()
	for name, breakIt := range map[string]func(*ConfigChangeSet){
		"a model on a provider that does not exist": func(c *ConfigChangeSet) {
			c.CreateModels = append(c.CreateModels, Model{ID: "m_orphan", ProviderID: "nowhere", ModelID: "x", Route: "orphan/x"})
		},
		"a route that is already taken": func(c *ConfigChangeSet) {
			c.CreateModels = append(c.CreateModels, Model{ID: "m_clash", ProviderID: "keep", ModelID: "x", Route: "keep/a"})
		},
		"an update to a rate limit that is gone": func(c *ConfigChangeSet) {
			c.UpdateRateLimits = append(c.UpdateRateLimits, RateLimit{ID: "l_missing", ScopeType: "user", ScopeValue: "u", RPMLimit: 1})
		},
		"a removal of a budget that is gone": func(c *ConfigChangeSet) {
			c.DeleteBudgetIDs = append(c.DeleteBudgetIDs, "b_missing")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := configChangeTestStore(t)
			changes := configChangeTestSet()
			breakIt(&changes)
			if err := s.ApplyConfigChangeSet(ctx, changes); err == nil {
				t.Fatal("ApplyConfigChangeSet succeeded")
			}

			providers, _ := s.ListProviders(ctx)
			if len(providers) != 2 {
				t.Fatalf("providers after a failed change set = %d, want the original 2", len(providers))
			}
			kept, _ := s.GetProvider(ctx, "keep")
			if kept.Name != "Keep" || !kept.Enabled {
				t.Fatalf("provider was changed by a failed change set: %+v", kept)
			}
			if route, err := s.ResolveModel(ctx, "drop/b"); err != nil || route.Model.ID != "m_drop" {
				t.Fatalf("model was changed by a failed change set: %+v err = %v", route.Model, err)
			}
			if budgets, _ := s.ListBudgets(ctx); len(budgets) != 1 || budgets[0].ID != "b_drop" {
				t.Fatalf("budgets were changed by a failed change set: %+v", budgets)
			}
			if limits, _ := s.ListRateLimits(ctx); len(limits) != 1 || limits[0].ID != "l_drop" {
				t.Fatalf("rate limits were changed by a failed change set: %+v", limits)
			}
			if policy, _ := s.GetGuardrailPolicy(ctx); policy.OutputAction == "block" {
				t.Fatalf("guardrail policy was changed by a failed change set: %+v", policy)
			}
			// The store still works after the rollback.
			if err := s.CreateBudget(ctx, Budget{ID: "b_after", ScopeType: "department", ScopeValue: "After", LimitUSD: 1, WarnPct: 90, IsActive: true}); err != nil {
				t.Fatalf("CreateBudget after rollback: %v", err)
			}
		})
	}
}
