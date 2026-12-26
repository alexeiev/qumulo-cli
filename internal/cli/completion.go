package cli

import (
	"embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/pflag"
)

//go:embed completion/*
var completionScripts embed.FS

var completionShells = []string{"bash", "zsh", "fish", "powershell"}
var completionCommandName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func runCompletion(args []string, out io.Writer) error {
	if len(args) == 0 || len(args) == 1 && helpRequested(args[0]) {
		_, err := fmt.Fprintln(out, `Escrever o script de autocomplete na saída padrão.

Uso:
  qumulo-cli completion <bash|zsh|fish|powershell>

Exemplo:
  qumulo-cli completion bash > qumulo-cli-completion.bash`)
		return err
	}
	if args[0] == "install" {
		return fmt.Errorf("completion install foi retirado. Use qumulo-cli completion <shell> para gerar o script")
	}
	if args[0] == "generate" {
		args = args[1:]
	}
	if len(args) != 1 {
		return fmt.Errorf("uso: qumulo-cli completion <bash|zsh|fish|powershell>")
	}
	script, err := completionScript(strings.ToLower(args[0]))
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, script)
	return err
}

func completionScript(shell string) (string, error) {
	if !slices.Contains(completionShells, shell) {
		return "", fmt.Errorf("shell desconhecida %q. Use bash, zsh, fish ou powershell", shell)
	}
	script, err := completionScripts.ReadFile("completion/" + shell)
	if err != nil {
		return "", err
	}
	names := []string{"qumulo-cli", "qumulo-cli.exe"}
	// Also register the platform-specific name used by Makefile builds.
	if executable := filepath.Base(os.Args[0]); completionCommandName.MatchString(executable) && !slices.Contains(names, executable) {
		names = append(names, executable)
	}
	if shell == "powershell" {
		return strings.ReplaceAll(string(script), "@COMMANDS@", "'"+strings.Join(names, "', '")+"'"), nil
	}
	return strings.ReplaceAll(string(script), "@COMMANDS@", strings.Join(names, " ")), nil
}

// writeCompletions is called by the shell adapters before loading any cluster configuration.
func writeCompletions(out io.Writer, args []string) error {
	described := len(args) > 0 && args[0] == "--describe"
	if described {
		args = args[1:]
	}
	if len(args) == 0 {
		return nil
	}
	prefix, ok := strings.CutPrefix(args[0], "prefix=")
	if !ok {
		return nil
	}
	for _, candidate := range completionCandidates(args[1:], prefix) {
		if !strings.HasPrefix(candidate.name, prefix) || described && prefix == "" && strings.HasPrefix(candidate.name, "-") {
			continue
		}
		line := candidate.name
		if described {
			line += "\t" + strings.Join(strings.Fields(candidate.description), " ")
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

type completionCandidate struct {
	name, description string
}

func completionCandidates(words []string, prefix string) []completionCandidate {
	help := []completionCandidate{{"--help", "Mostrar a ajuda"}, {"-h", "Mostrar a ajuda"}}
	if len(words) == 0 {
		candidates := append(help, completionCandidate{"--version", "Mostrar a versão"})
		for _, entry := range rootCommands {
			candidates = append(candidates, completionCandidate{entry.name, entry.summary})
		}
		for _, group := range commandGroups {
			candidates = append(candidates, completionCandidate{group.name, group.summary})
		}
		return candidates
	}
	if words[0] == "man" {
		return manCompletionCandidates(words[1:], prefix)
	}
	command, invocation, remaining := resolveCommand(words)
	if group := findCommandGroup(invocation); group != nil {
		if len(remaining) != 0 {
			return nil
		}
		for _, entry := range group.commands {
			help = append(help, completionCandidate{entry.name, entry.summary})
		}
		return help
	}
	if command == "completion" {
		if len(remaining) != 0 && (len(remaining) != 1 || remaining[0] != "generate") {
			return nil
		}
		for _, shell := range completionShells {
			help = append(help, completionCandidate{shell, "Gerar o script para " + shell})
		}
		return help
	}
	if command == "configure" && len(remaining) == 0 && !strings.HasPrefix(prefix, "-") {
		return []completionCandidate{
			{"list", lookupHelp("configure list").summary},
			{"s3", lookupHelp("configure s3").summary},
		}
	}
	if !strings.HasPrefix(prefix, "-") || slices.Contains(remaining, "--") {
		return nil
	}
	flags, _, _, err := commandFlags(command, invocation)
	if err != nil {
		return nil
	}
	flags.VisitAll(func(flag *pflag.Flag) {
		if !flag.Hidden {
			help = append(help, completionCandidate{"--" + flag.Name, flag.Usage})
			if flag.Shorthand != "" {
				help = append(help, completionCandidate{"-" + flag.Shorthand, flag.Usage})
			}
		}
	})
	return help
}

// manCompletionCandidates suggests the next word of a catalog path.
func manCompletionCandidates(words []string, prefix string) []completionCandidate {
	if strings.HasPrefix(prefix, "-") {
		if len(words) == 0 {
			return []completionCandidate{{"--help", "Mostrar a ajuda"}, {"-h", "Mostrar a ajuda"}}
		}
		return nil
	}
	parent := strings.Join(words, " ")
	var candidates []completionCandidate
	for _, entry := range manCatalog() {
		name := entry.path
		if parent != "" {
			var ok bool
			if name, ok = strings.CutPrefix(name, parent+" "); !ok {
				continue
			}
		}
		if !strings.Contains(name, " ") {
			candidates = append(candidates, completionCandidate{name, entry.summary})
		}
	}
	return candidates
}
