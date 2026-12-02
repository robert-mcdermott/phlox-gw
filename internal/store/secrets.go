package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/robert-mcdermott/phlox-gw/internal/secrets"
)

// providerSecretColumns are the provider columns that hold credentials and
// are encrypted at rest.
var providerSecretColumns = []string{"api_key", "aws_secret_access_key", "aws_session_token", "bedrock_api_key", "gcp_credentials_json"}

// SetSecretBox enables encryption of provider credentials. Call
// ProtectStoredSecrets afterwards to encrypt values that are already stored.
func (s *Store) SetSecretBox(box *secrets.Box) {
	s.secrets = box
}

// providerSecretContext binds a sealed credential to its provider and column
// so it cannot be copied to another row or column and still decrypt.
func providerSecretContext(providerID, column string) string {
	return "providers/" + providerID + "/" + column
}

func providerSecretFields(p *Provider) map[string]*string {
	return map[string]*string{
		"api_key":               &p.APIKey,
		"aws_secret_access_key": &p.AWSSecretAccessKey,
		"aws_session_token":     &p.AWSSessionToken,
		"bedrock_api_key":       &p.BedrockAPIKey,
		"gcp_credentials_json":  &p.GCPCredentialsJSON,
	}
}

// sealProvider returns a copy of p with its credentials encrypted for storage.
func (s *Store) sealProvider(p Provider) (Provider, error) {
	if s.secrets == nil {
		return p, nil
	}
	for column, field := range providerSecretFields(&p) {
		sealed, err := s.secrets.Seal(*field, providerSecretContext(p.ID, column))
		if err != nil {
			return Provider{}, fmt.Errorf("encrypt provider %s %s: %w", p.ID, column, err)
		}
		*field = sealed
	}
	return p, nil
}

// openProvider decrypts the credentials of a provider read from the database.
func (s *Store) openProvider(p *Provider) error {
	for column, field := range providerSecretFields(p) {
		if *field == "" {
			continue
		}
		if s.secrets == nil {
			if secrets.IsSealed(*field) {
				return fmt.Errorf("provider %s %s: %w", p.ID, column, secrets.ErrNoKey)
			}
			continue
		}
		opened, err := s.secrets.Open(*field, providerSecretContext(p.ID, column))
		if err != nil {
			return fmt.Errorf("decrypt provider %s %s: %w", p.ID, column, err)
		}
		*field = opened
	}
	return nil
}

// SecretProtectionResult summarizes what ProtectStoredSecrets changed.
type SecretProtectionResult struct {
	// Encrypted counts credentials that were stored as plaintext.
	Encrypted int
	// Rekeyed counts credentials re-encrypted from a previous key.
	Rekeyed int
	// Discarded lists "provider/column" credentials that could not be
	// decrypted and were cleared because discardUnreadable was set.
	Discarded []string
}

// ProtectStoredSecrets brings every stored provider credential under the
// current key: plaintext values are encrypted and values sealed with a
// previous key are re-encrypted. It also proves that every stored credential
// can be decrypted, so a wrong or missing key is caught at startup instead of
// on the first gateway request.
//
// A credential that cannot be decrypted is an error unless discardUnreadable
// is set, in which case it is cleared so an administrator can enter it again.
func (s *Store) ProtectStoredSecrets(ctx context.Context, discardUnreadable bool) (SecretProtectionResult, error) {
	var result SecretProtectionResult
	if s.secrets == nil {
		return result, errors.New("no secrets key is configured")
	}
	type stored struct {
		providerID string
		values     []string
	}
	rows, err := s.query(ctx, `SELECT id, `+strings.Join(providerSecretColumns, ", ")+` FROM providers ORDER BY id`)
	if err != nil {
		return result, err
	}
	var providers []stored
	for rows.Next() {
		item := stored{values: make([]string, len(providerSecretColumns))}
		targets := []any{&item.providerID}
		for i := range item.values {
			targets = append(targets, &item.values[i])
		}
		if err := rows.Scan(targets...); err != nil {
			rows.Close()
			return result, err
		}
		providers = append(providers, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()

	for _, item := range providers {
		for i, column := range providerSecretColumns {
			current := item.values[i]
			if current == "" {
				continue
			}
			context := providerSecretContext(item.providerID, column)
			plaintext, err := s.secrets.Open(current, context)
			if err != nil {
				if !discardUnreadable {
					return result, fmt.Errorf("provider %s %s cannot be decrypted: %w", item.providerID, column, err)
				}
				if err := s.replaceProviderSecret(ctx, item.providerID, column, current, ""); err != nil {
					return result, err
				}
				result.Discarded = append(result.Discarded, item.providerID+"/"+column)
				continue
			}
			if !s.secrets.NeedsSeal(current) {
				continue
			}
			sealed, err := s.secrets.Seal(plaintext, context)
			if err != nil {
				return result, fmt.Errorf("encrypt provider %s %s: %w", item.providerID, column, err)
			}
			if err := s.replaceProviderSecret(ctx, item.providerID, column, current, sealed); err != nil {
				return result, err
			}
			if secrets.IsSealed(current) {
				result.Rekeyed++
			} else {
				result.Encrypted++
			}
		}
	}
	return result, nil
}

// replaceProviderSecret swaps one stored credential value for another. The
// update is conditional on the value still being the one that was read, so
// two nodes starting together, or an administrator saving a new credential
// at the same moment, cannot overwrite each other.
func (s *Store) replaceProviderSecret(ctx context.Context, providerID, column, from, to string) error {
	// column comes from providerSecretColumns, never from input.
	_, err := s.exec(ctx, `UPDATE providers SET `+column+` = ? WHERE id = ? AND `+column+` = ?`, to, providerID, from)
	return err
}
