package xserverdomain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/libdns/libdns"
)

const apiEndpoint = "https://api.xserver.ne.jp/v1/domain"
const operationTimeout = 30 * time.Second
const maxResponseBytes = 4 << 20

type doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Never forward credentials via redirects, even to another official endpoint.
var apiClient = &http.Client{
	Timeout:       operationTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Shared by all provider instances (including overlapping Caddy reloads).
// Entries live for the process lifetime: only configured zones create entries.
var zoneLocks sync.Map

var domainPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
var challengePattern = regexp.MustCompile(`^_acme-challenge(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
var valuePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)

func (p *Provider) change(ctx context.Context, zone string, records []libdns.Record, deleting bool) ([]libdns.Record, error) {
	zone = strings.ToLower(strings.TrimSuffix(zone, "."))
	if len(zone) > 253 || !domainPattern.MatchString(zone) {
		return nil, errors.New("xserverdomain: invalid zone (use an ASCII/Punycode domain)")
	}
	wanted := make([]libdns.TXT, 0, len(records))
	for _, record := range records {
		if record == nil {
			return nil, errors.New("xserverdomain: nil record")
		}
		rr := record.RR()
		name := strings.ToLower(rr.Name)
		if rr.Type != "TXT" || len(name) > 64 || !challengePattern.MatchString(name) || len(name)+len(zone)+1 > 253 || !valuePattern.MatchString(rr.Data) {
			return nil, errors.New("xserverdomain: only relative _acme-challenge TXT names and unquoted base64url values are supported")
		}
		wanted = append(wanted, libdns.TXT{Name: name, Text: rr.Data})
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	token, err := p.apiToken()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	lock, _ := zoneLocks.LoadOrStore(zone, make(chan struct{}, 1))
	gate := lock.(chan struct{})
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	path := "/" + zone + "/dns"
	var changed []libdns.Record
	for _, txt := range wanted {
		var list struct {
			Records []dnsRecord `json:"records"`
		}
		if err := p.request(ctx, token, http.MethodGet, path, nil, &list); err != nil {
			return changed, err
		}
		if list.Records == nil {
			return changed, errors.New("xserverdomain: missing DNS records")
		}
		ttl := 60
		found := false
		for _, r := range list.Records {
			if !r.sameHost(txt) {
				continue
			}
			if r.ID <= 0 || r.TTL < 1 || r.TTL > 86400 || r.Content == "" {
				return changed, errors.New("xserverdomain: invalid TXT record")
			}
			ttl = r.TTL
			if !r.matches(txt) {
				continue
			}
			found = true
			txt.TTL = time.Duration(r.TTL) * time.Second
			if deleting {
				if err := p.request(ctx, token, http.MethodDelete, fmt.Sprintf("%s/%d", path, r.ID), nil, nil); err != nil {
					return changed, err
				}
			}
			changed = append(changed, txt)
			// CertMagic expects one record even when a previous POST succeeded
			// but its response was lost.
			if !deleting {
				break
			}
		}
		if deleting || found {
			continue
		}
		if ttl < 60 {
			return changed, errors.New("xserverdomain: existing TXT TTL below API minimum")
		}
		add := dnsRecord{Host: txt.Name, Type: "TXT", Content: txt.Text, TTL: ttl}
		var created dnsRecord
		if err := p.request(ctx, token, http.MethodPost, path, add, &created); err != nil {
			return changed, err
		}
		if created.ID <= 0 || !created.matches(txt) || created.TTL != ttl {
			return changed, errors.New("xserverdomain: unexpected DNS creation response")
		}
		txt.TTL = time.Duration(ttl) * time.Second
		changed = append(changed, txt)
	}
	return changed, nil
}

type dnsRecord struct {
	ID      int64  `json:"id,omitempty"`
	Type    string `json:"type"`
	Host    string `json:"host"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
}

func (r dnsRecord) sameHost(txt libdns.TXT) bool {
	return r.Type == "TXT" && strings.EqualFold(r.Host, txt.Name)
}

func (r dnsRecord) matches(txt libdns.TXT) bool {
	return r.sameHost(txt) && (r.Content == txt.Text || r.Content == "\""+txt.Text+"\"")
}

func (p *Provider) request(ctx context.Context, token, method, path string, payload, result any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return errors.New("xserverdomain: cannot encode DNS settings")
		}
		body = bytes.NewReader(encoded)
	}
	endpoint := p.endpoint
	if endpoint == "" {
		endpoint = apiEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint+path, body)
	if err != nil {
		return errors.New("xserverdomain: cannot create API request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := p.client
	if client == nil {
		client = apiClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("xserverdomain: API transport failed; server state may be unknown")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// API error bodies may echo credentials or records. Never log/return them.
		return fmt.Errorf("xserverdomain: API %s failed (HTTP %d)", method, resp.StatusCode)
	}
	if result != nil {
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		if err != nil || len(data) > maxResponseBytes || json.Unmarshal(data, result) != nil {
			return errors.New("xserverdomain: invalid API response")
		}
	}
	return nil
}
