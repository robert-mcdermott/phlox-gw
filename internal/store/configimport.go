package store

import (
	"context"
	"fmt"
)

// ConfigChangeSet is a set of configuration changes to apply together. It is
// built from a configuration import after the import has been checked against
// what is stored.
type ConfigChangeSet struct {
	DeleteRateLimitIDs []string
	DeleteBudgetIDs    []string
	DeleteModelIDs     []string
	DeleteProviderIDs  []string

	CreateProviders []Provider
	UpdateProviders []ProviderChange
	CreateModels    []Model
	UpdateModels    []Model
	CreateBudgets   []Budget
	UpdateBudgets   []Budget

	CreateRateLimits []RateLimit
	UpdateRateLimits []RateLimit

	// Guardrails replaces the guardrail policy when it is not nil.
	Guardrails *GuardrailPolicy
}

// ProviderChange is an update to a stored provider. Secrets marks the stored
// credentials the update overwrites; the rest are kept.
type ProviderChange struct {
	Provider Provider
	Secrets  ProviderSecretUpdate
}

// ApplyConfigChangeSet applies every change in one transaction. If any change
// cannot be applied, because the stored configuration no longer matches what
// the change set was built from, nothing is changed and the error says which
// change failed.
func (s *Store) ApplyConfigChangeSet(ctx context.Context, changes ConfigChangeSet) error {
	return s.inTx(ctx, func(tx *Store) error {
		// Removals come first so that the names and scopes they free can be
		// reused by what is created afterwards.
		for _, id := range changes.DeleteRateLimitIDs {
			if err := tx.DeleteRateLimit(ctx, id); err != nil {
				return fmt.Errorf("delete rate limit %s: %w", id, err)
			}
		}
		for _, id := range changes.DeleteBudgetIDs {
			if err := tx.DeleteBudget(ctx, id); err != nil {
				return fmt.Errorf("delete budget %s: %w", id, err)
			}
		}
		for _, id := range changes.DeleteModelIDs {
			if err := tx.deleteRow(ctx, "models", id); err != nil {
				return fmt.Errorf("delete model %s: %w", id, err)
			}
		}
		for _, id := range changes.DeleteProviderIDs {
			if err := tx.deleteRow(ctx, "providers", id); err != nil {
				return fmt.Errorf("delete provider %s: %w", id, err)
			}
		}
		for _, p := range changes.CreateProviders {
			if err := tx.CreateProvider(ctx, p); err != nil {
				return fmt.Errorf("create provider %s: %w", p.ID, err)
			}
		}
		for _, change := range changes.UpdateProviders {
			if err := tx.UpdateProvider(ctx, change.Provider, change.Secrets); err != nil {
				return fmt.Errorf("update provider %s: %w", change.Provider.ID, err)
			}
		}
		for _, m := range changes.CreateModels {
			if err := tx.CreateModel(ctx, m); err != nil {
				return fmt.Errorf("create model %s: %w", m.Route, err)
			}
		}
		for _, m := range changes.UpdateModels {
			if err := tx.UpdateModel(ctx, m); err != nil {
				return fmt.Errorf("update model %s: %w", m.Route, err)
			}
		}
		for _, b := range changes.CreateBudgets {
			if err := tx.CreateBudget(ctx, b); err != nil {
				return fmt.Errorf("create %s budget %s: %w", b.ScopeType, b.ScopeValue, err)
			}
		}
		for _, b := range changes.UpdateBudgets {
			if err := tx.UpdateBudget(ctx, b); err != nil {
				return fmt.Errorf("update %s budget %s: %w", b.ScopeType, b.ScopeValue, err)
			}
		}
		for _, rl := range changes.CreateRateLimits {
			if err := tx.CreateRateLimit(ctx, rl); err != nil {
				return fmt.Errorf("create %s rate limit %s: %w", rl.ScopeType, rl.ScopeValue, err)
			}
		}
		for _, rl := range changes.UpdateRateLimits {
			if err := tx.UpdateRateLimit(ctx, rl); err != nil {
				return fmt.Errorf("update %s rate limit %s: %w", rl.ScopeType, rl.ScopeValue, err)
			}
		}
		if changes.Guardrails != nil {
			if _, err := tx.UpdateGuardrailPolicy(ctx, *changes.Guardrails); err != nil {
				return fmt.Errorf("update guardrail policy: %w", err)
			}
		}
		return nil
	})
}

// deleteRow removes one row by ID. table is always a literal from this
// package, never input.
func (s *Store) deleteRow(ctx context.Context, table, id string) error {
	res, err := s.exec(ctx, `DELETE FROM `+table+` WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
