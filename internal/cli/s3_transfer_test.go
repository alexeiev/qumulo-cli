package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestS3CommandsThroughHTTPS(t *testing.T) {
	const payload = "objeto S3"
	var uploads, removals atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=test-key/") {
			t.Error("pedido S3 sem assinatura esperada")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			switch r.URL.Query().Get("continuation-token") {
			case "":
				fmt.Fprint(w, `<ListAllMyBucketsResult><Buckets><Bucket><Name>primeiro-bucket</Name></Bucket></Buckets><ContinuationToken>next</ContinuationToken></ListAllMyBucketsResult>`)
			case "next":
				fmt.Fprint(w, `<ListAllMyBucketsResult><Buckets><Bucket><Name>segundo-bucket</Name></Bucket></Buckets></ListAllMyBucketsResult>`)
			default:
				t.Errorf("cursor inesperado na listagem de buckets: %s", r.URL.RawQuery)
				w.WriteHeader(http.StatusBadRequest)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/bucket" && r.URL.Query().Get("list-type") == "2":
			switch r.URL.Query().Get("prefix") {
			case "pasta/":
				fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>pasta/</Key><Size>0</Size></Contents></ListBucketResult>`)
				return
			case "pasta-cheia/":
				fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>pasta-cheia/</Key><Size>0</Size></Contents><Contents><Key>pasta-cheia/sonda.txt</Key><Size>1</Size></Contents></ListBucketResult>`)
				return
			}
			if r.URL.Query().Get("prefix") != "relatórios/" {
				t.Errorf("prefixo incorreto: %q", r.URL.RawQuery)
			}
			if cursor := r.URL.Query().Get("continuation-token"); cursor == "" {
				fmt.Fprint(w, `<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>cursor</NextContinuationToken><EncodingType>url</EncodingType><Contents><Key>relat%C3%B3rios%2F100%25%20%2B.txt</Key><Size>9</Size></Contents></ListBucketResult>`)
				return
			} else if cursor != "cursor" {
				t.Errorf("cursor incorreto: %q", cursor)
			}
			fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>relatórios/segundo.txt</Key><Size>1</Size></Contents></ListBucketResult>`)
		case r.Method == http.MethodDelete:
			removals.Add(1)
			query := r.URL.Query()
			if len(query) != 1 || query.Get("x-id") != "DeleteObject" {
				t.Errorf("DELETE enviado com query inesperada: %q", r.URL.RawQuery)
			}
			switch r.URL.Path {
			case "/bucket/relatórios/100% +.txt", "/bucket/pasta/":
				w.WriteHeader(http.StatusNoContent)
			case "/bucket/versionado.txt":
				w.Header().Set("x-amz-delete-marker", "true")
				w.WriteHeader(http.StatusNoContent)
			case "/bucket/protegido.txt":
				w.WriteHeader(http.StatusForbidden)
			case "/bucket/indisponivel.txt":
				w.WriteHeader(http.StatusServiceUnavailable)
			default:
				t.Errorf("DELETE inesperado para %s", r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}
		case r.Method == http.MethodHead && r.URL.Path == "/bucket/relatórios/100% +.txt":
			if uploads.Load() == 0 {
				w.WriteHeader(http.StatusNotFound)
			} else {
				w.WriteHeader(http.StatusOK)
			}
		case r.Method == http.MethodHead && r.URL.Path == "/bucket/sem-escrita":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodHead && r.URL.Path == "/bucket/sem-consulta":
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodPut && r.URL.Path == "/bucket/sem-escrita":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		case r.Method == http.MethodPut && r.URL.Path == "/bucket/relatórios/100% +.txt":
			uploads.Add(1)
			content, err := io.ReadAll(r.Body)
			if err != nil || string(content) != payload || r.ContentLength != int64(len(payload)) {
				t.Errorf("conteúdo inesperado no PUT: %q, %v", content, err)
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/bucket/relatórios/100% +.txt":
			fmt.Fprint(w, payload)
		case r.Method == http.MethodGet && r.URL.Path == "/bucket/incompleto":
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, "parcial")
		default:
			t.Errorf("pedido inesperado: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	t.Setenv("QUMULO_CONFIG", filepath.Join(dir, "config.json"))
	t.Setenv(s3Endpoint, server.URL)
	t.Setenv(s3Region, "local")
	t.Setenv(s3AccessID, "test-key")
	t.Setenv(s3Secret, "test-secret")
	var output bytes.Buffer
	run := func(args ...string) error {
		output.Reset()
		return Run(context.Background(), args, os.Stdin, &output, io.Discard)
	}
	if err := run("s3", "ls", "s3://bucket/relatórios/"); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("o cliente devia rejeitar o certificado de teste por padrão: %v", err)
	}

	// Supply the test CA through the test transport only.
	restore := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = restore }()

	if err := run("s3", "ls"); err != nil || output.String() != "BUCKET\nprimeiro-bucket\nsegundo-bucket\n" {
		t.Fatalf("listagem S3 de buckets inesperada: %q, %v", &output, err)
	}

	if err := run("s3", "ls", "s3://bucket/relatórios/"); err != nil ||
		strings.Count(output.String(), "TAMANHO (BYTES)") != 1 ||
		!strings.Contains(output.String(), "CHAVE") || !strings.Contains(output.String(), "100% +.txt") || !strings.Contains(output.String(), "segundo.txt") {
		t.Fatalf("listagem inesperada: %s, %v", &output, err)
	}
	source := filepath.Join(dir, "origem")
	if err := os.WriteFile(source, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	object := "s3://bucket/relatórios/100% +.txt"
	if err := run("s3", "upload", source, object); err != nil || uploads.Load() != 1 {
		t.Fatalf("não criou uma chave nova sem --force: %v", err)
	}
	if err := run("s3", "upload", source, object); err == nil || !strings.Contains(err.Error(), "já existe") || uploads.Load() != 1 {
		t.Fatalf("objeto existente devia ficar protegido: %v", err)
	}
	if err := run("s3", "upload", "--force", source, object); err != nil || uploads.Load() != 2 {
		t.Fatalf("upload S3 forçado: %v", err)
	}
	for _, name := range []string{"sem-consulta", "sem-escrita"} {
		if err := run("s3", "upload", source, "s3://bucket/"+name); err == nil ||
			!strings.Contains(err.Error(), "acesso negado (HTTP 403)") || !strings.Contains(err.Error(), "política do bucket e a ACL") {
			t.Fatalf("diagnóstico incorreto para %s: %v", name, err)
		}
	}
	dest := filepath.Join(dir, "destino")
	if err := run("s3", "download", object, dest); err != nil {
		t.Fatal(err)
	}
	if err := run("s3", "download", "--force", "s3://bucket/incompleto", dest); err == nil {
		t.Fatal("download incompleto foi aceite")
	}
	content, err := os.ReadFile(dest)
	if err != nil || string(content) != payload {
		t.Fatalf("destino alterado após falha: %q, %v", content, err)
	}
	if err := run("s3", "rm", object); err == nil || !strings.Contains(err.Error(), "exige confirmação") {
		t.Fatalf("remoção sem confirmação devia falhar: %v", err)
	}
	for _, location := range []string{"s3://bucket", "s3://bucket/", "s3://bucket//", "s3://bucket/pasta//", "s3://bucket/../sonda.txt", "s3://bucket/pasta//sonda.txt"} {
		if err := run("s3", "rm", "--yes", location); err == nil {
			t.Fatalf("remoção aceitou alvo inválido: %s", location)
		}
	}
	if err := run("s3", "rm", "--yes", object, "s3://bucket/versionado.txt"); err == nil || removals.Load() != 0 {
		t.Fatalf("remoção devia exigir uma única chave: %v", err)
	}
	if err := run("s3", "rm", "--yes", object); err != nil || removals.Load() != 1 {
		t.Fatalf("remoção S3: %v", err)
	}
	if err := run("s3", "rm", "-y", "s3://bucket/versionado.txt"); err != nil ||
		!strings.Contains(output.String(), "Marcador de exclusão criado") {
		t.Fatalf("remoção versionada: %s, %v", &output, err)
	}
	if err := run("s3", "rm", "-y", "s3://bucket/protegido.txt"); err == nil ||
		!strings.Contains(err.Error(), "remover objeto S3: acesso negado (HTTP 403)") {
		t.Fatalf("diagnóstico incorreto para remoção recusada: %v", err)
	}
	if err := run("s3", "rm", "-y", "s3://bucket/indisponivel.txt"); err == nil || removals.Load() != 4 {
		t.Fatalf("o DELETE falhado devia ser tentado uma única vez: %v, %d", err, removals.Load())
	}
	if err := run("s3", "rm", "-y", "s3://bucket/pasta-cheia/"); err == nil ||
		!strings.Contains(err.Error(), "contém objetos") || removals.Load() != 4 {
		t.Fatalf("um diretório com objetos deve ser protegido: %v, %d", err, removals.Load())
	}
	if err := run("s3", "rm", "-y", "s3://bucket/pasta/"); err != nil || removals.Load() != 5 {
		t.Fatalf("um diretório vazio deve ser removido pela chave com barra final: %v, %d", err, removals.Load())
	}
	if err := run("configure", "list"); err != nil || strings.Contains(output.String(), "test-secret") ||
		strings.Contains(output.String(), "test-key") || strings.Count(output.String(), "***") < 2 {
		t.Fatalf("configuração não mascarada: %v", err)
	}
}

func TestConfigureS3PersistsOnlyConnectionSettings(t *testing.T) {
	dir := t.TempDir()
	profilePath := filepath.Join(dir, "config.json")
	t.Setenv("QUMULO_CONFIG", profilePath)
	t.Setenv(s3Secret, "session-only")
	answers := filepath.Join(dir, "answers")
	if err := os.WriteFile(answers, []byte("https://cluster.example:9000\n\nkey-id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(answers)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := Run(context.Background(), []string{"configure", "s3"}, input, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	profile, err := loadProfile(profilePath, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(profile) != 3 || profile[s3Endpoint] != "https://cluster.example:9000" ||
		profile[s3Region] != "local" || profile[s3AccessID] != "key-id" {
		t.Fatal("perfil S3 não contém exclusivamente endpoint, região e ID")
	}
}

func TestConfirmS3Removal(t *testing.T) {
	for _, test := range []struct {
		input string
		want  bool
	}{
		{"sim\n", true}, {"S\n", true}, {"n\n", false}, {"\n", false}, {"sim", false},
	} {
		var out bytes.Buffer
		confirmed, err := confirmS3Removal(strings.NewReader(test.input), &out, "s3://bucket/sonda.txt", "https://cluster.example:9000")
		if err != nil || confirmed != test.want {
			t.Fatalf("confirmação para %q: %v, %v", test.input, confirmed, err)
		}
		if !strings.Contains(out.String(), "s3://bucket/sonda.txt") || !strings.Contains(out.String(), "https://cluster.example:9000") {
			t.Fatalf("confirmação omitiu o alvo: %q", out.String())
		}
	}
}
