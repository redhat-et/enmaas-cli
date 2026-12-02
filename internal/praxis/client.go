package praxis

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rcook/enmaas-cli/internal/httpapi"
)

const maxCatalogResponseBytes = 1 << 20

type Model struct {
	ID      string `json:"id"`
	Object  string `json:"object,omitempty"`
	Created *int64 `json:"created,omitempty"`
	OwnedBy string `json:"owned_by,omitempty"`
}

type ModelCatalog struct {
	Object string  `json:"object"`
	Data   []Model `json:"data"`
}

type Client struct {
	transport *httpapi.Client
	key       string
}

func New(server, key string, timeout time.Duration, pool *x509.CertPool) *Client {
	return &Client{
		transport: httpapi.NewWithCACertPool(server, key, timeout, pool),
		key:       key,
	}
}

// Models retrieves the OpenAI-format catalog advertised by the gateway.
func (client *Client) Models(ctx context.Context) (ModelCatalog, error) {
	if client.key == "" {
		return ModelCatalog{}, fmt.Errorf("gateway catalog requires a recipient inference key")
	}
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method:           http.MethodGet,
		Path:             "/v1/models",
		DisableRedirects: true,
		MaxResponseBytes: maxCatalogResponseBytes,
	})
	if status := response.StatusCode; status != 0 && status != http.StatusOK {
		return ModelCatalog{}, catalogStatusError(status)
	}
	if err != nil {
		if response.StatusCode == http.StatusOK {
			return ModelCatalog{}, fmt.Errorf("gateway catalog: HTTP 200: %w", err)
		}
		return ModelCatalog{}, fmt.Errorf("gateway catalog: %s", httpapi.Redact([]byte(err.Error()), client.key))
	}

	var catalog ModelCatalog
	if !utf8.Valid(response.Body) || json.Unmarshal(response.Body, &catalog) != nil || catalog.Object != "list" || catalog.Data == nil {
		return ModelCatalog{}, fmt.Errorf("gateway catalog: HTTP 200: invalid OpenAI model list")
	}
	for _, model := range catalog.Data {
		if strings.TrimSpace(model.ID) == "" || (model.Object != "" && model.Object != "model") {
			return ModelCatalog{}, fmt.Errorf("gateway catalog: HTTP 200: invalid model entry")
		}
		for _, value := range []string{model.ID, model.OwnedBy} {
			if strings.Contains(value, client.key) || strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) {
				return ModelCatalog{}, fmt.Errorf("gateway catalog: HTTP 200: unsafe model entry")
			}
		}
		if model.Created != nil && strconv.FormatInt(*model.Created, 10) == client.key {
			return ModelCatalog{}, fmt.Errorf("gateway catalog: HTTP 200: unsafe model entry")
		}
	}
	return catalog, nil
}

func catalogStatusError(status int) error {
	var detail string
	switch {
	case status >= 300 && status < 400:
		detail = "redirect refused"
	case status == http.StatusUnauthorized:
		detail = "gateway did not authenticate the recipient key"
	case status == http.StatusForbidden:
		detail = "gateway denied the catalog request"
	case status == http.StatusNotFound:
		detail = "catalog route unavailable at the selected gateway"
	default:
		detail = "expected HTTP 200"
	}
	return fmt.Errorf("gateway catalog: HTTP %d: %s", status, detail)
}
