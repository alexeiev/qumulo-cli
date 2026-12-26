package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/term"
)

const manSeparator = "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"

// manual lists every command with examples. Lines that start with
// "  qumulo-cli " are validated by tests against the real command parser.
const manual = `
╔══════════════════════════════════════════════════════════════════════════════╗
║                     qumulo-cli - Manual de Uso                               ║
╚══════════════════════════════════════════════════════════════════════════════╝

DESCRIÇÃO
  O qumulo-cli é uma ferramenta de linha de comandos para trabalhar com
  clusters Qumulo Core por HTTPS: ficheiros, objetos S3, acessos e API REST.

CONFIGURAÇÃO
  O perfil fica no ficheiro de configuração do utilizador. Defina QQ_SERVER,
  QQ_USER, QQ_PORT e QQ_CA no ambiente, ou use qumulo-cli configure.
  Para autenticar sem terminal, injete QQ_PASSWORD ou QQ_TOKEN.
  Caminhos remotos usam s3://bucket/ficheiro. Com a raiz padrão,
  s3://s3-teste/sonda.txt aponta para /S3Bucket/s3-teste/sonda.txt.

` + manSeparator + `

CONFIGURAR A LIGAÇÃO
  qumulo-cli configure                     Usa a ligação existente ou abre o formulário
  qumulo-cli configure --host qumulo.exemplo.local --user admin
                                           Define servidor e utilizador
  qumulo-cli configure --host qumulo.exemplo.local --user admin --password-stdin
                                           Guarda a palavra-passe lida de stdin
  qumulo-cli configure list                Mostra a configuração efetiva (credenciais mascaradas)
  qumulo-cli configure s3                  Configura o endpoint e a identidade S3

` + manSeparator + `

AUTENTICAÇÃO
  qumulo-cli auth                          Lista os comandos de autenticação
  qumulo-cli auth login                    Valida a autenticação
  qumulo-cli auth logout                   Remove a palavra-passe do perfil

` + manSeparator + `

FICHEIROS PELA API (files)
  qumulo-cli files                         Lista os comandos de ficheiros pela API
  qumulo-cli files ls                      Lista os diretórios na raiz configurada
  qumulo-cli files ls s3://s3-teste/subdir --recursive
                                           Lista um diretório e os subdiretórios
  qumulo-cli files cp ./sonda.txt s3://s3-teste/subdir/
                                           Copia para o cluster mantendo o nome
  qumulo-cli files cp s3://s3-teste/sonda.txt s3://arquivo/copia.txt --force
                                           Copia entre dois caminhos remotos
  qumulo-cli files upload ./sonda.txt s3://s3-teste/sonda.txt
                                           Envia com outro nome
  qumulo-cli files upload ./sonda.txt s3://s3-teste/subdir/
                                           Envia mantendo o nome local
  qumulo-cli files download s3://s3-teste/sonda.txt ./sonda.txt
                                           Descarrega para um ficheiro local
  qumulo-cli files download s3://s3-teste/sonda.txt . --force
                                           Descarrega para o diretório atual

  Uma transferência interrompida para o cluster pode deixar o ficheiro
  remoto vazio ou parcial.

` + manSeparator + `

OBJETOS PELO PROTOCOLO S3 (s3)
  qumulo-cli s3                            Lista os comandos do protocolo S3
  qumulo-cli s3 ls                         Lista os buckets visíveis
  qumulo-cli s3 ls s3://s3-teste/prefixo/  Lista objetos com um prefixo
  qumulo-cli s3 upload ./sonda.txt s3://s3-teste/sonda.txt
                                           Envia um ficheiro
  qumulo-cli s3 upload ./sonda.txt s3://s3-teste/sonda.txt --force
                                           Substitui um objeto existente
  qumulo-cli s3 download s3://s3-teste/sonda.txt ./sonda.txt
                                           Descarrega um objeto
  qumulo-cli s3 rm s3://s3-teste/sonda.txt
                                           Remove um objeto, com confirmação
  qumulo-cli s3 rm --yes s3://s3-teste/sonda.txt
                                           Remove sem prompt (automação)

` + manSeparator + `

ADMINISTRAÇÃO (listagens em JSON)
  qumulo-cli admin                         Lista os comandos de administração
  qumulo-cli admin cluster                 Configuração do cluster
  qumulo-cli admin buckets                 Buckets S3 registados
  qumulo-cli admin smb-shares              Partilhas SMB
  qumulo-cli admin nfs-exports             Exportações NFS
  qumulo-cli admin snapshots               Snapshots

ADMINISTRAÇÃO (gestão de acessos S3)
  qumulo-cli admin user                    Lista os comandos de utilizadores
  qumulo-cli admin bucket                  Lista os comandos de gestão de buckets
  qumulo-cli admin access-key              Lista os comandos de chaves de acesso
  qumulo-cli admin bucket-access           Lista os comandos de acesso a buckets
  qumulo-cli admin user create --name ana
                                           Cria uma conta local
  qumulo-cli admin user create --name ana --group Users
                                           Cria a conta num grupo
  qumulo-cli admin bucket create --name s3-teste --path /S3Bucket/s3-teste
                                           Cria um bucket privado
  qumulo-cli admin bucket create --name s3-teste --path /S3Bucket/s3-teste --create-path
                                           Cria também o diretório
  qumulo-cli admin access-key create --user local:ana
                                           Emite a chave S3 (segredo só aparece uma vez)
  qumulo-cli admin bucket-access grant --user local:ana --bucket s3-teste --permissions rw
                                           Concede leitura e escrita
  qumulo-cli admin bucket-access grant --user local:ana --bucket s3-teste --role read
                                           Concede leitura
  qumulo-cli admin bucket-access acl --user local:ana --bucket s3-teste --permissions rw
                                           Diagnostica a ACL para leitura e escrita
  qumulo-cli admin bucket-access acl --user local:ana --bucket s3-teste --permissions rw --apply --inherit descendants
                                           Aplica leitura e escrita ao diretório e aos descendentes

  Permissões: r lista e lê, w envia, d remove. Combine r, w e d sem repetir.

` + manSeparator + `

API REST
  qumulo-cli api GET /v1/cluster/settings  Consulta um endpoint
  qumulo-cli api GET /v1/version --anonymous
                                           Endpoint público, sem autenticação
  qumulo-cli api POST /v1/exemplo/recurso --data-file corpo.json
                                           Envia um corpo JSON

` + manSeparator + `

ATUALIZAÇÃO
  qumulo-cli update                        Consulta a última release estável e pede confirmação

` + manSeparator + `

AUTOCOMPLETE E MANUAL
  qumulo-cli completion bash               Escreve o script para bash
  qumulo-cli completion zsh                Escreve o script para zsh
  qumulo-cli completion fish               Escreve o script para fish
  qumulo-cli completion powershell         Escreve o script para PowerShell
  qumulo-cli man                           Exibe este manual
  qumulo-cli <comando> --help              Ajuda detalhada de um comando
`

func runMan(args []string, out io.Writer) error {
	if len(args) == 1 && helpRequested(args[0]) {
		_, err := fmt.Fprintln(out, "Exibe o manual completo ou a ajuda e os exemplos de um comando.\n\nUso: qumulo-cli man [comando [subcomando]]")
		return err
	}
	if len(args) != 0 {
		return printCommandManual(args, out)
	}
	if file, ok := out.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		if started, err := showWithPager(manual, file); started {
			return err
		}
	}
	_, err := io.WriteString(out, manual)
	return err
}

func printCommandManual(args []string, out io.Writer) error {
	path := strings.Join(args, " ")
	group := findCommandGroup(path) != nil
	var examples []string
	for line := range strings.SplitSeq(manual, "\n") {
		example, ok := strings.CutPrefix(line, "  qumulo-cli ")
		if !ok {
			continue
		}
		example, _, _ = strings.Cut(example, "  ")
		words := strings.Fields(example)
		if len(words) == 0 || words[0] == "<comando>" {
			continue
		}
		_, invocation, _ := resolveCommand(words)
		if invocation == path || group && strings.HasPrefix(invocation, path+" ") {
			examples = append(examples, "  qumulo-cli "+example)
		}
	}
	if len(examples) == 0 {
		return fmt.Errorf("comando desconhecido no manual: %q", path)
	}
	help := append(append([]string(nil), args...), "--help")
	if err := Run(context.Background(), help, nil, out, io.Discard); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, "\nExemplos\n"+strings.Join(examples, "\n"))
	return err
}

// showWithPager tries the next pager only if the previous one could not start.
func showWithPager(content string, out *os.File) (bool, error) {
	for _, pager := range [][]string{{"less", "-R"}, {"more"}} {
		path, err := exec.LookPath(pager[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(path, pager[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(content), out, os.Stderr
		if err := cmd.Start(); err != nil {
			continue
		}
		if err := cmd.Wait(); err != nil {
			return true, fmt.Errorf("o paginador %s falhou: %w. Para ler diretamente, use qumulo-cli man | cat", pager[0], err)
		}
		return true, nil
	}
	return false, nil
}
