package cli

import (
	"fmt"

	"github.com/spf13/pflag"
)

type commandOptions struct {
	force, recursive, anonymous, showHeaders, passwordStdin bool
	yes                                                     bool
	dataFile, contentType, ifMatch                          string
	configOptions                                           map[string]*string
	admin                                                   s3AdminOptions
	minimum, maximum                                        int
}

func commandFlags(command, invocation string) (*pflag.FlagSet, *commandOptions, string, error) {
	flags := pflag.NewFlagSet(command, pflag.ContinueOnError)
	opts := &commandOptions{}
	usage := invocation
	switch command {
	case "configure":
		usage = "configure [list | s3 | opções]"
		flags.BoolVar(&opts.passwordStdin, "password-stdin", false, "Guardar no perfil a palavra-passe lida de stdin")
		opts.configOptions = map[string]*string{
			hostKey: flags.String("host", "", "Hostname ou endereço IP"),
			portKey: flags.String("port", "", "Porta HTTPS"),
			userKey: flags.String("user", "", "Utilizador Qumulo"),
			rootKey: flags.String("root", "", "Raiz de ficheiros mapeada por s3://"),
			caKey:   flags.String("ca-file", "", "Certificado PEM da CA privada"),
		}
	case "configure list", "configure s3", "logout", "login", "update":
	case "admin user create", "admin bucket create", "admin access-key create", "admin bucket-access grant", "admin bucket-access acl":
		usage = opts.admin.registerFlags(command, flags)
	case "files ls":
		flags.BoolVarP(&opts.recursive, "recursive", "r", false, "Listar subdiretórios")
		opts.maximum, usage = 1, invocation+" [s3://bucket/diretório]"
	case "files upload", "files download":
		flags.BoolVarP(&opts.force, "force", "f", false, "Substituir um ficheiro existente")
		opts.minimum, opts.maximum, usage = 2, 2, invocation+" ORIGEM DESTINO"
		if command == "files upload" {
			usage = invocation + " FICHEIRO_LOCAL s3://BUCKET[/DESTINO]"
		}
	case "s3 ls":
		opts.maximum, usage = 1, invocation+" [s3://BUCKET[/PREFIXO]]"
	case "s3 rm":
		flags.BoolVarP(&opts.yes, "yes", "y", false, "Confirmar a remoção sem abrir o prompt")
		opts.minimum, opts.maximum, usage = 1, 1, invocation+" [--yes] s3://BUCKET/CHAVE"
	case "s3 upload":
		flags.BoolVarP(&opts.force, "force", "f", false, "Substituir um objeto já existente")
		opts.minimum, opts.maximum, usage = 2, 2, invocation+" FICHEIRO_LOCAL s3://BUCKET/CHAVE"
	case "s3 download":
		flags.BoolVarP(&opts.force, "force", "f", false, "Substituir um ficheiro local existente")
		opts.minimum, opts.maximum, usage = 2, 2, invocation+" s3://BUCKET/CHAVE DESTINO_LOCAL"
	case "api":
		flags.StringVar(&opts.dataFile, "data-file", "", "Corpo do pedido. Use - para ler de stdin")
		flags.StringVar(&opts.contentType, "content-type", "application/json", "Tipo do corpo do pedido")
		flags.StringVar(&opts.ifMatch, "if-match", "", "ETag para atualização condicional")
		flags.BoolVar(&opts.showHeaders, "show-headers", false, "Escrever cabeçalhos da resposta em stderr")
		flags.BoolVar(&opts.anonymous, "anonymous", false, "Consultar endpoint público sem autenticação")
		opts.minimum, opts.maximum, usage = 2, 2, invocation+" MÉTODO /vN/recurso"
	default:
		if _, ok := queries[command]; !ok {
			return nil, nil, "", fmt.Errorf("comando desconhecido %q. Use --help", command)
		}
	}
	return flags, opts, usage, nil
}
