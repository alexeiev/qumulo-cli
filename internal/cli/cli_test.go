package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCLIThroughHTTPS(t *testing.T) {
	const remote = "/S3Bucket/bucket/relatório #1.txt"
	const incomplete = "/S3Bucket/bucket/incomplete.txt"
	const replaced = "/S3Bucket/bucket/replaced-during-upload.txt"
	var mu sync.Mutex
	files := map[string][]byte{}
	ids := map[string]string{}
	failUpload, shortRead := false, false
	nextID, requests := 0, 0

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		if r.Method == http.MethodDelete {
			t.Errorf("DELETE inesperado: %s", r.URL.EscapedPath())
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		reply := func(payload any) { _ = json.NewEncoder(w).Encode(payload) }
		apiError := func(status int, class string) {
			w.WriteHeader(status)
			reply(map[string]string{"error_class": class})
		}
		if r.URL.Path == "/v1/session/login" && r.Method == http.MethodPost {
			var auth map[string]string
			if json.NewDecoder(r.Body).Decode(&auth) != nil || auth["username"] != "operator" || auth["password"] != "test-password" {
				apiError(401, "bad_credentials")
				return
			}
			reply(map[string]string{"bearer_token": "session-token"})
			return
		}
		if r.Header.Get("Authorization") != "Bearer session-token" {
			apiError(401, "missing_token")
			return
		}
		switch r.URL.EscapedPath() {
		case "/v1/redirect":
			http.Redirect(w, r, "/v1/forbidden", http.StatusFound)
			return
		case "/v1/forbidden":
			t.Error("o cliente seguiu um redirecionamento")
			w.WriteHeader(http.StatusBadRequest)
			return
		case "/v1/cluster/settings":
			body, err := io.ReadAll(r.Body)
			if err != nil || r.Method != http.MethodPut || r.Header.Get("If-Match") != `"old"` ||
				r.Header.Get("Content-Type") != "application/json" || string(body) != `{"cluster_name":"test"}` {
				t.Error("pedido REST administrativo não preservou método, cabeçalhos e corpo")
				apiError(http.StatusBadRequest, "bad_settings")
				return
			}
			reply(map[string]string{"cluster_name": "test"})
			return
		case "/v1/session/who-am-i":
			reply(map[string]string{"name": "operator"})
			return
		case "/v1/s3/buckets/":
			if r.Method != http.MethodGet {
				t.Errorf("método inesperado para buckets: %s", r.Method)
			}
			reply(map[string]any{"buckets": []map[string]string{
				{"name": "bucket", "path": "/S3Bucket/bucket"},
				{"name": "custom", "path": "/dados/descartaveis/"},
			}})
			return
		case "/v2/smb/shares/":
			fmt.Fprint(w, `{"shares":[{"name":"exemplo"}]}`)
			return
		case "/v2/nfs/exports/":
			fmt.Fprint(w, `[{"id":9007199254740993}]`)
			return
		case "/v3/snapshots/":
			if r.Method != http.MethodGet || r.URL.RawQuery != "filter=all" {
				t.Errorf("pedido inesperado para snapshots: %s %s", r.Method, r.URL.RequestURI())
				apiError(http.StatusBadRequest, "bad_snapshot_filter")
				return
			}
			reply(map[string]any{"entries": []map[string]any{{"id": 7, "name": "snapshot-test"}}})
			return
		case "/v1/files/%2FS3Bucket/entries/":
			reply(map[string]any{"files": []map[string]string{{"name": "bucket", "type": "FS_FILE_TYPE_DIRECTORY"}}})
			return
		case "/v1/files/%2FS3Bucket%2Fbucket/entries/":
			if r.Method == http.MethodGet {
				switch r.URL.Query().Get("after") {
				case "":
					reply(map[string]any{"files": []map[string]string{{"name": "sub", "type": "FS_FILE_TYPE_DIRECTORY"}},
						"paging": map[string]string{"next": "/v1/files/%2FS3Bucket%2Fbucket/entries/?after=page+2"}})
				case "page 2":
					reply(map[string]any{"files": []map[string]string{{"name": "second.txt", "type": "FS_FILE_TYPE_FILE", "size": "5"}}})
				default:
					t.Errorf("cursor inesperado: %s", r.URL.RawQuery)
					apiError(400, "bad_cursor")
				}
				return
			}
			var req map[string]string
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req["action"] != "CREATE_FILE" {
				apiError(400, "bad_create")
				return
			}
			name := "/S3Bucket/bucket/" + req["name"]
			if _, exists := files[name]; exists {
				apiError(400, "fs_entry_exists_error")
				return
			}
			nextID++
			id := fmt.Sprint(nextID)
			ids[id], files[name] = name, nil
			reply(map[string]any{"id": id, "type": "FS_FILE_TYPE_FILE", "size": "0"})
			return
		case "/v1/files/%2FS3Bucket%2Fbucket%2Fsub/entries/":
			reply(map[string]any{"files": []map[string]string{{"name": "nested.txt", "type": "FS_FILE_TYPE_FILE", "size": "1"}}})
			return
		case "/v1/files/%2FS3Bucket%2Foutside/entries/":
			reply(map[string]any{"paging": map[string]string{"next": "https://example.test/v1/page"}})
			return
		}
		route := strings.TrimPrefix(r.URL.Path, "/v1/files/")
		if ref, ok := strings.CutSuffix(route, "/data"); ok {
			name, exists := ids[ref]
			if !exists {
				apiError(404, "fs_no_such_entry_error")
				return
			}
			switch r.Method {
			case http.MethodPut:
				if failUpload {
					switch name {
					case incomplete:
						files[name] = []byte("partial")
					case replaced:
						delete(ids, ref)
						ids["replacement"] = name
						files[name] = []byte("replacement")
					}
					apiError(500, "write_error")
					return
				}
				data, err := io.ReadAll(r.Body)
				if err != nil {
					apiError(400, "read_error")
					return
				}
				if r.Header.Get("Content-Type") != "application/octet-stream" || r.ContentLength != int64(len(data)) {
					t.Errorf("PUT com content-type ou comprimento inválido: %v", r.Header)
				}
				if files[name] != nil && r.Header.Get("If-Match") != `"attrs"` {
					t.Error("substituição sem ETag")
				}
				files[name] = data
				reply(map[string]string{"id": ref})
			case http.MethodGet:
				w.Header().Set("Content-Type", "application/octet-stream")
				if shortRead {
					_, _ = w.Write([]byte("X"))
					return
				}
				_, _ = w.Write(files[name])
			}
			return
		}
		name, attr := strings.CutSuffix(route, "/info/attributes")
		for id, existing := range ids {
			if name != existing {
				continue
			}
			if attr && r.Method == http.MethodGet {
				w.Header().Set("ETag", `"attrs"`)
				reply(map[string]string{"id": id, "path": name, "size": fmt.Sprint(len(files[name])), "type": "FS_FILE_TYPE_FILE"})
				return
			}
		}
		apiError(404, "fs_no_such_entry_error")
	}))
	defer server.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "server.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	port := strings.Split(server.Listener.Addr().String(), ":")[1]
	for key, value := range map[string]string{
		"QQ_SERVER": "127.0.0.1", "QQ_PORT": port, "QQ_USER": "operator",
		rootKey: "/S3Bucket", "QQ_CA": ca, "QQ_PASSWORD": "test-password", "QQ_TOKEN": "",
		"QUMULO_CONFIG": filepath.Join(dir, "config.json"), "QUMULO_TIMEOUT": "5s",
	} {
		t.Setenv(key, value)
	}

	runCLI := func(t *testing.T, failure string, args ...string) string {
		t.Helper()
		var out, diagnostics bytes.Buffer
		err := Run(context.Background(), args, os.Stdin, &out, &diagnostics)
		if failure == "" && err != nil || failure != "" && (err == nil || !strings.Contains(err.Error(), failure)) {
			t.Fatalf("%q: esperado erro %q, obtido %v. Saída %s", args, failure, err, out.String())
		}
		return out.String()
	}
	call := func(failure string, args ...string) string {
		t.Helper()
		return runCLI(t, failure, args...)
	}
	call("", "auth", "login")
	t.Setenv("QQ_TOKEN", "session-token")
	call("", "login")
	for _, expected := range []string{"second.txt", "nested.txt", "\tbucket"} {
		args := []string{"files", "ls", "s3:////bucket///", "--recursive"}
		if expected == "\tbucket" {
			args = []string{"files", "ls"}
		}
		if out := call("", args...); !strings.Contains(out, expected) {
			t.Errorf("listagem não contém %q: %s", expected, out)
		}
	}
	var buckets struct {
		Buckets []struct {
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"buckets"`
	}
	if out := call("", "buckets"); json.Unmarshal([]byte(out), &buckets) != nil ||
		len(buckets.Buckets) != 2 || buckets.Buckets[0].Name != "bucket" || buckets.Buckets[0].Path != "/S3Bucket/bucket" {
		t.Errorf("resposta de buckets inesperada: %q", out)
	}
	var snapshots struct {
		Entries []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"entries"`
	}
	if out := call("", "admin", "snapshots"); json.Unmarshal([]byte(out), &snapshots) != nil ||
		len(snapshots.Entries) != 1 || snapshots.Entries[0].ID != 7 || snapshots.Entries[0].Name != "snapshot-test" {
		t.Errorf("resposta de snapshots inesperada: %q", out)
	}
	for command, want := range map[string]string{
		"buckets":     "\n  \"buckets\": [",
		"smb-shares":  "\n  \"shares\": [",
		"nfs-exports": "\n    \"id\": 9007199254740993",
		"snapshots":   "\n  \"entries\": [",
	} {
		got := call("", "admin", command)
		if !json.Valid([]byte(got)) || !strings.Contains(got, want) || !strings.HasSuffix(got, "\n") {
			t.Errorf("admin %s devolveu JSON inesperado: %q", command, got)
		}
	}
	if got := call("", "api", "GET", "/v2/nfs/exports/"); got != `[{"id":9007199254740993}]` {
		t.Errorf("api GET deve preservar o corpo original: %q", got)
	}
	call("caminho REST", "api", "GET", "https://example.test/v1/version")
	call("HTTP 302", "api", "GET", "/v1/redirect")
	call("pertencer ao cluster", "files", "ls", "s3://outside")
	call("files rm foi retirado", "rm", "s3://bucket/../public.txt", "-f")
	payload := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(payload, []byte(`{"cluster_name":"test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	call("", "api", "PUT", "/v1/cluster/settings", "--data-file", payload, "--if-match", `"old"`)

	local := filepath.Join(dir, "relatório #1.txt")
	if err := os.WriteFile(local, []byte("first version"), 0o600); err != nil {
		t.Fatal(err)
	}
	call(`criar o ficheiro remoto "/S3Bucket/S3Bucket/bucket/sonda.txt": Qumulo HTTP 404`,
		"files", "upload", local, "s3://S3Bucket/bucket/sonda.txt")
	call("", "files", "upload", local, "s3://bucket/")
	call("já existe", "files", "upload", local, "s3://bucket/relatório #1.txt")
	if err := os.WriteFile(local, []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	call("", "files", "upload", local, "s3:////bucket", "--force")
	call("", "files", "upload", local, "s3://bucket/copy.txt")
	call("origem e destino incompatíveis com files upload", "files", "upload", "s3://bucket/copy.txt", "s3://bucket/outra.txt")
	call("origem e destino incompatíveis com files download", "files", "download", "s3://bucket/copy.txt", "s3://bucket/outra.txt")
	call(`subcomando desconhecido "cp"`, "files", "cp", local, "s3://bucket/outra.txt")
	for _, command := range []string{"cp", "upload", "download", "ls"} {
		call(fmt.Sprintf("comando desconhecido %q", command), command, local, "s3://bucket/outra.txt")
	}
	dest := filepath.Join(dir, "download.txt")
	call("", "files", "download", "s3://bucket/copy.txt", dest)
	call("já existe", "files", "download", "s3://bucket/copy.txt", dest)
	t.Run("download para link de diretório", func(t *testing.T) {
		target := t.TempDir()
		link := filepath.Join(dir, "download-dir")
		if err := os.Symlink(target, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("links simbólicos indisponíveis: %v", err)
			}
			t.Fatal(err)
		}
		runCLI(t, "", "files", "download", "s3://bucket/copy.txt", link)
		if data, err := os.ReadFile(filepath.Join(target, "copy.txt")); err != nil || string(data) != "replaced" {
			t.Fatalf("download no diretório apontado pelo link: %q, %v", data, err)
		}
		runCLI(t, "", "files", "download", "s3://bucket/relatório #1.txt", link)
		if data, err := os.ReadFile(filepath.Join(target, filepath.Base(local))); err != nil || string(data) != "replaced" {
			t.Fatalf("download no diretório apontado pelo link: %q, %v", data, err)
		}
		if err := os.Symlink(dest, filepath.Join(target, "final-link.txt")); err != nil {
			t.Fatal(err)
		}
		runCLI(t, "destino local não é um ficheiro regular", "files", "download", "s3://bucket/copy.txt", filepath.Join(link, "final-link.txt"), "-f")
	})
	mu.Lock()
	shortRead = true
	failUpload = true
	mu.Unlock()
	call("tamanho divergente", "files", "download", "-f", "s3://bucket/copy.txt", dest)
	if data, err := os.ReadFile(dest); err != nil || string(data) != "replaced" {
		t.Fatalf("download não preservou o destino: %q, %v", data, err)
	}
	out := call("limpeza automática foi suspensa para preservar a entrada", "files", "upload", local, "s3://bucket/incomplete.txt")
	if out != "" {
		t.Errorf("upload falhado apresentou saída de sucesso: %q", out)
	}
	call("HTTP 500", "files", "upload", local, "s3://bucket/replaced-during-upload.txt")
	call("pode ter sido alterado", "files", "upload", local, "s3://bucket/relatório #1.txt", "-f")
	mu.Lock()
	partialData, existingData, replacementData := string(files[incomplete]), string(files[remote]), string(files[replaced])
	replacementName := ids["replacement"]
	beforeRM := requests
	mu.Unlock()
	if partialData != "partial" || existingData != "replaced" || replacementData != "replacement" || replacementName != replaced {
		t.Fatalf("entrada remota inesperada após upload falhado: %q, %q, %q, %q", partialData, existingData, replacementData, replacementName)
	}
	call("files rm foi retirado", "files", "rm", "-f", "s3://custom/aninhado/objeto.txt")
	mu.Lock()
	defer mu.Unlock()
	if requests != beforeRM {
		t.Error("comando retirado contactou o cluster")
	}

}

func TestConfigureAndLogoutLegacyProfile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("QUMULO_CONFIG", file)
	t.Setenv(passwordKey, "")
	t.Setenv(tokenKey, "")
	t.Setenv(hostKey, "environment.example")
	t.Setenv(portKey, "8000")
	t.Setenv(rootKey, "/S3Bucket")
	var out bytes.Buffer
	call := func(args ...string) {
		t.Helper()
		if err := Run(context.Background(), args, os.Stdin, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	call("configure", "--host", "configured.example", "--user", "operator")
	profile, err := loadProfile(file, false)
	if err != nil {
		t.Fatal(err)
	}
	if profile[hostKey] != "configured.example" || profile[userKey] != "operator" {
		t.Fatalf("perfil inesperado: %v", profile)
	}
	profile[passwordKey] = "legacy-secret"
	if err := saveProfile(file, false, profile); err != nil {
		t.Fatal(err)
	}
	call("configure", "list")
	if strings.Contains(out.String(), "legacy-secret") || !strings.Contains(out.String(), "environment.example") {
		t.Fatalf("saída de configuração inesperada: %q", out.String())
	}
	call("logout")
	profile, err = loadProfile(file, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := profile[passwordKey]; found {
		t.Fatal("logout conservou a palavra-passe antiga")
	}
}

func TestConfigureLegacyPassword(t *testing.T) {
	tests := []struct {
		flag, key, value string
		discardPassword  bool
	}{
		{flag: "--host", key: hostKey, value: "different.example", discardPassword: true},
		{flag: "--port", key: portKey, value: "8443", discardPassword: true},
		{flag: "--user", key: userKey, value: "another-user", discardPassword: true},
		{flag: "--port", key: portKey, value: "8000"},
		{flag: "--root", key: rootKey, value: "/NewRoot"},
	}
	for _, test := range tests {
		t.Run(test.flag+"="+test.value, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("QUMULO_CONFIG", file)
			profile := map[string]string{hostKey: "original.example", userKey: "operator", passwordKey: "legacy-secret"}
			if err := saveProfile(file, false, profile); err != nil {
				t.Fatal(err)
			}
			args := []string{"configure", test.flag, test.value}
			if err := Run(context.Background(), args, os.Stdin, io.Discard, io.Discard); err != nil {
				t.Fatal(err)
			}
			got, err := loadProfile(file, false)
			if err != nil {
				t.Fatal(err)
			}
			if got[test.key] != test.value {
				t.Fatalf("valor de %s não gravado", test.key)
			}
			secret, present := got[passwordKey]
			if test.discardPassword && present {
				t.Fatal("a palavra-passe legada foi guardada com um destino diferente")
			}
			if !test.discardPassword && secret != profile[passwordKey] {
				t.Fatal("a palavra-passe legada foi alterada com o destino original")
			}
		})
	}
}

func TestLegacyProfileLogin(t *testing.T) {
	const legacySecret = "legacy-secret"
	const sessionSecret = "session-secret"
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var credentials map[string]string
		if r.Method != http.MethodPost || r.URL.Path != "/v1/session/login" ||
			json.NewDecoder(r.Body).Decode(&credentials) != nil {
			t.Error("pedido de login inesperado")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		user, secret := credentials["username"], credentials["password"]
		if !(user == "operator" && secret == legacySecret || user == "session-user" && secret == sessionSecret) {
			t.Error("credenciais enviadas para o utilizador errado")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"bearer_token":"session-token"}`)
	}))
	defer server.Close()

	dir := t.TempDir()
	ca := filepath.Join(dir, "server.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	host, port, _ := strings.Cut(server.Listener.Addr().String(), ":")
	file := filepath.Join(dir, "config.json")
	profile := map[string]string{
		hostKey: host, portKey: port, userKey: "operator", passwordKey: legacySecret, caKey: ca,
	}
	if err := saveProfile(file, false, profile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUMULO_CONFIG", file)
	t.Setenv("QUMULO_TIMEOUT", "5s")
	for _, key := range []string{hostKey, portKey, userKey, rootKey, caKey, passwordKey, tokenKey} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	login := func() error {
		return Run(context.Background(), []string{"login"}, input, io.Discard, io.Discard)
	}
	if err := login(); err != nil {
		t.Fatalf("login com o perfil original: %v", err)
	}
	for _, change := range []struct{ key, value string }{
		{hostKey, "::1"},
		{portKey, "1"},
		{userKey, "session-user"},
	} {
		t.Run(change.key, func(t *testing.T) {
			t.Setenv(change.key, change.value)
			before := requests.Load()
			if err := login(); err == nil || !strings.Contains(err.Error(), "defina QQ_TOKEN ou QQ_PASSWORD") {
				t.Fatalf("esperava necessidade de credenciais para %s, obtive %v", change.key, err)
			}
			if requests.Load() != before {
				t.Fatal("login com dados temporários contactou o servidor com a palavra-passe legada")
			}
		})
	}
	if err := login(); err != nil {
		t.Fatalf("login depois de retirar as substituições temporárias: %v", err)
	}
	t.Setenv(userKey, "session-user")
	t.Setenv(passwordKey, sessionSecret)
	if err := login(); err != nil {
		t.Fatalf("login com palavra-passe e utilizador definidos no ambiente: %v", err)
	}
}

func TestCommandHelp(t *testing.T) {
	for _, test := range []struct {
		args   []string
		want   string
		absent string
	}{
		{[]string{"--help"}, "Listar e transferir ficheiros", "ORIGEM DESTINO"},
		{[]string{"-h"}, "O README.md reúne exemplos de uso", "ORIGEM DESTINO"},
		{[]string{"files", "-h"}, "Enviar um ficheiro", "ORIGEM DESTINO"},
		{[]string{"files", "upload", "--help"}, interruptedRemoteTransfer, "Chamar a API REST"},
		{[]string{"files", "upload", "-h"}, "FICHEIRO_LOCAL s3://BUCKET[/DESTINO]", "ORIGEM DESTINO"},
		{[]string{"files", "upload", "-h"}, "O diretório remoto de destino deve existir.", "Chamar a API REST"},
		{[]string{"files", "download", "-h"}, "A origem deve ser um ficheiro remoto em s3://.", "Chamar a API REST"},
		{[]string{"files", "upload", "-h"}, "s3://s3-teste/sonda.txt aponta para /S3Bucket/s3-teste/sonda.txt.", "Chamar a API REST"},
		{[]string{"auth", "login", "-h"}, "qumulo-cli auth login", "Chamar a API REST"},
		{[]string{"admin", "-h"}, "Listar recursos\n  cluster        Listar a configuração do cluster", "Consultar a configuração do cluster"},
		{[]string{"admin", "-h"}, "Gerir recursos e acessos\n  user", "Subcomandos:"},
		{[]string{"admin", "snapshots", "--help"}, "qumulo-cli admin snapshots", "Chamar a API REST"},
		{[]string{"configure", "-h"}, "QQ_SERVER, QQ_USER, QQ_PORT e QQ_CA", "--interactive"},
		{[]string{"configure", "list", "-h"}, "qumulo-cli configure list", "Abrir o formulário"},
	} {
		var out bytes.Buffer
		if err := Run(context.Background(), test.args, os.Stdin, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), test.want) || strings.Contains(out.String(), test.absent) {
			t.Errorf("%v: ajuda inesperada: %s", test.args, &out)
		}
	}
}

func TestConfigureFromQQEnvironment(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	original := map[string]string{hostKey: "original.example", userKey: "operator", passwordKey: "legacy-secret"}
	if err := saveProfile(file, false, original); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"QUMULO_CONFIG": file, hostKey: "legacy-env.example",
		"QQ_SERVER": "container.example", "QQ_USER": "container-user", "QQ_PORT": "8443",
		"QQ_CA": "/certs/ca.pem", "QQ_ROOT": "/ContainerBuckets", "QQ_PASSWORD": "env-secret", "QQ_TOKEN": "env-token",
	} {
		t.Setenv(name, value)
	}
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"configure"}, os.Stdin, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	profile, err := loadProfile(file, false)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(profile, original) {
		t.Fatal("configure alterou o perfil ao detetar um servidor no ambiente")
	}
	if strings.Contains(out.String(), "QQ_SERVER [") || !strings.Contains(out.String(), "ambiente") {
		t.Fatalf("saída inesperada: %q", out.String())
	}
	out.Reset()
	if err := Run(context.Background(), []string{"configure", "list"}, os.Stdin, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"QQ_SERVER", "QQ_USER", "QQ_PORT", "QQ_CA", "QQ_ROOT", "QQ_PASSWORD", "QQ_TOKEN", "container.example", "container-user", "8443", "/certs/ca.pem", "/ContainerBuckets"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("configuração efetiva não inclui %q: %s", want, &out)
		}
	}
	if strings.Count(out.String(), "***") != 2 || strings.Contains(out.String(), "env-secret") ||
		strings.Contains(out.String(), "env-token") || strings.Contains(out.String(), "legacy-secret") || strings.Contains(out.String(), "QUMULO_") {
		t.Fatal("configure list não mascarou todas as credenciais")
	}

	newFile := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("QUMULO_CONFIG", newFile)
	if err := Run(context.Background(), []string{"configure"}, os.Stdin, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(newFile); !os.IsNotExist(err) {
		t.Fatalf("configure criou um perfil num ambiente que já tem ligação: %v", err)
	}

}

func TestConfigureFlagsIgnoreTemporaryEnvironment(t *testing.T) {
	for _, test := range []struct {
		name    string
		profile map[string]string
	}{
		{name: "perfil guardado", profile: map[string]string{
			hostKey: "saved.example", portKey: "8443", userKey: "saved", rootKey: "/Saved/",
			caKey: "old.pem", "extension": "keep",
		}},
		{name: "perfil novo"},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("QUMULO_CONFIG", file)
			if test.profile != nil {
				if err := saveProfile(file, false, test.profile); err != nil {
					t.Fatal(err)
				}
			}
			temporary := map[string]string{
				hostKey: "temporary.example", portKey: "9000", userKey: "temporary",
				rootKey: "/Temporary", caKey: "temporary.pem", passwordKey: "temporary-password",
				tokenKey: "temporary-token",
			}
			for key, value := range temporary {
				t.Setenv(key, value)
			}
			if err := Run(context.Background(), []string{"configure", "--ca-file", "new.pem"}, os.Stdin, io.Discard, io.Discard); err != nil {
				t.Fatal(err)
			}
			for key := range temporary {
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			got, err := loadProfile(file, false)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{caKey: "new.pem"}
			for key, value := range test.profile {
				if key != caKey {
					want[key] = value
				}
			}
			if !maps.Equal(got, want) {
				t.Fatalf("perfil após retirar o ambiente: %#v; esperado %#v", got, want)
			}
			cfg := effective(got)
			if cfg.values[hostKey] != want[hostKey] || cfg.sources[caKey] != "ficheiro" {
				t.Fatalf("configuração efetiva após retirar o ambiente: %#v", cfg)
			}
		})
	}
}

func TestConfigurePromptsOnlyBeforeSetup(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	t.Setenv("QUMULO_CONFIG", file)
	t.Setenv(hostKey, "")
	t.Setenv("QQ_SERVER", "")
	if err := os.Unsetenv("QQ_SERVER"); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv(hostKey); err != nil {
		t.Fatal(err)
	}
	answersPath := filepath.Join(dir, "answers")
	answers := []byte("cluster.example\n8443\noperator\n\n\n")
	if err := os.WriteFile(answersPath, answers, 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(answersPath)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"configure"}, in, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "QQ_SERVER [") || !strings.Contains(out.String(), "qumulo-cli auth login para validar") {
		t.Fatalf("saída inesperada do formulário: %s", &out)
	}
	profile, err := loadProfile(file, false)
	if err != nil {
		t.Fatal(err)
	}
	if profile[hostKey] != "cluster.example" || profile[userKey] != "operator" || profile[portKey] != "8443" {
		t.Fatal("configure não guardou as respostas")
	}
	out.Reset()
	if err := Run(context.Background(), []string{"configure"}, in, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "QQ_SERVER [") || !strings.Contains(out.String(), "ficheiro") {
		t.Fatalf("configure não reutilizou o perfil: %s", &out)
	}
}
