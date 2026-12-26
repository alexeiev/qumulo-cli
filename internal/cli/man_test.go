package cli

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestManCatalogMatchesExamples(t *testing.T) {
	seen := map[string]bool{}
	for _, entry := range manCatalog() {
		if seen[entry.path] {
			t.Errorf("entrada duplicada: %s", entry.path)
		}
		seen[entry.path] = true
		if entry.summary == "" {
			t.Errorf("%s sem resumo", entry.path)
		}
		if entry.leaf && len(manExamples[entry.path]) == 0 {
			t.Errorf("comando %s sem exemplo", entry.path)
		}
		if !entry.leaf && len(manExamples[entry.path]) != 0 {
			t.Errorf("grupo %s não deve ter exemplos próprios", entry.path)
		}
	}
	for path := range manExamples {
		if !seen[path] {
			t.Errorf("exemplos para comando inexistente: %s", path)
		}
	}
	for name := range queries {
		if !seen["admin "+name] {
			t.Errorf("consulta %s fora do catálogo", name)
		}
	}
}

func TestManExamplesAreValid(t *testing.T) {
	for path, examples := range manExamples {
		for _, example := range examples {
			t.Run(example, func(t *testing.T) {
				fields := strings.Fields(example)
				if len(fields) < 2 || fields[0] != "qumulo-cli" {
					t.Fatalf("exemplo deve começar por qumulo-cli: %q", example)
				}
				args := fields[1:]
				command, invocation, rest := resolveCommand(args)
				if strings.Join(args[:len(args)-len(rest)], " ") != invocation {
					t.Fatalf("resolução inesperada")
				}
				switch command {
				case "completion":
					if len(rest) != 1 || !slices.Contains(completionShells, rest[0]) {
						t.Fatalf("shell inválida: %q", example)
					}
					return
				case "man":
					var out bytes.Buffer
					if err := runMan(rest, &out); err != nil {
						t.Fatal(err)
					}
					return
				}
				if invocation != path && !(command == "configure" && path == "configure") {
					if strings.Join(strings.Fields(path), " ") != invocation {
						t.Fatalf("exemplo de %q resolve para %q", path, invocation)
					}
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
				case "cp", "upload", "download", "s3 upload", "s3 download":
					if strings.HasPrefix(command, "s3") {
						return
					}
					if _, _, err := transferPaths(command, "/S3Bucket", operands[0], operands[1]); err != nil {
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
}

func TestManOutput(t *testing.T) {
	var index bytes.Buffer
	if err := Run(t.Context(), []string{"man"}, nil, &index, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, entry := range manCatalog() {
		if !strings.Contains(index.String(), entry.path) {
			t.Errorf("índice sem %s", entry.path)
		}
		var page bytes.Buffer
		if err := Run(t.Context(), strings.Fields("man "+entry.path), nil, &page, io.Discard); err != nil {
			t.Fatalf("man %s: %v", entry.path, err)
		}
		if entry.leaf && (!strings.Contains(page.String(), "Uso:") || !strings.Contains(page.String(), "Exemplos:")) {
			t.Errorf("página incompleta para %s: %s", entry.path, page.String())
		}
		for _, example := range manExamples[entry.path] {
			if !strings.Contains(page.String(), example) {
				t.Errorf("man %s sem o exemplo %q", entry.path, example)
			}
		}
	}
	var page bytes.Buffer
	if err := Run(t.Context(), []string{"man", "admin", "user"}, nil, &page, io.Discard); err != nil || !strings.Contains(page.String(), "admin user create --name ana") {
		t.Fatalf("grupo sem exemplos: %v, %s", err, page.String())
	}
	if err := Run(t.Context(), []string{"man", "nada"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("esperado erro para comando desconhecido")
	}
}

func TestManInHelpAndCompletion(t *testing.T) {
	var help bytes.Buffer
	if err := Run(t.Context(), nil, nil, &help, io.Discard); err != nil || !strings.Contains(help.String(), "man ") {
		t.Fatalf("ajuda sem man: %v", err)
	}
	for _, test := range []struct{ input, want string }{
		{"prefix=ma", "man\n"},
		{"prefix=fi man", "files\n"},
		{"prefix=c man files", "cp\n"},
		{"prefix=u man admin", "user\n"},
		{"prefix=cr man admin user", "create\n"},
	} {
		var out bytes.Buffer
		args := append([]string{"__complete"}, strings.Fields(test.input)...)
		if err := Run(t.Context(), args, nil, &out, io.Discard); err != nil || out.String() != test.want {
			t.Errorf("%s: %q, %v (esperado %q)", test.input, out.String(), err, test.want)
		}
	}
}
