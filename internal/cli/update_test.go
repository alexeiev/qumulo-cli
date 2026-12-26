//go:build (linux && !android) || (darwin && !ios)

package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUpdatePreservesExecutableUntilValidated(t *testing.T) {
	arch, err := updateArchitecture(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const current = "1.9.4"
	oldBinary := []byte("#!/bin/sh\nprintf '%s\\n' 1.9.4\n")
	newBinary := []byte("#!/bin/sh\nprintf '%s\\n' 1.10.0\n")
	for _, scenario := range []struct {
		name, tag, answer, wantOutput, validationError string
		metadataOnly, corrupt, invalidArchive          bool
		unsupportedOS, missingAsset                    bool
		updated                                        bool
		payload                                        []byte
	}{
		{name: "recusada", tag: "v1.10.0", answer: "n\n", metadataOnly: true, wantOutput: "Atualização cancelada."},
		{name: "EOF sem confirmação", tag: "v1.10.0", metadataOnly: true, wantOutput: "Atualização cancelada."},
		{name: "aceite sem quebra de linha", tag: "v1.10.0", answer: "s", updated: true, payload: newBinary, wantOutput: "atualizada para 1.10.0"},
		{name: "já atualizada", tag: "v1.9.4", metadataOnly: true, wantOutput: "Nenhuma atualização disponível."},
		{name: "versão instalada superior", tag: "v1.9.3", metadataOnly: true, wantOutput: "Nenhuma atualização disponível."},
		{name: "tag instável", tag: "v1.10.0-rc.1", metadataOnly: true, validationError: "tag inválida"},
		{name: "SO incompatível", tag: "v1.10.0", answer: "sim\n", metadataOnly: true, unsupportedOS: true, validationError: "incompatível"},
		{name: "asset ausente", tag: "v1.10.0", answer: "s\n", missingAsset: true, validationError: "HTTP 404"},
		{name: "checksum divergente", tag: "v1.10.0", answer: "s\n", corrupt: true, validationError: "SHA-256 divergente"},
		{name: "arquivo inválido com checksum correto", tag: "v1.10.0", answer: "s\n", invalidArchive: true, validationError: "extrair o binário"},
		{name: "binário com outra versão", tag: "v1.10.0", answer: "s\n", payload: oldBinary, validationError: "não corresponde à versão"},
		{name: "aceite", tag: "v1.10.0", answer: "S\n", updated: true, payload: newBinary, wantOutput: "atualizada para 1.10.0"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "qumulo-cli-local")
			link := filepath.Join(dir, "qumulo-cli")
			if err := os.WriteFile(target, oldBinary, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(target, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if scenario.unsupportedOS {
				command, oldSystem := "uname", "3.1.10"
				if runtime.GOOS == "darwin" {
					command, oldSystem = "sw_vers", "12.7.6"
				}
				shim := filepath.Join(t.TempDir(), command)
				if err := os.WriteFile(shim, fmt.Appendf(nil, "#!/bin/sh\nprintf '%%s\\n' %s\n", oldSystem), 0o755); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", filepath.Dir(shim)+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
			archive := makeUpdateArchive(t, scenario.payload)
			if scenario.invalidArchive {
				archive = []byte("conteúdo que não é um arquivo tar.gz")
			}
			asset := fmt.Sprintf("qumulo-cli-%s-%s-%s.tar.gz", scenario.tag, runtime.GOOS, arch)
			baseURL := updateAssetURL + scenario.tag + "/"
			var requested []string
			client := &http.Client{Transport: updateTestTransport(func(req *http.Request) (*http.Response, error) {
				requested = append(requested, req.URL.String())
				wantTimeout := 2 * time.Minute
				if req.URL.String() == baseURL+asset {
					wantTimeout = 30 * time.Minute
				}
				deadline, ok := req.Context().Deadline()
				if remaining := time.Until(deadline); !ok || remaining > wantTimeout || remaining < wantTimeout-time.Second {
					t.Fatalf("prazo de %s: %v, esperado: %v", req.URL, remaining, wantTimeout)
				}
				var reply []byte
				status := http.StatusOK
				switch req.URL.String() {
				case latestUpdateURL:
					reply = fmt.Appendf(nil, `{"tag_name":%q}`, scenario.tag)
				case baseURL + "checksums.txt":
					reply = fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(archive), asset)
				case baseURL + asset:
					reply = archive
					if scenario.corrupt {
						reply = []byte("download corrompido")
					}
					if scenario.missingAsset {
						status = http.StatusNotFound
					}
				default:
					t.Fatalf("pedido inesperado: %s", req.URL)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(reply))}, nil
			})}
			var out bytes.Buffer
			err := updateCLI(t.Context(), client, current, func() (string, error) { return link, nil }, strings.NewReader(scenario.answer), &out)
			wantRequests := []string{latestUpdateURL}
			if !scenario.metadataOnly {
				wantRequests = append(wantRequests, baseURL+"checksums.txt", baseURL+asset)
			}
			if !slices.Equal(requested, wantRequests) {
				t.Fatalf("pedidos: %v, esperado: %v", requested, wantRequests)
			}
			if scenario.validationError == "" && err != nil || scenario.validationError != "" && (err == nil || !strings.Contains(err.Error(), scenario.validationError)) {
				t.Fatalf("erro: %v, esperado: %q", err, scenario.validationError)
			}
			if scenario.wantOutput != "" && !strings.Contains(out.String(), scenario.wantOutput) {
				t.Fatalf("saída: %q, devia incluir %q", &out, scenario.wantOutput)
			}
			wantBinary := oldBinary
			if scenario.updated {
				wantBinary = newBinary
			}
			actual, err := os.ReadFile(link)
			if err != nil || !bytes.Equal(actual, wantBinary) {
				t.Fatalf("executável inesperado: %q (%v)", actual, err)
			}
			info, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o750 {
				t.Fatalf("permissões: %04o, esperadas: 0750", mode)
			}
			if actual, err := os.Readlink(link); err != nil || actual != target {
				t.Fatalf("ligação simbólica alterada: %q (%v)", actual, err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
				t.Fatalf("ficheiros inesperados após a atualização: %v (%v)", entries, err)
			}
		})
	}
}

func TestUpdateRejectsDevelopmentBuildBeforeDownloading(t *testing.T) {
	client := &http.Client{Transport: updateTestTransport(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("pedido inesperado: %s", req.URL)
		return nil, nil
	})}
	err := updateCLI(t.Context(), client, "dev", nil, strings.NewReader("s\n"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "compilação de desenvolvimento") {
		t.Fatalf("erro inesperado: %v", err)
	}
}

type updateTestTransport func(*http.Request) (*http.Response, error)

func (transport updateTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func makeUpdateArchive(t *testing.T, binary []byte) []byte {
	t.Helper()
	var archive bytes.Buffer
	compressed := gzip.NewWriter(&archive)
	entries := tar.NewWriter(compressed)
	if err := entries.WriteHeader(&tar.Header{Name: "qumulo-cli", Mode: 0o755, Size: int64(len(binary))}); err != nil {
		t.Fatal(err)
	}
	if _, err := entries.Write(binary); err != nil {
		t.Fatal(err)
	}
	if err := entries.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}
