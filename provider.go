// Package xserverdomain implements Caddy's DNS-01 provider for XServer Domain API v1.
package xserverdomain

import (
	"context"
	"errors"
	"strings"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/libdns/libdns"
)

func init() { caddy.RegisterModule(Provider{}) }

// Provider only appends and deletes ACME challenge TXT records.
// APIToken may contain a Caddy environment placeholder. An omitted token uses
// XSERVER_DOMAIN_API_TOKEN. Configuration is immutable after provisioning.
type Provider struct {
	APIToken string `json:"api_token,omitempty"`

	token string
	// These overrides are private and used only by mock API tests.
	endpoint string
	client   doer
}

func (Provider) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "dns.providers.xserverdomain",
		New: func() caddy.Module { return new(Provider) },
	}
}

func (p *Provider) Provision(_ caddy.Context) error {
	token, err := p.apiToken()
	if err != nil {
		return err
	}
	p.token = token
	return nil
}

func (p *Provider) apiToken() (string, error) {
	if p.token != "" {
		return p.token, nil
	}
	configured := p.APIToken
	if configured == "" {
		configured = "{env.XSERVER_DOMAIN_API_TOKEN}"
	}
	token := caddy.NewReplacer().ReplaceAll(configured, "")
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("xserverdomain: a nonempty API token is required (XSERVER_DOMAIN_API_TOKEN)")
	}
	return token, nil
}

// UnmarshalCaddyfile accepts: xserverdomain [<api_token>]
// or: xserverdomain { api_token <api_token> }
func (p *Provider) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	for d.Next() {
		args := d.RemainingArgs()
		if len(args) > 1 {
			return d.Err("xserverdomain: expected at most one API token argument")
		}
		if len(args) == 1 {
			p.APIToken = args[0]
		}
		for d.NextBlock(0) {
			if d.Val() != "api_token" {
				return d.Err("xserverdomain: unknown option")
			}
			if p.APIToken != "" {
				return d.Err("xserverdomain: duplicate api_token")
			}
			if !d.AllArgs(&p.APIToken) {
				return d.Err("xserverdomain: api_token requires exactly one argument")
			}
		}
	}
	return nil
}

func (p *Provider) AppendRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	return p.change(ctx, zone, records, false)
}

func (p *Provider) DeleteRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	return p.change(ctx, zone, records, true)
}

var (
	_ caddy.Module          = (*Provider)(nil)
	_ caddy.Provisioner     = (*Provider)(nil)
	_ caddyfile.Unmarshaler = (*Provider)(nil)
	_ libdns.RecordAppender = (*Provider)(nil)
	_ libdns.RecordDeleter  = (*Provider)(nil)
)
