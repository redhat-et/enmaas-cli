// Package modelregistry implements the standalone operator model registry contract.
package modelregistry

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rcook/enmaas-cli/internal/httpapi"
)

type Definition struct {
	ID                  string  `json:"id"`
	Model               string  `json:"model"`
	Endpoint            string  `json:"endpoint"`
	Context             int     `json:"context"`
	Output              int     `json:"output"`
	Credential          string  `json:"credential"`
	InputUSDPerMillion  float64 `json:"input_usd_per_million"`
	OutputUSDPerMillion float64 `json:"output_usd_per_million"`
}

// UnmarshalJSON requires the complete definition, including explicitly zero rates.
func (d *Definition) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || len(fields) != 8 {
		return errors.New("invalid definition fields")
	}
	for _, key := range []string{"id", "model", "endpoint", "context", "output", "credential", "input_usd_per_million", "output_usd_per_million"} {
		v, ok := fields[key]
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errors.New("missing definition field")
		}
	}
	type plain Definition
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return errors.New("invalid definition")
	}
	*d = Definition(value)
	return nil
}

type Catalog struct {
	Models []Definition `json:"models"`
}
type Registration struct {
	Status string     `json:"status"`
	Model  Definition `json:"model"`
}
type Removal struct {
	Status string `json:"status"`
	ID     string `json:"id"`
}

var alias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$`)
var hostnameLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`)
var credentialAlias = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func ValidateID(id string) error {
	if !alias.MatchString(id) {
		return errors.New("model ID must match [A-Za-z0-9][A-Za-z0-9._:/-]{0,199}")
	}
	return nil
}

func (d Definition) Validate() error {
	if err := ValidateID(d.ID); err != nil {
		return err
	}
	if err := ValidateID(d.Model); err != nil {
		return fmt.Errorf("--upstream-model: %w", err)
	}
	if err := validateOrigin(d.Endpoint); err != nil {
		return errors.New("--endpoint must be an HTTP(S) origin without credentials, path, query or fragment")
	}
	if d.Output <= 0 || d.Context <= d.Output || d.Context > 262144 {
		return errors.New("require 0 < --output < --context <= 262144")
	}
	if !credentialAlias.MatchString(d.Credential) {
		return errors.New("--credential must be a preconfigured server-side alias matching [a-z][a-z0-9_-]{0,31}, never a key or file path")
	}
	for _, rate := range []float64{d.InputUSDPerMillion, d.OutputUSDPerMillion} {
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 999999.9999 {
			return errors.New("price rates must be finite and between 0 and 999999.9999 with at most 4 decimal places")
		}
		// Check the shortest decimal representation sent as JSON rather than
		// multiplying a binary float, which can reject valid rates like 0.0003.
		_, fraction, _ := strings.Cut(strconv.FormatFloat(rate, 'f', -1, 64), ".")
		if len(fraction) > 4 {
			return errors.New("price rates must have at most 4 decimal places")
		}
	}
	return nil
}

func validateOrigin(value string) error {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Path != "" || strings.ContainsAny(value, "?#\\ \t\r\n") {
		return errors.New("invalid origin")
	}
	host := u.Hostname()
	if strings.Contains(u.Host, "[") {
		if net.ParseIP(host) == nil || !strings.Contains(host, ":") {
			return errors.New("invalid host")
		}
	} else if net.ParseIP(host) == nil {
		if len(host) > 253 {
			return errors.New("invalid host")
		}
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || !hostnameLabel.MatchString(label) {
				return errors.New("invalid host")
			}
		}
	}
	if port := u.Port(); port != "" || strings.HasSuffix(u.Host, ":") {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			return errors.New("invalid port")
		}
	}
	return nil
}

// ValidateServer permits plaintext only at literal IPv4 loopback for SSH tunnels.
func ValidateServer(server string) error {
	if validateOrigin(server) != nil {
		return errors.New("registry --server must be an HTTP(S) origin without credentials, path, query or fragment")
	}
	u, _ := url.Parse(server)
	if u.Scheme == "http" && u.Hostname() != "127.0.0.1" {
		return errors.New("plaintext registry --server requires literal 127.0.0.1; use an SSH tunnel or HTTPS")
	}
	return nil
}

type Client struct {
	transport     *httpapi.Client
	server, token string
}

func New(server, token string, timeout time.Duration, pool *x509.CertPool) *Client {
	return &Client{httpapi.NewWithCACertPool(server, token, timeout, pool), server, token}
}

func (c *Client) request(ctx context.Context, method, path string, body, out any) error {
	if err := ValidateServer(c.server); err != nil {
		return err
	}
	if strings.TrimSpace(c.token) == "" || strings.ContainsAny(c.token, " \t\r\n") {
		return errors.New("registry requires a root operator bearer token via --token or ENMAAS_TOKEN")
	}
	failure := func(detail string) error {
		if method != http.MethodGet {
			return fmt.Errorf("registry mutation unconfirmed: %s; reconcile with models registered before retrying", detail)
		}
		return fmt.Errorf("registry: %s", detail)
	}
	response, err := c.transport.Do(ctx, httpapi.Request{Method: method, Path: path, Body: body, DisableRedirects: true, MaxResponseBytes: 1 << 20})
	if err != nil {
		if response.StatusCode != 0 {
			return failure(fmt.Sprintf("HTTP %d request failed", response.StatusCode))
		}
		return failure("request failed")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return failure(fmt.Sprintf("HTTP %d refused", response.StatusCode))
	}
	// Reject duplicate keys as well as unknown fields and trailing JSON. Never
	// include server-controlled response content in diagnostics.
	if !utf8.Valid(response.Body) || uniqueJSON(response.Body) != nil {
		return failure("invalid JSON receipt")
	}
	decoder := json.NewDecoder(bytes.NewReader(response.Body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil || decoder.Decode(new(any)) != io.EOF {
		return failure("invalid JSON receipt")
	}
	canonical, _ := json.Marshal(out)
	var values any
	_ = json.Unmarshal(canonical, &values)
	if containsSecret(values, c.token) {
		return failure("unsafe receipt")
	}
	return nil
}
func containsSecret(value any, secret string) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, secret)
	case float64:
		return strings.Contains(strconv.FormatFloat(v, 'f', -1, 64), secret)
	case map[string]any:
		for _, x := range v {
			if containsSecret(x, secret) {
				return true
			}
		}
	case []any:
		for _, x := range v {
			if containsSecret(x, secret) {
				return true
			}
		}
	}
	return false
}
func uniqueJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				seen := map[string]bool{}
				for dec.More() {
					key, e := dec.Token()
					if e != nil {
						return e
					}
					s, ok := key.(string)
					if !ok || seen[s] {
						return errors.New("duplicate key")
					}
					seen[s] = true
					if e = walk(); e != nil {
						return e
					}
				}
			case '[':
				for dec.More() {
					if e := walk(); e != nil {
						return e
					}
				}
			default:
				return errors.New("invalid JSON")
			}
			_, err = dec.Token()
		}
		return err
	}
	if err := walk(); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
func (c *Client) Models(ctx context.Context) (Catalog, error) {
	var out Catalog
	if err := c.request(ctx, "GET", "/api/v1/models", nil, &out); err != nil {
		return Catalog{}, err
	}
	if out.Models == nil {
		return Catalog{}, errors.New("registry: invalid model catalog")
	}
	seen := map[string]bool{}
	for _, d := range out.Models {
		if d.Validate() != nil || seen[d.ID] {
			return Catalog{}, errors.New("registry: invalid model definition")
		}
		seen[d.ID] = true
	}
	return out, nil
}
func (c *Client) Register(ctx context.Context, d Definition) (Registration, error) {
	if err := d.Validate(); err != nil {
		return Registration{}, err
	}
	var out Registration
	if err := c.request(ctx, "POST", "/api/v1/models", d, &out); err != nil {
		return Registration{}, err
	}
	if out.Status != "registered" || out.Model != d || out.Model.Validate() != nil {
		return Registration{}, errors.New("registry mutation unconfirmed: invalid registration receipt; reconcile with models registered before retrying")
	}
	return out, nil
}
func (c *Client) Unregister(ctx context.Context, id string) (Removal, error) {
	if err := ValidateID(id); err != nil {
		return Removal{}, err
	}
	var out Removal
	if err := c.request(ctx, "DELETE", "/api/v1/models/"+url.PathEscape(id), nil, &out); err != nil {
		return Removal{}, err
	}
	if out.Status != "removed" || out.ID != id {
		return Removal{}, errors.New("registry mutation unconfirmed: invalid removal receipt; reconcile with models registered before retrying")
	}
	return out, nil
}
