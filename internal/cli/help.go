package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

type commandHelp struct {
	name    string
	summary string
	detail  string
}

type commandGroup struct {
	name     string
	summary  string
	commands []commandHelp
}

const transferRemotePathHelp = `Caminhos remotos usam s3://bucket/ficheiro. Com a configuração padrão,
s3://s3-teste/sonda.txt aponta para /S3Bucket/s3-teste/sonda.txt.
A raiz /S3Bucket já vem de $QQ_ROOT. Comece o endereço pelo nome do bucket.
`

var commandGroups = []commandGroup{
	{"auth", "Gerir a autenticação", []commandHelp{
		{"login", "Validar a autenticação", "Autentica no cluster com as credenciais configuradas. Se for preciso, solicita a palavra-passe no terminal."},
		{"logout", "Remover a palavra-passe do perfil", "Remove a palavra-passe guardada no perfil local."},
	}},
	{"files", "Listar e transferir ficheiros pela API", []commandHelp{
		{"ls", "Listar diretórios ou ficheiros pela API", "Usa a API de ficheiros do Qumulo. Sem caminho, lista os diretórios na raiz configurada. Com um caminho s3://, lista o conteúdo do diretório remoto."},
		{"cp", "Copiar um ficheiro pela API", `Copia um ficheiro por vez. Pelo menos um dos caminhos deve ser remoto.
Entre dois caminhos remotos, a cópia usa espaço temporário local.

` + transferRemotePathHelp + `
Para manter o nome num destino remoto, termine o endereço com /.
O diretório remoto de destino deve existir.

Exemplos
  qumulo-cli files cp ./sonda.txt s3://s3-teste/subdir/
  qumulo-cli files cp s3://s3-teste/subdir/sonda.txt ./sonda.txt
  qumulo-cli files cp s3://s3-teste/sonda.txt s3://arquivo/copia.txt

` + interruptedRemoteTransfer},
		{"upload", "Enviar um ficheiro local pela API", `Envia um ficheiro por vez.

` + transferRemotePathHelp + `
Para escolher outro nome, escreva o nome no fim do endereço.
Para manter o nome local, termine o endereço com /.
O diretório remoto de destino deve existir.

Exemplos
  qumulo-cli files upload ./sonda.txt s3://s3-teste/pes24-sonda.txt
  qumulo-cli files upload ./sonda.txt s3://s3-teste/subdir/

` + interruptedRemoteTransfer},
		{"download", "Descarregar um ficheiro pela API", "A origem deve ser um ficheiro remoto em s3://. Pode indicar um ficheiro ou um diretório local existente como destino."},
	}},
	{"s3", "Listar e transferir objetos pelo protocolo S3", []commandHelp{
		{"ls", "Listar buckets ou ficheiros pelo protocolo S3", "Sem endereço, lista os buckets visíveis para a chave S3. Com s3://BUCKET, lista os objetos do bucket. Pode indicar um prefixo para filtrar as chaves."},
		{"upload", "Enviar um ficheiro pelo protocolo S3", "Envia um ficheiro para a chave indicada. Use --force para substituir um objeto existente."},
		{"download", "Descarregar um objeto pelo protocolo S3", "Descarrega um objeto para um ficheiro ou diretório local."},
		{"rm", "Remover um objeto pelo protocolo S3", "Remove uma chave exata pelo protocolo S3. Para um diretório vazio, mantenha a barra final. Pede confirmação no terminal. Em automação, use --yes. Num bucket versionado, a operação pode criar um marcador de exclusão."},
	}},
	{"admin", "Listar recursos do cluster e gerir acessos S3", []commandHelp{
		{"cluster", "Listar a configuração do cluster", "Devolve a configuração do cluster em JSON."},
		{"buckets", "Listar buckets S3 registados", "Devolve os buckets registados na API de gestão S3 em JSON formatado."},
		{"smb-shares", "Listar partilhas SMB", "Devolve as partilhas SMB configuradas no cluster em JSON formatado."},
		{"nfs-exports", "Listar exportações NFS", "Devolve as exportações NFS configuradas no cluster em JSON formatado."},
		{"snapshots", "Listar snapshots", "Devolve snapshots em JSON formatado. Para continuar uma resposta paginada, use a indicação paging.next com api GET."},
		{"user", "Gerir utilizadores locais", ""},
		{"bucket", "Gerir buckets S3", ""},
		{"access-key", "Gerir chaves de acesso S3", ""},
		{"bucket-access", "Gerir acesso a buckets S3", ""},
	}},
}

const bucketPermissionsHelp = `Use r para listar e ler, w para enviar e d para remover. Escolha r, w, d,
rw, rd, wd ou rwd, em qualquer ordem e sem repetir letras.
O papel --role read-write concede leitura, escrita e remoção de objetos.
Use --permissions rw para conceder leitura e escrita sem conceder remoção.`

var adminCommandGroups = []commandGroup{
	{"admin user", "Gerir utilizadores locais", []commandHelp{
		{"create", "Criar uma conta local", "Verifica se o nome já existe e cria a conta com uma palavra-passe aleatória que a CLI não guarda nem apresenta. Use admin access-key create para emitir a chave S3."},
	}},
	{"admin bucket", "Gerir buckets S3", []commandHelp{
		{"create", "Criar um bucket privado", "Verifica se o nome já existe. Use --create-path para criar o diretório do bucket se necessário."},
	}},
	{"admin access-key", "Gerir chaves de acesso S3", []commandHelp{
		{"create", "Criar uma chave S3 para um utilizador", "Emite o ID e o segredo em JSON na saída padrão. Guarde o segredo num destino privado. O Core só o devolve na criação."},
	}},
	{"admin bucket-access", "Gerir acesso a buckets S3", []commandHelp{
		{"grant", "Conceder acesso na política do bucket", "Acrescenta permissões à política explícita do bucket.\n\n" + bucketPermissionsHelp + `

O papel --role read-write acrescenta ainda as ações multipart
s3:AbortMultipartUpload, s3:ListBucketMultipartUploads e s3:ListMultipartUploadParts.

A operação usa If-Match quando suportado. Sem ETag, --exclusive-policy-edit
permite gravar apenas quando o operador controla todas as alterações à política.
A ACL do diretório também se aplica.`},
		{"acl", "Diagnosticar ou aplicar uma ACE no diretório do bucket", "Mostra os direitos em falta na raiz registada do bucket.\n\n" + bucketPermissionsHelp + `

Use --apply com --inherit para autorizar uma alteração de ACL.`},
	}},
}

var rootCommands = []commandHelp{
	{"configure", "Configurar ou consultar a ligação", "Usa a ligação existente ou abre o formulário se não encontrar um servidor. Lê QQ_SERVER, QQ_USER, QQ_PORT e QQ_CA do ambiente. Para autenticar sem terminal, injete QQ_PASSWORD ou QQ_TOKEN. QQ_PASSWORD é usado diretamente e não é guardado no perfil. No formulário em terminal, pode optar por guardar a palavra-passe com entrada oculta. Use --password-stdin para guardar a palavra-passe num perfil novo ou existente. Indique --host e --user se ainda faltarem no perfil.\n\nSubcomandos:\n  list  Mostrar a configuração efetiva com credenciais mascaradas.\n  s3    Configurar o endpoint e a identidade S3."},
	{"api", "Chamar a API REST", "Envia um pedido HTTP a um endpoint versionado no cluster configurado. A resposta é escrita em stdout."},
	{"completion", "Gerar o script de autocomplete da shell", ""},
	{"man", "Mostrar o manual completo com exemplos", "Mostra o manual completo, com exemplos de todos os comandos. Usa less ou more num terminal."},
	{"update", "Procurar e instalar uma atualização da CLI", "Compara a versão instalada com a última release estável no GitHub e pede confirmação antes de substituir o executável em uso."},
}

func findCommandGroup(name string) *commandGroup {
	for _, group := range slices.Concat(commandGroups, adminCommandGroups) {
		if group.name == name {
			return &group
		}
	}
	return nil
}

func resolveCommand(args []string) (command, invocation string, remaining []string) {
	command, invocation, remaining = args[0], args[0], args[1:]
	if command == "configure" && len(remaining) > 0 && (remaining[0] == "list" || remaining[0] == "s3") {
		subcommand := "configure " + remaining[0]
		return subcommand, subcommand, remaining[1:]
	}
	for len(remaining) > 0 {
		group := findCommandGroup(invocation)
		if group == nil {
			break
		}
		index := slices.IndexFunc(group.commands, func(entry commandHelp) bool {
			return entry.name == remaining[0]
		})
		if index == -1 {
			break
		}
		command = group.commands[index].name
		invocation += " " + command
		if strings.Contains(group.name, " ") || group.name == "s3" {
			command = invocation
		}
		remaining = remaining[1:]
	}
	return command, invocation, remaining
}

func lookupHelp(command string) commandHelp {
	if command == "configure s3" {
		return commandHelp{command, "Configurar o acesso S3", "Guarda o endpoint HTTPS, a região e o ID da chave. A CLI usa as CAs do sistema operativo. A chave secreta vem de QQ_S3_SECRET_ACCESS_KEY ou do terminal."}
	}
	if command == "configure list" {
		return commandHelp{command, "Mostrar a configuração efetiva", "Mostra os valores efetivos e respetivas origens. As credenciais definidas aparecem como ***."}
	}
	for _, entry := range rootCommands {
		if entry.name == command {
			return entry
		}
	}
	for _, group := range commandGroups {
		for _, entry := range group.commands {
			if (group.name != "s3" && entry.name == command) || group.name+" "+entry.name == command {
				return entry
			}
		}
	}
	for _, group := range adminCommandGroups {
		for _, entry := range group.commands {
			if group.name+" "+entry.name == command {
				return entry
			}
		}
	}
	return commandHelp{}
}

func printRootHelp(out io.Writer) error {
	fmt.Fprintln(out, `Qumulo CLI (qumulo-cli) é uma ferramenta de linha de comandos para
trabalhar com clusters Qumulo Core por HTTPS.

Permite listar e transferir ficheiros, gerir chaves e acessos S3, consultar
partilhas SMB, exportações NFS e snapshots e fazer pedidos diretos à API REST.

O README.md reúne exemplos de uso e instruções de configuração.

Uso:
  qumulo-cli <comando> [argumentos] [opções]`)
	fmt.Fprintln(out, "\nComandos:")
	for _, entry := range rootCommands {
		fmt.Fprintf(out, "  %-12s %s\n", entry.name, entry.summary)
	}
	for _, group := range commandGroups {
		fmt.Fprintf(out, "  %-12s %s\n", group.name, group.summary)
	}
	fmt.Fprintln(out, "\nOpções gerais:")
	fmt.Fprintln(out, "  -h, --help   Mostrar esta ajuda")
	fmt.Fprintln(out, "  --version    Mostrar a versão")
	_, err := fmt.Fprintln(out, "\nPara detalhes de um comando, use qumulo-cli <comando> --help.\nPara exemplos de todos os comandos, use qumulo-cli man.")
	return err
}

func (group commandGroup) printHelp(out io.Writer) error {
	fmt.Fprintf(out, "%s\n\nUso: qumulo-cli %s <subcomando>\n", group.summary, group.name)
	width := 0
	for _, entry := range group.commands {
		width = max(width, len(entry.name))
	}
	if group.name == "admin" {
		for _, section := range []struct {
			title      string
			management bool
		}{{"Listar recursos", false}, {"Gerir recursos e acessos", true}} {
			fmt.Fprintf(out, "\n%s\n", section.title)
			for _, entry := range group.commands {
				if isGroup := findCommandGroup(group.name+" "+entry.name) != nil; isGroup == section.management {
					fmt.Fprintf(out, "  %-*s  %s\n", width, entry.name, entry.summary)
				}
			}
		}
	} else {
		fmt.Fprintln(out, "\nSubcomandos:")
		for _, entry := range group.commands {
			fmt.Fprintf(out, "  %-*s  %s\n", width, entry.name, entry.summary)
		}
	}
	_, err := fmt.Fprintf(out, "\nUse %s <subcomando> --help ou -h para ver os detalhes.\n", group.name)
	return err
}

func helpRequested(arg string) bool {
	return arg == "--help" || arg == "-h" || arg == "help"
}
