package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestS3AdminThroughHTTPS(t *testing.T) {
	const policyPath = "/v1/s3/buckets/disposable/policy"
	const testSecret = "synthetic-key-secret"
	const originalPolicy = `{"Version":"2012-10-17","Id":"lab","Statement":[{"Index":1,"Sid":"ExistingWriter","Effect":"Allow","Principal":{"Qumulo":["auth_id:52"]},"Action":["s3:GetObject","s3:PutObject"]}]}`
	const originalACL = `{"control":["PRESENT"],"posix_special_permissions":["SET_GID"],"aces":[{"type":"DENIED","flags":[],"trustee":{"auth_id":"98"},"rights":["MODIFY"]},{"type":"ALLOWED","flags":["INHERITED"],"trustee":{"auth_id":"52"},"rights":["READ"]}]}`

	var mu sync.Mutex
	policy, acl := originalPolicy, originalACL
	childACLs := map[string]string{"43": originalACL, "44": originalACL, "45": originalACL}
	childWrites := map[string]int{}
	childDirectoryPath := "/custom/lab/subdir/"
	coreRevision := "Qumulo Core 7.10.1.2"
	policyETag := `"policy-1"`
	policyWrites, aclWrites, keyRequests := 0, 0, 0
	denyRead, policyConflict, aclConflict, keyError := false, false, false, false
	hasGroups := true

	run := setupS3AdminTest(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer admin-test-token" {
			t.Error("pedido sem a autenticação de gestão configurada")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		endpoint := r.Method + " " + r.URL.EscapedPath()
		checkJSON := func(want string) {
			var got, expected any
			if json.NewDecoder(r.Body).Decode(&got) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(got, expected) {
				t.Errorf("corpo incorreto em %s", endpoint)
			}
		}
		switch endpoint {
		case "POST /v1/s3/access-keys/":
			keyRequests++
			checkJSON(`{"user":{"domain":"LOCAL","name":"reader"}}`)
			if keyError {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprintf(w, `{"error_class":%q,"description":%q}`, testSecret, testSecret)
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"access_key_id":"test-access-id","secret_access_key":%q,"unexpected":%q}`, testSecret, testSecret)
		case "POST /v1/identity/expand":
			checkJSON(`{"id":{"domain":"LOCAL","name":"reader"}}`)
			if hasGroups {
				fmt.Fprint(w, `{"type":"USER","id":{"auth_id":"51","domain":"LOCAL","name":"reader"},"equivalent_ids":[{"domain":"POSIX_USER","uid":1001}],"group_ids":[{"auth_id":"98","domain":"LOCAL","name":"readers"},{"domain":"POSIX_GROUP","gid":1002}]}`)
			} else {
				fmt.Fprint(w, `{"type":"USER","id":{"auth_id":"51","domain":"LOCAL","name":"reader"},"equivalent_ids":[],"group_ids":[]}`)
			}
		case "GET /v1/version":
			fmt.Fprintf(w, `{"revision_id":%q}`, coreRevision)
		case "GET " + policyPath:
			if policyETag != "" {
				w.Header().Set("ETag", policyETag)
			}
			fmt.Fprint(w, policy)
		case "POST " + policyPath + "/explain-access":
			checkJSON(`{"identity":{"auth_id":"51"}}`)
			switch {
			case denyRead:
				fmt.Fprint(w, `{"allowed_actions":[],"rbac_allowed_actions":[],"statement_access":[{"allow":false,"actions":["s3:GetObject"]}]}`)
			case policyWrites == 0:
				fmt.Fprint(w, `{"allowed_actions":[],"rbac_allowed_actions":[],"statement_access":[null]}`)
			default:
				fmt.Fprint(w, `{"allowed_actions":["s3:GetBucketLocation","s3:GetObject","s3:ListBucket"],"rbac_allowed_actions":[],"statement_access":[null,{"allow":true,"actions":["s3:GetBucketLocation","s3:GetObject","s3:ListBucket"]}]}`)
			}
		case "PUT " + policyPath:
			if r.Header.Get("If-Match") != policyETag || policyETag == "" || r.URL.RawQuery != "" {
				t.Error("PUT da política sem precondição correta")
			}
			if policyConflict {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			var received json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
				t.Error(err)
			}
			policy = string(received)
			policyWrites++
			policyETag = `"policy-2"`
		case "GET /v1/s3/buckets/":
			fmt.Fprint(w, `{"buckets":[{"name":"disposable","path":"/custom/lab"}]}`)
		case "GET /v1/files/%2Fcustom%2Flab/info/attributes":
			fmt.Fprint(w, `{"id":"42","type":"FS_FILE_TYPE_DIRECTORY"}`)
		case "POST /v1/files/42/info/acl/explain-rights":
			checkJSON(`{"user":{"auth_id":"51","domain":"LOCAL","name":"reader"},"primary_group":{"auth_id":"98","domain":"LOCAL","name":"readers"},"auxiliary_identities":[{"domain":"POSIX_USER","uid":1001},{"domain":"POSIX_GROUP","gid":1002}]}`)
			fmt.Fprint(w, `{"effective_rights":["READ","EXECUTE"]}`)
		case "GET /v2/files/42/info/acl":
			w.Header().Set("ETag", fmt.Sprintf(`"acl-%d"`, aclWrites))
			fmt.Fprint(w, acl)
		case "PUT /v2/files/42/info/acl":
			if r.Header.Get("If-Match") != fmt.Sprintf(`"acl-%d"`, aclWrites) {
				t.Error("PUT da ACL sem precondição correta")
			}
			if aclConflict {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			var received json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
				t.Error(err)
			}
			acl = string(received)
			aclWrites++
		case "GET /v1/files/42/entries/":
			if r.URL.Query().Get("after") == "page2" {
				fmt.Fprintf(w, `{"files":[{"id":"43","name":"subdir","path":%q,"type":"FS_FILE_TYPE_DIRECTORY"},{"id":"46","name":"externo","type":"FS_FILE_TYPE_SYMLINK"},{"id":"47","name":"hardlink","type":"FS_FILE_TYPE_FILE","num_links":2}]}`, childDirectoryPath)
			} else {
				fmt.Fprint(w, `{"files":[{"id":"45","name":"pagina.txt","path":"/custom/lab/pagina.txt","type":"FS_FILE_TYPE_FILE","num_links":1}],"paging":{"next":"/v1/files/42/entries/?after=page2"}}`)
			}
		case "GET /v1/files/43/entries/":
			fmt.Fprint(w, `{"files":[{"id":"44","name":"sonda.txt","type":"FS_FILE_TYPE_FILE","num_links":1}]}`)
		case "GET /v2/files/43/info/acl", "GET /v2/files/44/info/acl", "GET /v2/files/45/info/acl":
			id := strings.Split(r.URL.Path, "/")[3]
			w.Header().Set("ETag", fmt.Sprintf(`"acl-%s-%d"`, id, childWrites[id]))
			fmt.Fprint(w, childACLs[id])
		case "PUT /v2/files/43/info/acl", "PUT /v2/files/44/info/acl", "PUT /v2/files/45/info/acl":
			id := strings.Split(r.URL.Path, "/")[3]
			if r.Header.Get("If-Match") != fmt.Sprintf(`"acl-%s-%d"`, id, childWrites[id]) {
				t.Error("PUT da ACL de um descendente sem o ETag esperado")
			}
			var received json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
				t.Error(err)
			}
			childACLs[id] = string(received)
			childWrites[id]++
		default:
			t.Errorf("pedido inesperado: %s", endpoint)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	check := func(wantError string, args ...string) string {
		t.Helper()
		out, diagnostics, err := run(args...)
		if wantError == "" && err != nil || wantError != "" && (err == nil || !strings.Contains(err.Error(), wantError)) {
			t.Fatalf("erro = %v, esperado %q para %v", err, wantError, args)
		}
		if strings.Contains(diagnostics, testSecret) || err != nil && strings.Contains(err.Error(), testSecret) {
			t.Fatal("o segredo apareceu em diagnósticos")
		}
		return out
	}

	keyArgs := []string{"admin", "access-key", "create", "--user", "local:reader"}
	if got := check("", keyArgs...); got != `{"access_key_id":"test-access-id","secret_access_key":"synthetic-key-secret"}`+"\n" {
		t.Error("a saída deveria conter apenas o par emitido")
	}
	mu.Lock()
	keyError = true
	mu.Unlock()
	if check("HTTP 403", keyArgs...) != "" {
		t.Error("a emissão rejeitada deve ter stdout vazio")
	}

	grant := []string{"admin", "bucket-access", "grant", "--user", "local:reader", "--bucket", "disposable", "--permissions", "r"}
	mu.Lock()
	policy = "{}"
	mu.Unlock()
	check("--create-policy", grant...)
	mu.Lock()
	policy, denyRead = originalPolicy, true
	mu.Unlock()
	check("Deny aplicável", grant...)
	mu.Lock()
	denyRead, coreRevision = false, "Qumulo Core 7.11.0"
	mu.Unlock()
	check("carece de suporte documentado", grant...)
	mu.Lock()
	coreRevision, policyETag = "Qumulo Core 7.10.1.2", ""
	mu.Unlock()
	check("ETag forte", grant...)
	mu.Lock()
	policyETag, policyConflict = `"policy-1"`, true
	mu.Unlock()
	check("HTTP 412", grant...)
	mu.Lock()
	if policy != originalPolicy || policyWrites != 0 {
		t.Error("uma concessão recusada alterou a política original")
	}
	policyConflict = false
	mu.Unlock()
	check("", grant...)
	check("", grant...)

	aclArgs := []string{"admin", "bucket-access", "acl", "--user", "local:reader", "--bucket", "disposable", "--permissions", "r"}
	mu.Lock()
	hasGroups = false
	mu.Unlock()
	check("não devolveu grupos", aclArgs...)
	mu.Lock()
	hasGroups = true
	mu.Unlock()
	if got := check("", aclArgs...); !strings.Contains(got, "/custom/lab") || !strings.Contains(got, "READ_ATTR") ||
		!strings.Contains(got, "apenas este diretório") {
		t.Errorf("diagnóstico da ACL inesperado: %s", got)
	}
	readRights := []string{"READ", "READ_ATTR", "READ_EA", "READ_ACL", "EXECUTE"}
	traverse := []string{"EXECUTE"}
	writeRights := []string{"MODIFY", "EXTEND", "WRITE_ATTR", "WRITE_EA"}
	deleteRights := []string{"DELETE_CHILD"}
	for _, test := range []struct {
		permissions string
		rights      []string
	}{
		{"r", readRights},
		{"w", slices.Concat(traverse, writeRights)},
		{"d", slices.Concat(traverse, deleteRights)},
		{"rw", slices.Concat(readRights, writeRights)},
		{"rd", slices.Concat(readRights, deleteRights)},
		{"wd", slices.Concat(traverse, writeRights, deleteRights)},
		{"rwd", slices.Concat(readRights, writeRights, deleteRights)},
	} {
		t.Run("ACL/"+test.permissions, func(t *testing.T) {
			args := append(slices.Clone(aclArgs[:len(aclArgs)-2]), "--permissions", test.permissions, "--inherit", "descendants")
			out, _, err := run(args...)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				"ACE proposta\n",
				"  Identidade: local:reader (auth_id:51)\n",
				"  Direitos: " + strings.Join(test.rights, ", ") + "\n",
				"  Herança: CONTAINER_INHERIT, OBJECT_INHERIT\n",
				"Acrescente --apply",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("diagnóstico sem %q: %s", want, out)
				}
			}
		})
	}
	check("indique --inherit", append(slices.Clone(aclArgs), "--apply")...)
	mu.Lock()
	if acl != originalACL || aclWrites != 0 {
		t.Error("o diagnóstico alterou a ACL")
	}
	aclConflict = true
	mu.Unlock()
	apply := append(slices.Clone(aclArgs), "--inherit", "descendants", "--apply")
	check("HTTP 412", apply...)
	mu.Lock()
	aclConflict = false
	childDirectoryPath = "/fora/subdir/"
	mu.Unlock()
	check(`esperado "/custom/lab/subdir", devolvido pelo Core "/fora/subdir/"`, apply...)
	mu.Lock()
	if aclWrites != 1 || childWrites["45"] != 1 || childWrites["43"] != 0 || childWrites["44"] != 0 {
		t.Error("a execução não parou antes de alterar a entrada com caminho divergente")
	}
	childDirectoryPath = "/custom/lab/subdir/"
	mu.Unlock()
	if got := check("", apply...); !strings.Contains(got, "novos ficheiros e subdiretórios") ||
		!strings.Contains(got, "ACLs atualizadas: 2. Sem alterações: 2. Entradas ignoradas: 2") {
		t.Errorf("resultado da aplicação da ACL inesperado: %s", got)
	}
	if got := check("", apply...); !strings.Contains(got, "ACLs atualizadas: 0. Sem alterações: 4") {
		t.Errorf("repetição da aplicação não foi idempotente: %s", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if keyRequests != 2 || policyWrites != 1 || aclWrites != 1 {
		t.Errorf("pedidos inesperados após comandos repetidos: chaves %d, política %d, ACL %d", keyRequests, policyWrites, aclWrites)
	}
	checkJSONEqual(t, policy, `{"Version":"2012-10-17","Id":"lab","Statement":[{"Index":1,"Sid":"ExistingWriter","Effect":"Allow","Principal":{"Qumulo":["auth_id:52"]},"Action":["s3:GetObject","s3:PutObject"]},{"Effect":"Allow","Principal":{"Qumulo":["auth_id:51"]},"Action":["s3:GetBucketLocation","s3:GetObject","s3:ListBucket"]}]}`)
	checkJSONEqual(t, acl, `{"control":["PRESENT"],"posix_special_permissions":["SET_GID"],"aces":[{"type":"DENIED","flags":[],"trustee":{"auth_id":"98"},"rights":["MODIFY"]},{"type":"ALLOWED","flags":["CONTAINER_INHERIT","OBJECT_INHERIT"],"trustee":{"auth_id":"51"},"rights":["READ","READ_ATTR","READ_EA","READ_ACL","EXECUTE"]},{"type":"ALLOWED","flags":["INHERITED"],"trustee":{"auth_id":"52"},"rights":["READ"]}]}`)
	checkJSONEqual(t, childACLs["43"], acl)
	for _, id := range []string{"44", "45"} {
		checkJSONEqual(t, childACLs[id], strings.Replace(acl, `["CONTAINER_INHERIT","OBJECT_INHERIT"]`, "[]", 1))
	}
	for id, writes := range childWrites {
		if writes != 1 {
			t.Errorf("ACL de %s escrita %d vezes", id, writes)
		}
	}

}

func checkJSONEqual(t *testing.T, got, want string) {
	t.Helper()
	var actual, expected any
	if json.Unmarshal([]byte(got), &actual) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(actual, expected) {
		t.Errorf("JSON recebido %s, esperado %s", got, want)
	}
}

func setupS3AdminTest(t *testing.T, handler http.HandlerFunc) func(...string) (string, string, error) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "server.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	_, port, _ := strings.Cut(server.Listener.Addr().String(), ":")
	t.Setenv("QQ_SERVER", "127.0.0.1")
	t.Setenv("QQ_PORT", port)
	t.Setenv("QQ_CA", ca)
	t.Setenv("QQ_TOKEN", "admin-test-token")
	t.Setenv("QUMULO_CONFIG", filepath.Join(dir, "config.json"))
	t.Setenv("QUMULO_TIMEOUT", "5s")

	return func(args ...string) (string, string, error) {
		var out, diagnostics bytes.Buffer
		err := Run(context.Background(), args, os.Stdin, &out, &diagnostics)
		return out.String(), diagnostics.String(), err
	}
}

func TestS3KeyOutputFailure(t *testing.T) {
	const secret = "output-error-test-secret"
	setupS3AdminTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/s3/access-keys/" {
			t.Error("pedido inesperado")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, `{"access_key_id":"test-id","secret_access_key":%q}`, secret)
	})
	var diagnostics bytes.Buffer
	writer := &failingKeyWriter{}
	err := Run(context.Background(), []string{"admin", "access-key", "create", "--user", "auth_id:51"}, os.Stdin, writer, &diagnostics)
	if err == nil || !strings.Contains(err.Error(), "entrega do segredo falhou") || strings.Contains(err.Error(), secret) ||
		strings.Contains(diagnostics.String(), secret) || writer.writes != 1 {
		t.Errorf("falha na entrega da chave não foi tratada corretamente")
	}
}

type failingKeyWriter struct {
	writes int
}

func (w *failingKeyWriter) Write(data []byte) (int, error) {
	w.writes++
	return 0, errors.New(string(data))
}

func TestAdminProvisionConcurrentCreate(t *testing.T) {
	tests := []struct {
		command string
		status  int
		created bool
		want    string
	}{
		{"user", http.StatusBadRequest, true, `o utilizador local "provision-test" já existe`},
		{"user", http.StatusConflict, true, `o utilizador local "provision-test" já existe`},
		{"bucket", http.StatusBadRequest, true, `o bucket "provision-test" já existe`},
		{"bucket", http.StatusConflict, true, `o bucket "provision-test" já existe`},
		{"bucket", http.StatusConflict, false, `Verifique o nome e o caminho "/S3Bucket/provision-test"`},
		{"user", http.StatusBadRequest, false, `criar utilizador local "provision-test": Qumulo HTTP 400`},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%s/%d/created=%t", test.command, test.status, test.created), func(t *testing.T) {
			endpoint := "/v1/users/"
			empty, existing := `[]`, `[{"name":"PROVISION-TEST","id":"52"}]`
			args := []string{"admin", test.command, "create", "--name", "provision-test"}
			if test.command == "bucket" {
				endpoint = "/v1/s3/buckets/"
				empty, existing = `{"buckets":[]}`, `{"buckets":[{"name":"provision-test","path":"/other"}]}`
				args = append(args, "--path", "/S3Bucket/provision-test", "--create-path")
			}
			var mu sync.Mutex
			var requests []string
			posted := false
			run := setupS3AdminTest(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				request := r.Method + " " + r.URL.Path
				requests = append(requests, request)
				switch request {
				case "GET " + endpoint:
					if posted && test.created {
						fmt.Fprint(w, existing)
					} else {
						fmt.Fprint(w, empty)
					}
				case "GET /v1/groups/":
					fmt.Fprint(w, `[{"name":"Users","id":"513"}]`)
				case "POST " + endpoint:
					posted = true
					w.WriteHeader(test.status)
				default:
					t.Errorf("pedido inesperado: %s", request)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			out, _, err := run(args...)
			if err == nil || !strings.Contains(err.Error(), test.want) || out != "" {
				t.Fatalf("esperado erro com %q, obtido %v, stdout %q", test.want, err, out)
			}
			want := []string{"GET " + endpoint}
			if test.command == "user" {
				want = append(want, "GET /v1/groups/")
			}
			want = append(want, "POST "+endpoint, "GET "+endpoint)
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(requests, want) {
				t.Errorf("pedidos %v, esperados %v", requests, want)
			}
		})
	}
}

func TestAdminProvisionAndGrantPermissions(t *testing.T) {
	const policyPath = "/v1/s3/buckets/simulacao-s3/policy"
	const initialPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Qumulo":["local:admin"]},"Action":["s3:*"]}]}`
	const editedPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Qumulo":["local:admin"]},"Action":["s3:*"]},{"Effect":"Allow","Principal":{"Qumulo":["local:other-reader"]},"Action":["s3:GetObject"]}]}`
	var mu sync.Mutex
	var requests []string
	policy := initialPolicy
	editDuringExplanation := false
	var policyBody struct {
		Statement []struct {
			Principal map[string][]string
			Action    []string
		}
	}
	run := setupS3AdminTest(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		request := r.Method + " " + r.URL.Path
		requests = append(requests, request)
		switch request {
		case "GET /v1/users/":
			fmt.Fprint(w, `[{"name":"existente","id":"52"}]`)
		case "GET /v1/groups/":
			fmt.Fprint(w, `[{"name":"Users","id":"513"}]`)
		case "POST /v1/users/", "POST /v1/s3/buckets/":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			expected := map[string]any{"name": "simulacao-user", "primary_group": "513"}
			if r.URL.Path == "/v1/s3/buckets/" {
				expected = map[string]any{"name": "simulacao-s3", "path": "/S3Bucket/simulacao-s3", "private": true, "create_fs_path": true}
			} else {
				password, _ := body["password"].(string)
				delete(body, "password")
				expected["uid"] = ""
				expected["home_directory"] = nil
				if len(password) < 24 || !reflect.DeepEqual(body, expected) {
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error_class":"decode_error"}`)
					return
				}
			}
			if !reflect.DeepEqual(body, expected) {
				t.Errorf("corpo incorreto em %s: %v", request, body)
			}
			w.WriteHeader(http.StatusCreated)
		case "GET /v1/s3/buckets/":
			fmt.Fprint(w, `{"buckets":[{"name":"existente","path":"/S3Bucket/existente"}]}`)
		case "POST /v1/identity/expand":
			fmt.Fprint(w, `{"type":"USER","id":{"auth_id":"51"}}`)
		case "GET " + policyPath:
			fmt.Fprint(w, policy)
		case "POST " + policyPath + "/explain-access":
			fmt.Fprint(w, `{"allowed_actions":[],"rbac_allowed_actions":[],"statement_access":[null]}`)
			if editDuringExplanation {
				policy = editedPolicy
			}
		case "PUT " + policyPath:
			if r.URL.RawQuery != "" || r.Header.Get("If-Match") != "" {
				t.Error("parâmetro ou precondição inesperada na edição exclusiva")
			}
			if err := json.NewDecoder(r.Body).Decode(&policyBody); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("pedido inesperado: %s", request)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	check := func(wantErr string, wantRequests []string, args ...string) {
		t.Helper()
		_, _, err := run(args...)
		if wantErr == "" && err != nil || wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr)) {
			t.Fatalf("%v: erro %v, esperado %q", args, err, wantErr)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(requests, wantRequests) {
			t.Errorf("%v: pedidos %v, esperados %v", args, requests, wantRequests)
		}
		requests = nil
	}
	check("já existe", []string{"GET /v1/users/"}, "admin", "user", "create", "--name", "EXISTENTE")
	check("", []string{"GET /v1/users/", "GET /v1/groups/", "POST /v1/users/"}, "admin", "user", "create", "--name", "simulacao-user")
	check("já existe", []string{"GET /v1/s3/buckets/"}, "admin", "bucket", "create", "--name", "existente", "--path", "/S3Bucket/existente")
	check("", []string{"GET /v1/s3/buckets/", "POST /v1/s3/buckets/"}, "admin", "bucket", "create", "--name", "simulacao-s3", "--path", "/S3Bucket/simulacao-s3", "--create-path")

	grant := []string{"admin", "bucket-access", "grant", "--user", "local:simulacao-user", "--bucket", "simulacao-s3"}
	check("sem repetições", nil, append(grant, "--permissions", "rr")...)
	check("indique --permissions", nil, grant...)
	check("unknown flag: --role", nil, append(grant, "--role", "read")...)
	read := []string{"s3:GetBucketLocation", "s3:GetObject", "s3:ListBucket"}
	write := []string{"s3:PutObject", "s3:AbortMultipartUpload", "s3:ListBucketMultipartUploads", "s3:ListMultipartUploadParts"}
	remove := []string{"s3:DeleteObject"}
	for _, test := range []struct {
		permissions string
		actions     []string
	}{
		{"r", read},
		{"w", write},
		{"d", remove},
		{"rw", slices.Concat(read, write)},
		{"rd", slices.Concat(read, remove)},
		{"wd", slices.Concat(write, remove)},
		{"dwr", slices.Concat(read, write, remove)},
	} {
		check("", []string{"POST /v1/identity/expand", "GET " + policyPath, "POST " + policyPath + "/explain-access", "GET " + policyPath, "PUT " + policyPath},
			append(grant, "--permissions", test.permissions, "--exclusive-policy-edit")...)
		mu.Lock()
		rules := policyBody.Statement
		if len(rules) != 2 || !slices.Equal(rules[0].Principal["Qumulo"], []string{"local:admin"}) ||
			!slices.Equal(rules[0].Action, []string{"s3:*"}) ||
			!slices.Equal(rules[1].Principal["Qumulo"], []string{"auth_id:51"}) ||
			!slices.Equal(rules[1].Action, test.actions) {
			t.Errorf("regras inesperadas para %s: %+v", test.permissions, rules)
		}
		mu.Unlock()
	}

	mu.Lock()
	editDuringExplanation = true
	mu.Unlock()
	check("a política mudou durante a consulta", []string{
		"POST /v1/identity/expand",
		"GET " + policyPath,
		"POST " + policyPath + "/explain-access",
		"GET " + policyPath,
	}, append(grant, "--permissions", "r", "--exclusive-policy-edit")...)
}

func TestGrantCreatesInitialPolicy(t *testing.T) {
	const policyPath = "/v1/s3/buckets/partilhado/policy"
	const existing = `{"Statement":[{"Effect":"Allow","Principal":{"Qumulo":["auth_id:52"]},"Action":["s3:*"]}]}`
	lookup := []string{"POST /v1/identity/expand", "GET " + policyPath}
	created := slices.Concat(lookup, lookup, []string{"PUT " + policyPath})
	for _, test := range []struct {
		name, etag, wantErr string
		createPolicy, race  bool
		putStatus           int
		requests            []string
	}{
		{name: "sem confirmação", wantErr: "--create-policy", requests: lookup},
		{name: "sem ETag", createPolicy: true, requests: created},
		{name: "com ETag", createPolicy: true, etag: `"vazia"`, requests: created},
		{name: "política criada entretanto", createPolicy: true, race: true, wantErr: "recebeu uma política", requests: slices.Concat(lookup, lookup)},
		{name: "conflito de ETag", createPolicy: true, etag: `"vazia"`, putStatus: http.StatusPreconditionFailed, wantErr: "HTTP 412", requests: created},
		{name: "recusada pelo Core", createPolicy: true, putStatus: http.StatusBadRequest, wantErr: "criar política", requests: created},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests []string
			policy, written, reads := "{}", "", 0
			run := setupS3AdminTest(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				request := r.Method + " " + r.URL.Path
				requests = append(requests, request)
				switch request {
				case "POST /v1/identity/expand":
					_, _ = fmt.Fprint(w, `{"type":"USER","id":{"auth_id":"51"}}`)
				case "GET " + policyPath:
					if reads++; test.race && reads == 2 {
						policy = existing
					}
					if test.etag != "" {
						w.Header().Set("ETag", test.etag)
					}
					_, _ = fmt.Fprint(w, policy)
				case "PUT " + policyPath:
					if r.Header.Get("If-Match") != test.etag || r.URL.RawQuery != "" {
						t.Error("precondição ou parâmetro inesperado ao criar a política")
					}
					if test.putStatus != 0 {
						w.WriteHeader(test.putStatus)
						return
					}
					var body json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					written = string(body)
				default:
					t.Errorf("pedido inesperado: %s", request)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			args := []string{"admin", "bucket-access", "grant", "--user", "local:ana", "--bucket", "partilhado", "--permissions", "rwd"}
			if test.createPolicy {
				args = append(args, "--create-policy")
			}
			out, _, err := run(args...)
			if test.wantErr == "" && err != nil || test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("erro %v, esperado %q", err, test.wantErr)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(requests, test.requests) {
				t.Errorf("pedidos %v, esperados %v", requests, test.requests)
			}
			if test.wantErr != "" {
				if written != "" || out != "" {
					t.Errorf("escrita %q ou saída %q inesperada após erro", written, out)
				}
				return
			}
			if !strings.Contains(out, "Política inicial") {
				t.Errorf("saída inesperada: %s", out)
			}
			checkJSONEqual(t, written, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Qumulo":["auth_id:51"]},"Action":["s3:GetBucketLocation","s3:GetObject","s3:ListBucket","s3:PutObject","s3:AbortMultipartUpload","s3:ListBucketMultipartUploads","s3:ListMultipartUploadParts","s3:DeleteObject"]}]}`)
		})
	}
}

func TestConfirmBucketPolicy(t *testing.T) {
	for input, want := range map[string]bool{"s\n": true, "SIM\n": true, "\n": false, "n\n": false, "": false} {
		var out bytes.Buffer
		confirmed, err := confirmBucketPolicy(strings.NewReader(input), &out, "partilhado", "local:ana", "rwd")
		if err != nil || confirmed != want {
			t.Errorf("%q: confirmado %t, erro %v", input, confirmed, err)
		}
		if !strings.Contains(out.String(), "Os outros utilizadores perdem") || !strings.Contains(out.String(), "local:ana (rwd)") {
			t.Errorf("aviso incompleto: %s", out.String())
		}
	}
}
