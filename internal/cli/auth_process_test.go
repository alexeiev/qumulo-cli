package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHeadlessAuthentication(t *testing.T) {
	const child = "QUMULO_TEST_AUTH_PROCESS"
	if os.Getenv(child) == "1" {
		if err := Run(context.Background(), os.Args[3:], os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	const primary = "primary-test-secret"
	const alias = "alias-test-secret"
	const saved = "  saved-test-secret  "
	const rejected = "rejected-test-secret"
	const token = "existing-test-token"
	session := map[string]string{primary: "primary-session", alias: "alias-session", saved: "saved-session"}
	var requests, logins atomic.Int32
	authorization := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == http.MethodPost && r.URL.Path == "/v1/session/login" {
			logins.Add(1)
			var credentials map[string]string
			if json.NewDecoder(r.Body).Decode(&credentials) != nil || credentials["username"] != "operator" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			secret := credentials["password"]
			if bearer := session[secret]; bearer != "" {
				json.NewEncoder(w).Encode(map[string]string{"bearer_token": bearer})
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"message": secret, "error_class": secret})
			return
		}
		if r.URL.Path != "/v1/probe" || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		select {
		case authorization <- r.Header.Get("Authorization"):
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprintln(w, "authenticated")
	}))
	defer server.Close()

	dir := t.TempDir()
	ca := filepath.Join(dir, "server.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	input, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer writer.Close()

	for _, test := range []struct {
		name        string
		env         map[string]string
		profile     bool
		bearer      string
		errorText   string
		wantLogins  int32
		wantRequest int32
	}{
		{name: "token", env: map[string]string{"QQ_TOKEN": token}, bearer: token, wantRequest: 1},
		{name: "ambiente", env: map[string]string{"QQ_PASSWORD": primary}, bearer: session[primary], wantLogins: 1, wantRequest: 2},
		{name: "alias", env: map[string]string{passwordKey: alias}, bearer: session[alias], wantLogins: 1, wantRequest: 2},
		{name: "perfil", profile: true, bearer: session[saved], wantLogins: 1, wantRequest: 2},
		{name: "token antes da palavra-passe", env: map[string]string{"QQ_TOKEN": token, "QQ_PASSWORD": rejected, passwordKey: alias}, profile: true, bearer: token, wantRequest: 1},
		{name: "QQ_PASSWORD antes do alias e do perfil", env: map[string]string{"QQ_PASSWORD": primary, passwordKey: alias}, profile: true, bearer: session[primary], wantLogins: 1, wantRequest: 2},
		{name: "alias antes do perfil com QQ_PASSWORD vazio", env: map[string]string{"QQ_PASSWORD": "", passwordKey: alias}, profile: true, bearer: session[alias], wantLogins: 1, wantRequest: 2},
		{name: "perfil com ambiente vazio", env: map[string]string{"QQ_PASSWORD": "", passwordKey: ""}, profile: true, bearer: session[saved], wantLogins: 1, wantRequest: 2},
		{name: "sem credenciais", errorText: "defina QQ_TOKEN ou QQ_PASSWORD"},
		{name: "senha rejeitada sem nova tentativa", env: map[string]string{"QQ_PASSWORD": rejected}, profile: true, errorText: "Qumulo HTTP 401", wantLogins: 1, wantRequest: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "config.json")
			if test.profile {
				profile := map[string]string{hostKey: host, portKey: port, userKey: "operator", passwordKey: saved, caKey: ca}
				if err := saveProfile(file, false, profile); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			args := []string{"-test.run=^TestHeadlessAuthentication$", "--", "api", "GET", "/v1/probe"}
			if test.errorText != "" {
				args = []string{"-test.run=^TestHeadlessAuthentication$", "--", "auth", "login"}
			}
			cmd := exec.CommandContext(ctx, executable, args...)
			env := map[string]string{
				child: "1", "QQ_CONFIG": file, "QQ_SERVER": host, "QQ_PORT": port, "QQ_USER": "operator", "QQ_CA": ca,
				"QQ_TIMEOUT": "3s", "QUMULO_TIMEOUT": "invalid",
				"GOCOVERDIR": dir,
			}
			maps.Copy(env, test.env)
			cmd.Env = make([]string, 0, len(env))
			for key, value := range env {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			// Keep the pipe open without input to detect an unexpected prompt.
			cmd.Stdin = input
			beforeRequests, beforeLogins := requests.Load(), logins.Load()
			output, err := cmd.CombinedOutput()
			for _, secret := range []string{primary, alias, strings.TrimSpace(saved), rejected, token} {
				if strings.Contains(string(output), secret) {
					t.Fatal("o processo revelou uma credencial")
				}
			}
			if ctx.Err() != nil {
				t.Fatal("o processo ficou à espera de entrada em stdin")
			}
			if test.errorText != "" {
				if err == nil || !strings.Contains(string(output), test.errorText) {
					t.Fatalf("esperava %q, recebi %v (%s)", test.errorText, err, output)
				}
			} else if err != nil || strings.TrimSpace(string(output)) != "authenticated" {
				t.Fatalf("o pedido autenticado falhou: %v (%s)", err, output)
			}
			if requests.Load()-beforeRequests != test.wantRequest || logins.Load()-beforeLogins != test.wantLogins {
				t.Fatal("número inesperado de pedidos ou logins")
			}
			if test.bearer != "" {
				select {
				case header := <-authorization:
					if header != "Bearer "+test.bearer {
						t.Fatal("o pedido usou o token da fonte errada")
					}
				default:
					t.Fatal("faltou o pedido autenticado")
				}
			}
			if !test.profile {
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatalf("o comando autenticado criou um perfil: %v", err)
				}
			}
		})
	}
}

func TestConfigurePasswordStdin(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "profile", "config.json")
	t.Setenv("QUMULO_CONFIG", file)
	t.Setenv("QQ_SERVER", "temporary.example")
	t.Setenv("QQ_USER", "temporary")
	t.Setenv("QQ_PASSWORD", "temporary-test-secret")
	var output bytes.Buffer
	call := func(input string, args ...string) error {
		t.Helper()
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		if _, err := io.WriteString(writer, input); err != nil {
			writer.Close()
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		output.Reset()
		return Run(context.Background(), args, reader, &output, &output)
	}
	check := func(host, secret string) {
		t.Helper()
		got, err := loadProfile(file, false)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{hostKey: host, userKey: "operator", passwordKey: secret}
		if secret == "" {
			delete(want, passwordKey)
		}
		if !maps.Equal(got, want) {
			t.Fatal("o perfil contém valores inesperados")
		}
	}

	if err := call("", "configure", "--password-stdin"); err == nil || !strings.Contains(err.Error(), "--host e --user") {
		t.Fatal("configure deve exigir um destino no perfil ou nas opções")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("configure criou um perfil sem um destino")
	}
	if err := call("  first-test-secret  \r\n", "configure", "--host", "saved.example", "--user", "operator", "--password-stdin"); err != nil {
		t.Fatal(err)
	}
	check("saved.example", "  first-test-secret  ")
	t.Setenv("QQ_SERVER", "saved.example")
	t.Setenv("QQ_PORT", "8000")
	t.Setenv("QQ_USER", "operator")
	t.Setenv("QQ_PASSWORD", "")
	t.Setenv(passwordKey, "")
	if err := call("", "configure", "list"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "***") || strings.Contains(output.String(), "first-test-secret") {
		t.Fatal("configure list deve mascarar a palavra-passe guardada")
	}
	if err := call("second-test-secret", "configure", "--password-stdin"); err != nil {
		t.Fatal(err)
	}
	check("saved.example", "second-test-secret")
	if err := call("\n", "configure", "--host", "other.example", "--password-stdin"); err == nil {
		t.Fatal("configure aceitou uma palavra-passe vazia")
	}
	check("saved.example", "second-test-secret")
	if err := call("rebound-test-secret\n", "configure", "--host", "other.example", "--password-stdin"); err != nil {
		t.Fatal(err)
	}
	check("other.example", "rebound-test-secret")
	if err := call("", "auth", "logout"); err != nil {
		t.Fatal(err)
	}
	check("other.example", "")
}
