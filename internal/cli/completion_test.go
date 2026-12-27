package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompletionCandidates(t *testing.T) {
	t.Setenv("QUMULO_CONFIG", filepath.Join(t.TempDir(), "inexistente", "config.json"))
	for _, test := range []struct {
		input string
		want  string
	}{
		{"prefix=fi", "files\n"},
		{"prefix=l files", "ls\n"},
		{"prefix=--r files ls", "--recursive\n"},
		{"prefix=-r files ls", "-r\n"},
		{"prefix=--f files upload", "--force\n"},
		{"prefix=--f files ls", ""},
		{"prefix=--f upload", ""},
		{"prefix=--f files rm --", ""},
		{"prefix=--b admin bucket-access grant", "--bucket\n"},
		{"prefix=po completion", "powershell\n"},
		{"prefix= completion install", ""},
		{"--describe prefix=fi", "files\tListar e transferir ficheiros pela API\n"},
		{"--describe prefix=bucket admin", "buckets\tListar buckets S3 registados\nbucket\tGerir buckets S3\nbucket-access\tGerir acesso a buckets S3\n"},
		{"--describe prefix=--h admin", "--help\tMostrar a ajuda\n"},
		{"--describe prefix=--r files ls", "--recursive\tListar subdiretórios\n"},
		{"--describe prefix=list configure", "list\tMostrar a configuração efetiva\n"},
	} {
		t.Run(test.input, func(t *testing.T) {
			var out bytes.Buffer
			args := append([]string{"__complete"}, strings.Fields(test.input)...)
			if err := Run(t.Context(), args, nil, &out, io.Discard); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); got != test.want {
				t.Fatalf("autocomplete devolveu %q, esperado %q", got, test.want)
			}
		})
	}
}

func TestCompletionGeneration(t *testing.T) {
	for _, test := range []struct{ shell, registration string }{
		{"bash", "complete -o default"},
		{"zsh", "compdef _qumulo_cli_complete"},
		{"fish", "complete -c"},
		{"powershell", "Register-ArgumentCompleter -Native"},
	} {
		t.Run(test.shell, func(t *testing.T) {
			var out bytes.Buffer
			if err := Run(t.Context(), []string{"completion", test.shell}, nil, &out, io.Discard); err != nil {
				t.Fatal(err)
			}
			script := out.String()
			if !strings.Contains(script, test.registration) || !strings.Contains(script, "__complete") ||
				strings.Contains(script, "@COMMANDS@") || strings.Contains(script, "Destinos da instalação") {
				t.Fatalf("script inesperado: %s", script)
			}
		})
	}
}

func TestCompletionDoesNotWriteShellProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	path := filepath.Join(home, ".zshrc")
	original := []byte("# personalização\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"completion"}, {"completion", "zsh"}, {"completion", "generate", "zsh"},
		{"completion", "install", "zsh"},
	} {
		var out bytes.Buffer
		err := Run(t.Context(), args, nil, &out, io.Discard)
		if len(args) > 1 && args[1] == "install" {
			if err == nil || !strings.Contains(err.Error(), "foi retirado") || out.Len() != 0 {
				t.Fatalf("instalador antigo ainda ativo: %v, %q", err, out.String())
			}
		} else if err != nil || len(args) == 1 && !strings.Contains(out.String(), "Uso:") ||
			len(args) > 1 && !strings.Contains(out.String(), "compdef") {
			t.Fatalf("saída inesperada para %v: %v, %q", args, err, out.String())
		}
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("perfil alterado: %q, %v", got, err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 {
		t.Fatalf("foram criados ficheiros no perfil: %v, %v", entries, err)
	}
}
