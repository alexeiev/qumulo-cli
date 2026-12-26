package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

// manEntry is one node of the command catalog. Leaves are runnable commands.
type manEntry struct {
	path, summary string
	leaf          bool
}

const manUsageText = `Mostrar o manual de um comando, com a sintaxe, as opções e exemplos.

Uso:
  qumulo-cli man [comando [subcomando]]

Sem argumentos, lista todos os comandos. Com um grupo, como files ou admin,
mostra os subcomandos e os exemplos de cada um.

Exemplos
  qumulo-cli man
  qumulo-cli man files cp
  qumulo-cli man admin bucket-access grant`

// manExamples maps each runnable command path to examples that must be valid.
var manExamples = map[string][]string{
	"configure": {
		"qumulo-cli configure",
		"qumulo-cli configure --host qumulo.exemplo.local --user admin",
		"qumulo-cli configure --host qumulo.exemplo.local --user admin --password-stdin",
	},
	"configure list": {"qumulo-cli configure list"},
	"configure s3":   {"qumulo-cli configure s3"},
	"api": {
		"qumulo-cli api GET /v1/cluster/settings",
		"qumulo-cli api GET /v1/version --anonymous",
		"qumulo-cli api POST /v1/exemplo/recurso --data-file corpo.json",
	},
	"completion": {
		"qumulo-cli completion bash",
		"qumulo-cli completion zsh",
	},
	"man":         {"qumulo-cli man", "qumulo-cli man files cp"},
	"auth login":  {"qumulo-cli auth login"},
	"auth logout": {"qumulo-cli auth logout"},
	"files ls": {
		"qumulo-cli files ls",
		"qumulo-cli files ls s3://s3-teste/subdir --recursive",
	},
	"files cp": {
		"qumulo-cli files cp ./sonda.txt s3://s3-teste/subdir/",
		"qumulo-cli files cp s3://s3-teste/sonda.txt s3://arquivo/copia.txt --force",
	},
	"files upload": {
		"qumulo-cli files upload ./sonda.txt s3://s3-teste/sonda.txt",
		"qumulo-cli files upload ./sonda.txt s3://s3-teste/subdir/",
	},
	"files download": {
		"qumulo-cli files download s3://s3-teste/sonda.txt ./sonda.txt",
		"qumulo-cli files download s3://s3-teste/sonda.txt . --force",
	},
	"s3 ls": {
		"qumulo-cli s3 ls",
		"qumulo-cli s3 ls s3://s3-teste/prefixo/",
	},
	"s3 upload": {
		"qumulo-cli s3 upload ./sonda.txt s3://s3-teste/sonda.txt",
		"qumulo-cli s3 upload ./sonda.txt s3://s3-teste/sonda.txt --force",
	},
	"s3 download": {
		"qumulo-cli s3 download s3://s3-teste/sonda.txt ./sonda.txt",
	},
	"s3 rm": {
		"qumulo-cli s3 rm s3://s3-teste/sonda.txt",
		"qumulo-cli s3 rm --yes s3://s3-teste/sonda.txt",
	},
	"admin cluster":     {"qumulo-cli admin cluster"},
	"admin buckets":     {"qumulo-cli admin buckets"},
	"admin smb-shares":  {"qumulo-cli admin smb-shares"},
	"admin nfs-exports": {"qumulo-cli admin nfs-exports"},
	"admin snapshots":   {"qumulo-cli admin snapshots"},
	"admin user create": {
		"qumulo-cli admin user create --name ana",
		"qumulo-cli admin user create --name ana --group Users",
	},
	"admin bucket create": {
		"qumulo-cli admin bucket create --name s3-teste --path /S3Bucket/s3-teste",
		"qumulo-cli admin bucket create --name s3-teste --path /S3Bucket/s3-teste --create-path",
	},
	"admin access-key create": {"qumulo-cli admin access-key create --user local:ana"},
	"admin bucket-access grant": {
		"qumulo-cli admin bucket-access grant --user local:ana --bucket s3-teste --permissions rw",
		"qumulo-cli admin bucket-access grant --user local:ana --bucket s3-teste --role read",
	},
	"admin bucket-access acl": {
		"qumulo-cli admin bucket-access acl --user local:ana --bucket s3-teste --role read-write",
		"qumulo-cli admin bucket-access acl --user local:ana --bucket s3-teste --role read-write --apply --inherit descendants",
	},
}

// manCatalog lists every command and group, derived from the help tables.
func manCatalog() []manEntry {
	var catalog []manEntry
	for _, entry := range rootCommands {
		catalog = append(catalog, manEntry{entry.name, entry.summary, true})
		if entry.name == "configure" {
			for _, sub := range []string{"list", "s3"} {
				catalog = append(catalog, manEntry{"configure " + sub, lookupHelp("configure " + sub).summary, true})
			}
		}
	}
	var addGroup func(name, summary string)
	addGroup = func(name, summary string) {
		catalog = append(catalog, manEntry{name, summary, false})
		group := findCommandGroup(name)
		if group == nil {
			return
		}
		for _, entry := range group.commands {
			path := name + " " + entry.name
			if findCommandGroup(path) != nil {
				addGroup(path, entry.summary)
			} else {
				catalog = append(catalog, manEntry{path, entry.summary, true})
			}
		}
	}
	for _, group := range commandGroups {
		addGroup(group.name, group.summary)
	}
	return catalog
}

func runMan(args []string, out io.Writer) error {
	if len(args) == 1 && helpRequested(args[0]) {
		_, err := fmt.Fprintln(out, manUsageText)
		return err
	}
	catalog := manCatalog()
	if len(args) == 0 {
		return printManIndex(out, catalog)
	}
	path := strings.Join(args, " ")
	index := slices.IndexFunc(catalog, func(entry manEntry) bool { return entry.path == path })
	if index == -1 {
		return fmt.Errorf("sem manual para %q. Use qumulo-cli man para ver a lista de comandos", path)
	}
	return printManPage(out, catalog, catalog[index])
}

func printManIndex(out io.Writer, catalog []manEntry) error {
	fmt.Fprintln(out, "Manual do qumulo-cli\n\nComandos:")
	width := 0
	for _, entry := range catalog {
		width = max(width, len(entry.path))
	}
	for _, entry := range catalog {
		fmt.Fprintf(out, "  %-*s  %s\n", width, entry.path, entry.summary)
	}
	_, err := fmt.Fprintln(out, "\nUse qumulo-cli man <comando> [subcomando] para ver a sintaxe, as opções e os exemplos.")
	return err
}

func printManPage(out io.Writer, catalog []manEntry, entry manEntry) error {
	fmt.Fprintf(out, "%s - %s\n", entry.path, entry.summary)
	if entry.leaf {
		command, invocation, _ := resolveCommand(strings.Fields(entry.path))
		usage := invocation
		var flagUsages string
		switch entry.path {
		case "completion":
			usage = "completion <bash|zsh|fish|powershell>"
		case "man":
			usage = "man [comando [subcomando]]"
		default:
			flags, _, u, err := commandFlags(command, invocation)
			if err != nil {
				return err
			}
			usage, flagUsages = u, flags.FlagUsages()
		}
		fmt.Fprintf(out, "\nUso:\n  qumulo-cli %s\n", usage)
		if detail := lookupHelp(command).detail; detail != "" {
			fmt.Fprintf(out, "\nDescrição:\n%s\n", indentLines(detail))
		}
		if flagUsages != "" {
			fmt.Fprintf(out, "\nOpções:\n%s", flagUsages)
		}
	}
	var children []manEntry
	for _, other := range catalog {
		if strings.HasPrefix(other.path, entry.path+" ") {
			children = append(children, other)
		}
	}
	if len(children) > 0 {
		fmt.Fprintln(out, "\nSubcomandos:")
		for _, child := range children {
			fmt.Fprintf(out, "  %-28s %s\n", child.path, child.summary)
		}
	}
	examples := slices.Clone(manExamples[entry.path])
	if !entry.leaf {
		for _, child := range children {
			examples = append(examples, manExamples[child.path]...)
		}
	}
	if len(examples) > 0 {
		fmt.Fprintln(out, "\nExemplos:")
		for _, example := range examples {
			fmt.Fprintf(out, "  %s\n", example)
		}
	}
	_, err := fmt.Fprintln(out)
	return err
}

func indentLines(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = "  " + line
		}
	}
	return strings.Join(lines, "\n")
}
