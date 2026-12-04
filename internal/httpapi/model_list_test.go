package httpapi

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// Clients that set themselves up from the model list, such as "phlox-gw
// client", need each route's display name and context window.
func TestModelListDescribesEachRoute(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	user := store.User{ID: "user_list", Username: "list-user", Role: "user", PasswordHash: "unused", AuthProvider: "local", IsActive: true}
	if err := st.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := st.CreateProvider(ctx, store.Provider{ID: "upstream", Name: "Upstream", Type: "openai", BaseURL: "https://upstream.example.com/v1", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	for _, model := range []store.Model{
		{ID: "model_sized", ProviderID: "upstream", ModelID: "big", Route: "coding/default", DisplayName: "Coding default", ContextWindow: 128000, Enabled: true},
		{ID: "model_unsized", ProviderID: "upstream", ModelID: "small", Route: "chat/fast", Enabled: true},
	} {
		if err := st.CreateModel(ctx, model); err != nil {
			t.Fatalf("CreateModel: %v", err)
		}
	}
	handler, err := New(Options{
		Config:   config.Config{SessionSecret: "test-secret"},
		Store:    st,
		Frontend: fstest.MapFS{"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	created := jsonRequest(t, handler, http.MethodPost, "/api/api-keys", sessionToken(t, user), map[string]any{"name": "List key"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create key status = %d body = %s", created.Code, created.Body.String())
	}
	var key struct {
		Key string `json:"key"`
	}
	decodeRecorder(t, created, &key)

	resp := jsonRequest(t, handler, http.MethodGet, "/v1/models", key.Key, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var list struct {
		Data []struct {
			ID            string `json:"id"`
			Object        string `json:"object"`
			DisplayName   string `json:"phlox_display_name"`
			ContextWindow *int   `json:"phlox_context_window"`
		} `json:"data"`
	}
	decodeRecorder(t, resp, &list)
	got := map[string]struct {
		name   string
		window int
	}{}
	for _, item := range list.Data {
		if item.Object != "model" || item.ContextWindow == nil {
			t.Fatalf("unexpected entry: %+v", item)
		}
		got[item.ID] = struct {
			name   string
			window int
		}{item.DisplayName, *item.ContextWindow}
	}
	if entry := got["coding/default"]; entry.name != "Coding default" || entry.window != 128000 {
		t.Errorf("coding/default = %+v", entry)
	}
	// A route with no window on record reports 0, not a guess.
	if entry, ok := got["chat/fast"]; !ok || entry.window != 0 {
		t.Errorf("chat/fast = %+v (present: %v)", entry, ok)
	}
}
