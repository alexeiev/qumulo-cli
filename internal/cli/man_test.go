package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"qumulo-cli/internal/qumulo"
)

// manExamples extracts "qumulo-cli ..." examples from the manual.
func manExamples(t *testing.T) []string {
	t.Helper()
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"man"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var examples []string
	for _, line := range strings.Split(out.String(), "\n") {
		rest, ok := strings.CutPrefix(line, "  qumulo-cli ")
		if !ok {
			continue
		}
		command, _, _ := strings.Cut(rest, "  ")
		examples = append(examples, strings.TrimSpace(command))
	}
	return examples
}

func TestManCoversCatalog(t *testing.T) {
	covered := map[string]bool{}
	for _, example := range manExamples(t) {
		_, invocation, _ := resolveCommand(strings.Fields(example))
		covered[invocation] = true
	}
	var want []string
	for _, entry := range rootCommands {
		want = append(want, entry.name)
	}
	want = append(want, "configure list", "configure s3")
	for _, group := range slices.Concat(commandGroups, adminCommandGroups) {
		want = append(want, group.name)
		for _, entry := range group.commands {
			if findCommandGroup(group.name+" "+entry.name) == nil {
				want = append(want, group.name+" "+entry.name)
			}
		}
	}
	for _, path := range want {
		if !covered[path] {
			t.Errorf("manual sem exemplo para %q", path)
		}
	}
}

func TestManPagerDoesNotRetryAfterStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("o teste usa scripts POSIX")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for name, content := range map[string]string{
		"less": "#!/bin/sh\n/bin/cat\nexit 1\n",
		"more": "#!/bin/sh\necho 'paginador inesperado'\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	out, err := os.CreateTemp(dir, "manual-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	if err := showWithLess("manual\n", out); err == nil || !strings.Contains(err.Error(), "less") {
		t.Fatalf("erro inesperado do paginador: %v", err)
	}
	content, err := os.ReadFile(out.Name())
	if err != nil || string(content) != "manual\n" {
		t.Fatalf("saída do paginador: %q (%v)", content, err)
	}
}

func TestManExamplesAreValid(t *testing.T) {
	examples := manExamples(t)
	if len(examples) == 0 {
		t.Fatal("manual sem exemplos")
	}
	for _, example := range examples {
		t.Run(example, func(t *testing.T) {
			args := strings.Fields(example)
			if args[0] == "<comando>" {
				return
			}
			command, invocation, rest := resolveCommand(args)
			if findCommandGroup(invocation) != nil || command == "completion" || command == "man" {
				var output bytes.Buffer
				if err := Run(t.Context(), args, nil, &output, io.Discard); err != nil {
					t.Fatal(err)
				}
				if output.Len() == 0 {
					t.Fatal("exemplo sem saída")
				}
				return
			}
			flags, opts, _, err := commandFlags(command, invocation)
			if err != nil {
				t.Fatal(err)
			}
			flags.SetOutput(io.Discard)
			if err := flags.Parse(rest); err != nil {
				t.Fatal(err)
			}
			operands := flags.Args()
			if len(operands) < opts.minimum || len(operands) > opts.maximum {
				t.Fatalf("número de operandos inválido: %q", example)
			}
			if err := opts.admin.validate(command, flags); err != nil {
				t.Fatal(err)
			}
			switch command {
			case "files ls":
				if len(operands) == 0 {
					if opts.recursive {
						t.Fatal("--recursive requer um caminho remoto")
					}
				} else if _, err := qumulo.Resolve("/S3Bucket", operands[0], false); err != nil {
					t.Fatal(err)
				}
			case "files upload", "files download":
				if _, _, err := transferPaths(command, "/S3Bucket", operands[0], operands[1]); err != nil {
					t.Fatal(err)
				}
			case "s3 ls":
				if len(operands) == 1 {
					if _, _, err := parseS3Location(operands[0], false); err != nil {
						t.Fatal(err)
					}
				}
			case "s3 upload", "s3 download", "s3 rm":
				location := operands[0]
				if command == "s3 upload" {
					if remote(operands[0]) {
						t.Fatal("a origem do upload deve ser local")
					}
					location = operands[1]
				}
				if command == "s3 download" && remote(operands[1]) {
					t.Fatal("o destino do download deve ser local")
				}
				if _, _, err := parseS3Location(location, true); err != nil {
					t.Fatal(err)
				}
			case "api":
				if err := validateAPI(operands[0], operands[1], opts.dataFile); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestManOutputAndHelp(t *testing.T) {
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"man"}, nil, &out, io.Discard); err != nil || out.String() != manual {
		t.Fatalf("man devolveu %v, %q", err, out.String())
	}
	for _, path := range []string{"files", "files upload", "admin bucket-access grant", "-h", "--help"} {
		args := append([]string{"man"}, strings.Fields(path)...)
		if err := Run(t.Context(), args, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "sem argumentos") {
			t.Errorf("man %s: erro inesperado: %v", path, err)
		}
	}
	for _, path := range []string{"files upload", "admin bucket-access grant"} {
		var page bytes.Buffer
		args := append(strings.Fields(path), "-h")
		if err := Run(t.Context(), args, nil, &page, io.Discard); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(page.String(), "Uso: qumulo-cli "+path+" ") || strings.Contains(page.String(), manSeparator) {
			t.Errorf("%s -h: saída inesperada: %q", path, page.String())
		}
	}
	if candidates := completionCandidates([]string{"man"}, "-"); len(candidates) != 0 {
		t.Errorf("man sugere argumentos: %v", candidates)
	}
	var help bytes.Buffer
	if err := Run(t.Context(), nil, nil, &help, io.Discard); err != nil || !strings.Contains(help.String(), "man ") {
		t.Fatalf("ajuda sem man: %v", err)
	}
	var complete bytes.Buffer
	if err := Run(t.Context(), []string{"__complete", "prefix=ma"}, nil, &complete, io.Discard); err != nil || complete.String() != "man\n" {
		t.Fatalf("completion sem man: %v, %q", err, complete.String())
	}
}
