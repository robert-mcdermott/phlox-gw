package clienthelper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	phloxgw "github.com/robert-mcdermott/phlox-gw"
)

// requestTimeout bounds each call the helper makes to the gateway's own
// endpoints. They answer from the gateway itself, without calling a provider.
const requestTimeout = 10 * time.Second

// errKeyRejected reports that the gateway did not accept the API key.
var errKeyRejected = errors.New("the gateway rejected the API key")

// gateway calls the endpoints the helper needs on one gateway.
type gateway struct {
	baseURL string
	key     string
	client  *http.Client
}

type healthInfo struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Version string `json:"version"`
}

func (g gateway) get(ctx context.Context, path string, withKey bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "phlox-gw-client/"+strings.TrimPrefix(phloxgw.Version(), "v"))
	if withKey {
		req.Header.Set("Authorization", "Bearer "+g.key)
	}
	return g.client.Do(req)
}

// health confirms that the address answers as a Phlox-GW gateway.
func (g gateway) health(ctx context.Context) (healthInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	resp, err := g.get(ctx, "/api/health", false)
	if err != nil {
		return healthInfo{}, fmt.Errorf("could not reach %s: %w", g.baseURL, describeNetworkError(err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var info healthInfo
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &info) != nil || info.Name != "phlox-gw" {
		return healthInfo{}, fmt.Errorf("%s answered (HTTP %d) but not as a Phlox-GW gateway; check the address", g.baseURL, resp.StatusCode)
	}
	return info, nil
}

// models lists the gateway's routes as the key sees them.
func (g gateway) models(ctx context.Context) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	resp, err := g.get(ctx, "/v1/models", true)
	if err != nil {
		return nil, fmt.Errorf("could not reach %s: %w", g.baseURL, describeNetworkError(err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w: %s", errKeyRejected, gatewayErrorMessage(body, resp.StatusCode))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the gateway's model list failed: %s", gatewayErrorMessage(body, resp.StatusCode))
	}
	var list struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"phlox_display_name"`
			ContextWindow int    `json:"phlox_context_window"`
			Blocked       bool   `json:"phlox_blocked"`
			BlockedReason string `json:"phlox_blocked_reason"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("the gateway's model list was not valid JSON: %w", err)
	}
	models := make([]Model, 0, len(list.Data))
	for _, item := range list.Data {
		if item.ID == "" {
			continue
		}
		models = append(models, Model{ID: item.ID, Name: item.Name, ContextWindow: item.ContextWindow, Blocked: item.Blocked, BlockedReason: item.BlockedReason})
	}
	return models, nil
}

// gatewayErrorMessage extracts the message from a gateway error body.
func gatewayErrorMessage(body []byte, status int) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		return fmt.Sprintf("%s (HTTP %d)", parsed.Error.Message, status)
	}
	return fmt.Sprintf("HTTP %d", status)
}

// describeNetworkError removes the request URL that net/http prefixes to
// transport errors; callers already name the gateway.
func describeNetworkError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return fmt.Errorf("no answer within %s", requestTimeout)
		}
		return urlErr.Err
	}
	return err
}
