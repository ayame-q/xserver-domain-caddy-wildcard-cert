package xserverdomain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/libdns/libdns"
)

const host = "_acme-challenge"
const path = "/example.com/dns"

type mockAPI struct {
	mu                   sync.Mutex
	records              []dnsRecord
	gets, posts, deletes int
	failAfter            string
}

func mockProvider(t *testing.T, initial ...dnsRecord) (*Provider, *mockAPI) {
	m := &mockAPI{records: append([]dnsRecord{}, initial...)}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("missing auth")
			w.WriteHeader(401)
			return
		}
		var reply any
		switch {
		case r.Method == "GET" && r.URL.Path == path:
			m.gets++
			reply = map[string]any{"records": m.records}
		case r.Method == "POST" && r.URL.Path == path:
			var rec dnsRecord
			if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&rec) != nil || rec.ID != 0 || rec.Type != "TXT" || rec.Host != host || rec.TTL < 60 {
				t.Error("unexpected POST")
				w.WriteHeader(422)
				return
			}
			m.posts++
			rec.ID = int64(100 + m.posts)
			rec.Content = `"` + rec.Content + `"`
			m.records = append(m.records, rec)
			reply = rec
		case r.Method == "DELETE":
			idx := slices.IndexFunc(m.records, func(rec dnsRecord) bool { return r.URL.Path == fmt.Sprintf("%s/%d", path, rec.ID) })
			if idx < 0 {
				t.Error("unknown ID")
				w.WriteHeader(404)
				return
			}
			m.deletes++
			m.records = slices.Delete(m.records, idx, idx+1)
			reply = map[string]string{"message": "deleted"}
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
			return
		}
		if m.failAfter == r.Method {
			m.failAfter = ""
			http.Error(w, "test-secret", 503)
			return
		}
		json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(s.Close)
	return &Provider{APIToken: "test-secret", endpoint: s.URL}, m
}

func challenge(value string) libdns.Record { return libdns.TXT{Name: host, Text: value} }

func TestParallelProviderInstances(t *testing.T) {
	initial := []dnsRecord{{1, "A", "www", "192.0.2.1", 3600}, {2, "TXT", host, "Token", 300}, {3, "TXT", host + ".sub", "token", 600}, {4, "TXT", host, "token2", 300}}
	p, m := mockProvider(t, initial...)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			provider := *p
			zone := []string{"Example.COM.", "example.com"}[i%2]
			value := []string{"token", "other"}[(i/2)%2]
			got, err := provider.AppendRecords(ctx, zone, []libdns.Record{challenge(value)})
			if err != nil || len(got) != 1 || got[0].RR().TTL != 300*time.Second || got[0].RR().Data != value {
				t.Errorf("append: %v %v", got, err)
			}
		})
	}
	wg.Wait()
	m.mu.Lock()
	if m.posts != 2 || len(m.records) != 6 {
		t.Errorf("duplicate or missing posts: %d", m.posts)
	}
	m.mu.Unlock()
	for i, value := range []string{"token", "token", "other"} {
		got, err := p.DeleteRecords(ctx, "example.com.", []libdns.Record{challenge(value)})
		if err != nil || len(got) != []int{1, 0, 1}[i] {
			t.Fatalf("delete: %v %v", got, err)
		}
		m.mu.Lock()
		if !slices.Equal(initial, m.records[:len(initial)]) || (i < 2 && (len(m.records) != 5 || m.records[4].Content != `"other"`)) || (i == 2 && len(m.records) != 4) {
			t.Error("unrelated records changed")
		}
		m.mu.Unlock()
	}
}

func TestRetryAfterAmbiguousWrite(t *testing.T) {
	p, m := mockProvider(t)
	for _, method := range []string{"POST", "DELETE"} {
		m.mu.Lock()
		m.failAfter = method
		m.mu.Unlock()
		op := p.AppendRecords
		if method == "DELETE" {
			op = p.DeleteRecords
		}
		for i := range 2 {
			got, err := op(t.Context(), "example.com", []libdns.Record{challenge("token")})
			if i == 0 {
				if err == nil || strings.Contains(err.Error(), "test-secret") {
					t.Fatal("expected sanitized error")
				}
			} else if err != nil || (method == "POST" && (len(got) != 1 || got[0].RR().TTL != time.Minute)) || (method == "DELETE" && len(got) != 0) {
				t.Fatalf("retry: %v %v", got, err)
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.posts != 1 || m.deletes != 1 || m.gets != 4 || len(m.records) != 0 {
		t.Error("unexpected retry")
	}
}

func TestIncompleteResponse(t *testing.T) {
	for _, body := range []string{`{}`, `{"records":null}`, `{"records":[{"host":"_acme-challenge","type":"TXT","content":"token"}]}`, "test-secret"} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				t.Error("unexpected write")
			}
			fmt.Fprint(w, body)
		}))
		p := Provider{APIToken: "test-secret", endpoint: s.URL}
		_, err := p.AppendRecords(t.Context(), "example.com", []libdns.Record{challenge("token")})
		s.Close()
		if err == nil || strings.Contains(err.Error(), "test-secret") {
			t.Fatal("expected sanitized error")
		}
	}
}
func TestRejectInvalidInputsBeforeAPI(t *testing.T) {
	p, m := mockProvider(t)
	for _, rec := range []libdns.Record{
		libdns.RR{Type: "A", Name: "_acme-challenge", Data: "192.0.2.1"},
		libdns.TXT{Name: "@", Text: "token"}, libdns.TXT{Name: "_acme-challenge.", Text: "token"},
		libdns.TXT{Name: "_acme-challenge", Text: "token\ntxt @ injected"},
		libdns.TXT{Name: "_acme-challenge", Text: "\"token\""}, nil,
	} {
		if _, err := p.AppendRecords(context.Background(), "example.com", []libdns.Record{rec}); err == nil {
			t.Fatal("invalid record accepted")
		}
	}
	if _, err := p.DeleteRecords(context.Background(), "../example.com", []libdns.Record{challenge("token")}); err == nil {
		t.Fatal("invalid zone accepted")
	}
	if m.gets != 0 || m.posts != 0 {
		t.Fatal("invalid request reached API")
	}
}

func TestCancelledLockWait(t *testing.T) {
	p, m := mockProvider(t)
	gate, _ := zoneLocks.LoadOrStore("example.com", make(chan struct{}, 1))
	gate.(chan struct{}) <- struct{}{}
	defer func() { <-gate.(chan struct{}) }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := p.AppendRecords(ctx, "example.com", []libdns.Record{challenge("token")})
	if !errors.Is(err, context.DeadlineExceeded) || m.gets != 0 {
		t.Fatalf("cancelled wait: %v", err)
	}
}

func TestAPIDeadline(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer s.Close()
	p := Provider{APIToken: "test-secret", endpoint: s.URL, client: s.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := p.AppendRecords(ctx, "example.com", []libdns.Record{challenge("token")})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("API ignored deadline: %v", err)
	}
}

func TestRedirectDoesNotForwardCredentials(t *testing.T) {
	received := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received = true }))
	defer target.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer s.Close()
	p := Provider{APIToken: "test-secret", endpoint: s.URL}
	_, err := p.AppendRecords(context.Background(), "example.com", []libdns.Record{challenge("token")})
	if err == nil || received {
		t.Fatal("redirect forwarded credentials")
	}
}

func TestCaddyfileAndEnvironment(t *testing.T) {
	t.Setenv("XSERVER_DOMAIN_API_TOKEN", "test-secret")
	for _, config := range []string{"xserverdomain", "xserverdomain {env.XSERVER_DOMAIN_API_TOKEN}", "xserverdomain {\n api_token {env.XSERVER_DOMAIN_API_TOKEN}\n}"} {
		var p Provider
		if err := p.UnmarshalCaddyfile(caddyfile.NewTestDispenser(config)); err != nil {
			t.Fatal(err)
		}
		if err := p.Provision(caddy.Context{}); err != nil {
			t.Fatal(err)
		}
		if p.token != "test-secret" {
			t.Fatal("environment token not resolved")
		}
		encoded, _ := json.Marshal(p)
		if strings.Contains(string(encoded), "test-secret") {
			t.Fatal("resolved secret serialized")
		}
	}
	for _, config := range []string{"xserverdomain a test-secret", "xserverdomain {\n unknown test-secret\n}", "xserverdomain {\n api_token a\n api_token test-secret\n}", "xserverdomain {\n api_token a test-secret\n}"} {
		var p Provider
		err := p.UnmarshalCaddyfile(caddyfile.NewTestDispenser(config))
		if err == nil {
			t.Fatal("invalid Caddyfile accepted")
		}
		if strings.Contains(err.Error(), "test-secret") {
			t.Fatal("parse error exposed secret")
		}
	}
	t.Setenv("XSERVER_DOMAIN_API_TOKEN", "")
	if err := (&Provider{}).Provision(caddy.Context{}); err == nil {
		t.Fatal("empty token accepted")
	}
}
