package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

func mustTrustedProxies(t *testing.T, values ...string) []netip.Prefix {
	t.Helper()
	prefixes, err := config.ParseTrustedProxies(values)
	if err != nil {
		t.Fatalf("ParseTrustedProxies(%v) returned error: %v", values, err)
	}
	return prefixes
}

func TestResolveClientIP(t *testing.T) {
	tests := []struct {
		name        string
		remoteAddr  string
		trusted     []string
		forwarded   []string
		realIP      string
		want        string
		wantIgnored bool
	}{
		{
			name:       "direct client without headers",
			remoteAddr: "203.0.113.7:51000",
			want:       "203.0.113.7",
		},
		{
			name:        "direct client cannot spoof X-Forwarded-For",
			remoteAddr:  "203.0.113.7:51000",
			forwarded:   []string{"10.9.9.9"},
			want:        "203.0.113.7",
			wantIgnored: true,
		},
		{
			name:        "direct client cannot spoof X-Real-IP",
			remoteAddr:  "203.0.113.7:51000",
			realIP:      "10.9.9.9",
			want:        "203.0.113.7",
			wantIgnored: true,
		},
		{
			name:        "untrusted peer is ignored even when other proxies are trusted",
			remoteAddr:  "203.0.113.7:51000",
			trusted:     []string{"127.0.0.1"},
			forwarded:   []string{"10.9.9.9"},
			want:        "203.0.113.7",
			wantIgnored: true,
		},
		{
			name:       "one trusted proxy",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1"},
			forwarded:  []string{"198.51.100.20"},
			want:       "198.51.100.20",
		},
		{
			name:       "client-supplied prefix is not trusted",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1"},
			forwarded:  []string{"1.2.3.4, 198.51.100.20"},
			want:       "198.51.100.20",
		},
		{
			name:       "multiple trusted proxies",
			remoteAddr: "10.0.0.5:40000",
			trusted:    []string{"10.0.0.0/8"},
			forwarded:  []string{"1.2.3.4, 198.51.100.20, 10.0.0.9"},
			want:       "198.51.100.20",
		},
		{
			name:       "repeated headers are read as one chain",
			remoteAddr: "10.0.0.5:40000",
			trusted:    []string{"10.0.0.0/8"},
			forwarded:  []string{"198.51.100.20", "10.0.0.9"},
			want:       "198.51.100.20",
		},
		{
			name:       "all entries trusted returns the leftmost",
			remoteAddr: "10.0.0.5:40000",
			trusted:    []string{"10.0.0.0/8"},
			forwarded:  []string{"10.0.0.7, 10.0.0.9"},
			want:       "10.0.0.7",
		},
		{
			name:       "IPv6 peer and client",
			remoteAddr: "[::1]:40000",
			trusted:    []string{"::1"},
			forwarded:  []string{"2001:db8::10"},
			want:       "2001:db8::10",
		},
		{
			name:       "bracketed IPv6 entry with port",
			remoteAddr: "[::1]:40000",
			trusted:    []string{"::1/128"},
			forwarded:  []string{"[2001:db8::10]:4711"},
			want:       "2001:db8::10",
		},
		{
			name:       "IPv4 entry with port",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1/32"},
			forwarded:  []string{"198.51.100.20:4711"},
			want:       "198.51.100.20",
		},
		{
			name:       "IPv4-mapped IPv6 peer matches an IPv4 range",
			remoteAddr: "[::ffff:127.0.0.1]:40000",
			trusted:    []string{"127.0.0.0/8"},
			forwarded:  []string{"198.51.100.20"},
			want:       "198.51.100.20",
		},
		{
			name:       "malformed entry falls back to the peer",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1"},
			forwarded:  []string{"<script>alert(1)</script>"},
			want:       "127.0.0.1",
		},
		{
			name:       "malformed entry stops at the last valid hop",
			remoteAddr: "10.0.0.5:40000",
			trusted:    []string{"10.0.0.0/8"},
			forwarded:  []string{"not-an-ip, 10.0.0.9"},
			want:       "10.0.0.9",
		},
		{
			name:       "oversized header falls back to the peer",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1"},
			forwarded:  []string{strings.Repeat("198.51.100.20, ", 200) + "198.51.100.21"},
			want:       "127.0.0.1",
		},
		{
			name:       "X-Real-IP from a trusted proxy",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1"},
			realIP:     "198.51.100.20",
			want:       "198.51.100.20",
		},
		{
			name:       "malformed X-Real-IP falls back to the peer",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1"},
			realIP:     "not-an-ip",
			want:       "127.0.0.1",
		},
		{
			name:       "X-Forwarded-For takes precedence over X-Real-IP",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1"},
			forwarded:  []string{"198.51.100.20"},
			realIP:     "198.51.100.99",
			want:       "198.51.100.20",
		},
		{
			name:       "trusted proxy without headers reports the proxy",
			remoteAddr: "127.0.0.1:40000",
			trusted:    []string{"127.0.0.1"},
			want:       "127.0.0.1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/health", nil)
			r.RemoteAddr = tt.remoteAddr
			for _, value := range tt.forwarded {
				r.Header.Add("X-Forwarded-For", value)
			}
			if tt.realIP != "" {
				r.Header.Set("X-Real-IP", tt.realIP)
			}

			got, ignored := resolveClientIP(r, mustTrustedProxies(t, tt.trusted...))

			if got != tt.want {
				t.Fatalf("client IP = %q, want %q", got, tt.want)
			}
			if ignored != tt.wantIgnored {
				t.Fatalf("ignored forwarding = %v, want %v", ignored, tt.wantIgnored)
			}
		})
	}
}

func TestResolveClientIPUnparseableRemoteAddr(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	r.RemoteAddr = "@"
	r.Header.Set("X-Forwarded-For", "198.51.100.20")

	got, ignored := resolveClientIP(r, mustTrustedProxies(t, "127.0.0.1"))

	if got != "@" {
		t.Fatalf("client IP = %q, want the raw remote address", got)
	}
	if !ignored {
		t.Fatal("expected forwarding headers to be reported as ignored")
	}
}

func TestAuditLogClientIPHonorsTrustedProxies(t *testing.T) {
	tests := []struct {
		name    string
		trusted []string
		want    string
	}{
		// httptest requests arrive from 192.0.2.1.
		{name: "untrusted peer cannot spoof the audit address", want: "192.0.2.1"},
		{name: "trusted proxy supplies the client address", trusted: []string{"192.0.2.0/24"}, want: "198.51.100.20"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer st.Close()
			admin := store.User{ID: "user_admin", Username: "admin", Role: "admin", PasswordHash: "unused", AuthProvider: "local", IsActive: true}
			if err := st.CreateUser(context.Background(), admin); err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			handler, err := New(Options{
				Config: config.Config{SessionSecret: "test-secret", TrustedProxies: mustTrustedProxies(t, tt.trusted...)},
				Store:  st,
				Frontend: fstest.MapFS{
					"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")},
				},
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			headers := map[string]string{
				"Authorization":   "Bearer " + sessionToken(t, admin),
				"X-Forwarded-For": "198.51.100.20",
			}
			resp := jsonRequestWithHeaders(t, handler, http.MethodPost, "/api/admin/users", headers, map[string]any{
				"username":     "audit_ip_user",
				"password":     "Passw0rd!",
				"email":        "audit_ip_user@localhost",
				"display_name": "Audit IP User",
				"department":   "Audit",
				"role":         "user",
			})
			if resp.Code != http.StatusCreated {
				t.Fatalf("create user status = %d body = %s", resp.Code, resp.Body.String())
			}

			items, err := st.ListAuditLogs(context.Background(), 20)
			if err != nil {
				t.Fatalf("ListAuditLogs: %v", err)
			}
			for _, item := range items {
				if item.Action == "user.create" {
					if item.IPAddress != tt.want {
						t.Fatalf("audit IP = %q, want %q", item.IPAddress, tt.want)
					}
					return
				}
			}
			t.Fatalf("did not find user.create audit event in %#v", items)
		})
	}
}
