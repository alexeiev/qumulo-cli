// Package qumulo implements the Qumulo Core REST transport and filesystem API.
package qumulo

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Client struct {
	base  *url.URL
	http  *http.Client
	token string
}

func New(host, port, caFile, token string, timeout time.Duration) (*Client, error) {
	base := &url.URL{Scheme: "https", Host: net.JoinHostPort(host, port)}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("carregar certificados do sistema: %w", err)
		}
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("ler CA: %w", err)
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("o ficheiro da CA não contém certificados PEM válidos")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &Client{
		base: base, token: token,
		http: &http.Client{
			Transport: transport,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

type APIError struct {
	Status int
	Class  string
}

func (e *APIError) Error() string {
	if e.Class != "" {
		return fmt.Sprintf("Qumulo HTTP %d (%s)", e.Status, e.Class)
	}
	return fmt.Sprintf("Qumulo HTTP %d (%s)", e.Status, http.StatusText(e.Status))
}

func isEntryExists(err error) bool {
	var api *APIError
	return errors.As(err, &api) && (api.Class == "fs_entry_exists_error" || api.Status == http.StatusConflict)
}

// target resolves API paths and pagination links without forwarding credentials
// to another origin.
func (c *Client) target(endpoint string) (*url.URL, error) {
	target, err := url.Parse(endpoint)
	if err != nil || target.User != nil || target.Fragment != "" || target.Opaque != "" ||
		!strings.HasPrefix(target.Path, "/") || strings.HasPrefix(endpoint, "//") {
		return nil, errors.New("caminho REST inválido")
	}
	target = c.base.ResolveReference(target)
	if target.Scheme != c.base.Scheme || !strings.EqualFold(target.Host, c.base.Host) {
		return nil, errors.New("o endpoint REST deve pertencer ao cluster configurado")
	}
	return target, nil
}

func (c *Client) Request(ctx context.Context, method, endpoint, contentType string, body io.Reader, length int64, headers http.Header) (*http.Response, error) {
	target, err := c.target(endpoint)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	if length >= 0 {
		req.ContentLength = length
		if length == 0 && body != nil {
			req.Body = http.NoBody
		}
	}
	if headers != nil {
		req.Header = headers.Clone()
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	response, err := c.http.Do(req)
	if err != nil {
		// Avoid printing query parameters in errors.
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return nil, err
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}
	defer response.Body.Close()
	var details struct {
		Class string `json:"error_class"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&details)
	return nil, &APIError{Status: response.StatusCode, Class: details.Class}
}

func (c *Client) json(ctx context.Context, method, endpoint string, in, out any) (http.Header, error) {
	return c.jsonWithHeaders(ctx, method, endpoint, in, out, nil)
}

func (c *Client) jsonWithHeaders(ctx context.Context, method, endpoint string, in, out any, headers http.Header) (http.Header, error) {
	var body io.Reader
	var contentType string
	if in != nil {
		payload, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body, contentType = bytes.NewReader(payload), "application/json"
	}
	response, err := c.Request(ctx, method, endpoint, contentType, body, -1, headers)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, response.Body)
	} else {
		err = json.NewDecoder(response.Body).Decode(out)
	}
	return response.Header, err
}

func (c *Client) Login(ctx context.Context, user, password string) error {
	var session struct {
		Token string `json:"bearer_token"`
	}
	_, err := c.json(ctx, http.MethodPost, "/v1/session/login", map[string]string{
		"username": user, "password": password,
	}, &session)
	if err != nil {
		// The login response can reflect credentials. Report only its HTTP status.
		var api *APIError
		if errors.As(err, &api) {
			err = &APIError{Status: api.Status}
		}
		return fmt.Errorf("autenticação: %w", err)
	}
	if session.Token == "" {
		return errors.New("a API de autenticação devolveu um token vazio")
	}
	c.token = session.Token
	return nil
}
