# Qumulo CLI

CLI em Go para gerir ficheiros e consultar um cluster Qumulo Core por HTTPS.
Inclui os comandos do script Python e acesso direto à API REST para administrar
recursos adicionais.

## Instalar a partir de uma release

Num terminal Bash ou Zsh, instale a última release estável em `/usr/local/bin`.
O instalador requer Bash 3.2 ou posterior, curl, tar e `sha256sum` ou `shasum`.

```sh
set -o pipefail
curl -fsSL https://github.com/alexeiev/qumulo-cli/releases/latest/download/install.sh | bash
qumulo-cli --version
```

Se o diretório padrão exigir permissões de administrador, o instalador usa
`sudo` apenas para escrever nesse diretório. Use `--dir "$HOME/.local/bin"`
para instalar no seu perfil com as permissões habituais.

Para fixar uma versão e escolher o diretório de instalação, substitua
`vX.Y.Z` por uma tag publicada e use um diretório onde tenha permissão de escrita.

```sh
curl -fsSL https://github.com/alexeiev/qumulo-cli/releases/download/vX.Y.Z/install.sh \
  | bash -s -- --version vX.Y.Z --dir "$HOME/bin"
```

O instalador seleciona AMD64 ou ARM64 em Linux (kernel 3.2 ou posterior) e
macOS (13 ou posterior). Num Mac Apple Silicon, seleciona ARM64 mesmo num
terminal sob Rosetta. Antes de substituir um executável existente, valida
o SHA-256 do arquivo e executa `--version` no binário descarregado para
confirmar que corre no sistema e corresponde à tag. Os requisitos de sistema
seguem o Go 1.27.
[Go em Linux](https://go.dev/wiki/Linux) · [Go 1.27 em macOS](https://go.dev/doc/go1.27#darwin)

## CI e contrato de distribuição

A CI corre em pull requests, pushes para ramos e pushes de tags `v*.*.*`.
Executa `go test -race -count=1 ./...` e `go vet ./...`, gera os assets
e testa a instalação em Linux e macOS, cada um em AMD64 e ARM64. Os
testes usam HTTPS local e dispensam credenciais de cluster.

Para publicar, substitua `vX.Y.Z` pela versão a publicar e `COMMIT` pela
referência de um commit integrado no ramo padrão.

```sh
git tag -a vX.Y.Z -m "Qumulo CLI vX.Y.Z" COMMIT
git push origin refs/tags/vX.Y.Z
```

O job de publicação usa os mesmos assets testados, gera as notas no
GitHub e só publica depois de carregar todos os ficheiros. Se uma falha
no carregamento deixar um rascunho, elimine esse rascunho antes de repetir
o job de publicação. O instalador predefinido aponta para `alexeiev/qumulo-cli`, que
precisa de estar disponível publicamente para a instalação por curl.

| Asset | Conteúdo |
| --- | --- |
| `qumulo-cli-vX.Y.Z-linux-amd64.tar.gz` | Linux AMD64 |
| `qumulo-cli-vX.Y.Z-linux-arm64.tar.gz` | Linux ARM64 |
| `qumulo-cli-vX.Y.Z-darwin-amd64.tar.gz` | macOS Intel |
| `qumulo-cli-vX.Y.Z-darwin-arm64.tar.gz` | macOS Apple Silicon |
| `checksums.txt` | SHA-256 dos quatro arquivos e de `install.sh`. Uma linha por ficheiro, com 64 dígitos hexadecimais minúsculos, dois espaços e o nome do asset. |
| `install.sh` | Instalador Bash desta release |

Cada `.tar.gz` contém um único executável `qumulo-cli` na raiz.
`qumulo-cli --version` devolve `X.Y.Z`, sem o prefixo `v`. A versão estável
é anunciada em `/releases/latest` e em `GET /repos/alexeiev/qumulo-cli/releases/latest`
na API do GitHub, no campo `tag_name`. Uma vez escolhida a tag, o manifesto
e o arquivo são ambos obtidos de `/releases/download/vX.Y.Z/`.
[Links de release do GitHub](https://docs.github.com/en/repositories/releasing-projects-on-github/linking-to-releases)

Para simular uma release localmente, use um diretório de saída novo.
O teste requer Python 3.10+ e OpenSSL, além das dependências do instalador.

```sh
bash scripts/build-release.sh v9.8.7 dist-simulada
python3 scripts/test-install.py v9.8.7 dist-simulada
```

<!-- dockerhub:start -->
## Qumulo CLI em container

A imagem usa Red Hat UBI 9 Minimal e executa `qumulo-cli` como entrypoint.
Está disponível para Linux AMD64 e ARM64 com a mesma tag da
[release no GitHub](https://github.com/alexeiev/qumulo-cli/releases).
Nos exemplos, use a tag que pretende executar e o nome do repositório no Docker Hub.

### Aceder ao S3 do Qumulo

| Variável | Valor |
| --- | --- |
| `QQ_S3_ENDPOINT` | Endpoint HTTPS do S3, por exemplo `https://qumulo.example.org:9000`. |
| `QQ_S3_ACCESS_KEY_ID` | ID da chave S3 do Qumulo. |
| `QQ_S3_SECRET_ACCESS_KEY` | Segredo da chave S3 do Qumulo. Obrigatório em execução sem terminal. |
| `QQ_S3_REGION` | Região da assinatura S3. Opcional, com padrão `local`. |

Forneça estas variáveis num ficheiro local `qumulo-s3.env` protegido, com uma
entrada `NOME=valor` por linha. Use uma identidade com autorização para ler
o objeto no Qumulo. A listagem também exige autorização para listar o bucket.

```sh
docker run --rm --env-file qumulo-s3.env \
  docker.io/namespace/qumulo-cli:vX.Y.Z s3 ls s3://meu-bucket/relatorios/
```

Para confiar numa CA privada, monte um bundle PEM de CAs confiáveis e aponte
`SSL_CERT_FILE` para o caminho do ficheiro dentro do container.

### Download num Job do OpenShift

Crie o Secret no mesmo projeto do Job. O exemplo grava o ficheiro num PVC
existente chamado `qumulo-downloads`. O volume deve permitir escrita ao UID
atribuído pelo OpenShift.

```sh
oc create secret generic qumulo-s3 --from-env-file=qumulo-s3.env
```

```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: qumulo-download
spec:
  backoffLimit: 0
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: qumulo-cli
          image: docker.io/namespace/qumulo-cli:vX.Y.Z
          args: ["s3", "download", "s3://meu-bucket/relatorios/relatorio.pdf", "/dados/relatorio.pdf"]
          envFrom:
            - secretRef:
                name: qumulo-s3
          securityContext:
            allowPrivilegeEscalation: false
            capabilities:
              drop: ["ALL"]
            runAsNonRoot: true
            readOnlyRootFilesystem: true
            seccompProfile:
              type: RuntimeDefault
          volumeMounts:
            - name: dados
              mountPath: /dados
      volumes:
        - name: dados
          persistentVolumeClaim:
            claimName: qumulo-downloads
```

Guarde o manifesto como `qumulo-job.yaml` e execute:

```sh
oc apply -f qumulo-job.yaml
oc logs -f job/qumulo-download
```
<!-- dockerhub:end -->

### Configurar a publicação no Docker Hub

Crie o repositório de imagens no Docker Hub. Em **Settings → Secrets and variables
→ Actions** no GitHub, configure:

- A variável `DOCKERHUB_REPOSITORY` com o nome no formato `namespace/qumulo-cli`.
- O secret `DOCKERHUB_USERNAME` com a conta com acesso ao repositório de imagens.
- O secret `DOCKERHUB_TOKEN` com um token pessoal do Docker Hub com escopo
  **Read, Write, Delete**, exigido pela [ação que atualiza a descrição](https://github.com/peter-evans/dockerhub-description).
  Para repositórios de uma organização, a conta precisa de permissão de
  administração nesse repositório para atualizar a descrição.

Após a publicação de cada GitHub Release, o CI descarrega os assets da mesma tag,
verifica os checksums, publica a imagem com essa tag e sincroniza esta secção
do README com a página do Docker Hub. Se apenas a publicação no Docker Hub
falhar, repita o job que falhou usando **Re-run failed jobs**.

## Compilar e ligar ao cluster

Requer Go 1.27.5 ou posterior e Make. Na raiz do projeto:

```sh
make build
file bin/qumulo-cli-*
```

`make build` gera binários ARM64 e AMD64 para o sistema da máquina que
compila. Num Mac com Apple Silicon, execute `./bin/qumulo-cli-darwin-arm64`.
Num Mac Intel, use `./bin/qumulo-cli-darwin-amd64`.

Para gerar os binários para containers Linux a partir de qualquer sistema,
use `make build GOOS=linux`. O nome do ficheiro inclui o sistema operativo
e a arquitetura. Também pode compilar uma só arquitetura com
`make build-arm64` ou `make build-amd64`.

Nos exemplos abaixo, `qumulo-cli` é o executável da plataforma escolhida,
disponível no `PATH`.

```sh
qumulo-cli --help
qumulo-cli files --help
qumulo-cli files upload -h
qumulo-cli configure
qumulo-cli auth login
qumulo-cli files ls
```

Em containers, defina as variáveis no lançamento. A CLI usa o ambiente
diretamente. Se já encontrar um servidor configurado, `configure` reutiliza
a ligação e deixa o perfil local intacto.

```sh
export QQ_SERVER=qumulo.example.org QQ_USER=operador QQ_PORT=8000
export QQ_CA=/certs/ca.pem
qumulo-cli auth login
```

Em automação, injete `QQ_TOKEN` ou `QQ_PASSWORD` pelo gestor de segredos
antes de executar o comando. A CLI procura, por ordem, um token, uma
palavra-passe do ambiente (`QQ_PASSWORD`) e uma
palavra-passe guardada para a ligação. Valores de credenciais vazios são
ignorados. Se nenhuma fonte estiver disponível, a CLI só pede a
palavra-passe quando stdin é um terminal. A CLI valida sempre o certificado
HTTPS. Defina `QQ_CA` quando precisar de uma CA privada.

Num pod OpenShift, defina `QQ_SERVER`, `QQ_USER` e, se necessário,
`QQ_PORT` no ambiente do contentor. Para `QQ_PASSWORD`, use uma referência
ao Secret no campo `env` do contentor.

```yaml
- name: QQ_PASSWORD
  valueFrom:
    secretKeyRef:
      name: qumulo-credentials
      key: password
```

A CLI usa a palavra-passe a cada execução que precise de criar uma sessão,
tal como lê `QQ_S3_SECRET_ACCESS_KEY` para operações S3. Pode verificar a
ligação com `qumulo-cli auth login`, mesmo sem entrada de terminal.

O perfil guarda-se em `~/.config/qumulo-cli/config.json` com permissões
`0600` e o diretório padrão usa permissões `0700`. Em Unix, o perfil e o
diretório padrão devem pertencer ao utilizador que executa a CLI. Use
`QQ_CONFIG` para escolher outro ficheiro.

Sem servidor configurado no ambiente ou no perfil, `configure` abre o
formulário e guarda as respostas no perfil local. Num terminal, o formulário
pergunta se deseja guardar a palavra-passe e oculta a entrada quando escolhe
essa opção. Use `configure list` para consultar os valores efetivos e as suas
origens. Credenciais definidas aparecem como `***`.

Use `configure --password-stdin` para guardar a primeira linha de stdin
como palavra-passe. Para um perfil novo, indique o servidor e o utilizador
pelas opções do comando. Para atualizar apenas a palavra-passe de um perfil
existente, basta `--password-stdin`.

```sh
qumulo-cli configure --host qumulo.example.org --user operador --password-stdin < /run/secrets/qumulo_password
qumulo-cli configure --password-stdin < /run/secrets/qumulo_password
qumulo-cli auth login
```

As opções de `configure` alteram o perfil local. As credenciais injetadas
por ambiente valem apenas para o processo.

A palavra-passe guardada só é usada com o host, a porta e o utilizador do perfil.
Se `configure` alterar um desses valores sem receber uma nova palavra-passe,
remove a palavra-passe guardada.
Se o ambiente substituir um desses valores temporariamente, a CLI ignora a
palavra-passe do perfil durante a sessão. `qumulo-cli auth logout` remove a
palavra-passe guardada do perfil local.

| Variável | Finalidade | Padrão |
| --- | --- | --- |
| `QQ_SERVER` | Hostname ou IP do cluster | Configurável |
| `QQ_PORT` | Porta da API HTTPS | `8000` |
| `QQ_USER` | Utilizador para login com palavra-passe | Configurável |
| `QQ_ROOT` | Raiz para resolver caminhos `s3://` | `/S3Bucket` |
| `QQ_CA` | Caminho para o ficheiro PEM da CA adicional | CAs do sistema |
| `QQ_TOKEN` | Token Bearer existente | Opcional |
| `QQ_PASSWORD` | Palavra-passe para criar uma sessão | Solicitada no terminal |
| `QQ_CONFIG` | Caminho para o perfil local | `~/.config/qumulo-cli/config.json` |
| `QQ_TIMEOUT` | Tempo máximo de cada pedido, incluindo a transferência | `30m` |

As variáveis `QQ_*` têm precedência sobre as equivalentes legadas
`QUMULO_*`, seguidas pelo perfil. Atalhos como `qumulo-cli ls` continuam
disponíveis para scripts existentes.

## Manual com exemplos

`man` lista todos os comandos e mostra sintaxe, opções e exemplos válidos.
Um grupo, como `files` ou `admin`, mostra os exemplos de todos os subcomandos.

```sh
qumulo-cli man
qumulo-cli man files cp
qumulo-cli man admin bucket-access
```

## Autocomplete

Escolha `bash`, `zsh`, `fish` ou `powershell`. A CLI escreve o script
na saída padrão. Redirecione-o para o ficheiro que pretende guardar.

```sh
qumulo-cli completion bash > qumulo-cli-completion.bash
qumulo-cli completion --help
```

Depois de carregar o script na sua shell, experimente Tab após
`qumulo-cli files ls --r` ou `qumulo-cli s3 download --f`.
O autocomplete funciona sem credenciais ou ligação ao cluster.

O menu indica a descrição de cada comando ou opção. Em Bash, pressione
`Tab` duas vezes quando houver várias sugestões. Use um prefixo como
`qumulo-cli admin buc` para reduzir a lista ou comece por `-` para ver
opções. Após atualizar o binário, gere novamente o script da sua shell
para carregar as descrições.


## Ficheiros

```sh
qumulo-cli files ls
qumulo-cli files ls --recursive 's3://projetos/relatórios'
qumulo-cli files upload './relatório.pdf' 's3://projetos/relatórios/'
qumulo-cli files download 's3://projetos/relatórios/relatório.pdf' './downloads/relatório.pdf'
qumulo-cli files cp 's3://projetos/relatórios/relatório.pdf' 's3://arquivo/relatório.pdf'
```

`ls`, `upload`, `download` e `cp` mapeiam `s3://bucket/ficheiro` para
`$QQ_ROOT/bucket/ficheiro` pela API de ficheiros. `ls` sem argumentos
mostra os diretórios dessa raiz. `admin buckets` consulta o cadastro real de
buckets S3, que pode apontar para diretórios fora da raiz.

Cada chamada de `upload` ou `cp` transfere um ficheiro. Para manter o nome
quando o destino é remoto, termine o endereço com `/`. O diretório remoto
de destino deve existir. Use `qumulo-cli files upload --help` ou
`qumulo-cli files cp --help` para ver exemplos.

As listagens percorrem todas as páginas. O download só publica o ficheiro local
depois de concluir a transferência e confirmar o tamanho. A cópia entre
dois caminhos remotos usa espaço temporário local equivalente ao tamanho
do ficheiro. `--force` permite substituir destinos. Um upload forçado escreve
no mesmo ficheiro remoto.

Uma transferência interrompida para o cluster com `upload` ou `cp` pode deixar
o ficheiro remoto vazio ou parcial. Se a transferência falhar após criar uma
entrada, a CLI preserva a entrada e indica o seu caminho no erro.

O antigo `files rm` foi retirado. Para remover um objeto pelo protocolo S3, use `s3 rm`.

## Objetos pelo protocolo S3

O grupo `s3` comunica com o endpoint S3 do Qumulo usando o AWS SDK
for Go v2 integrado no executável. Dispensa AWS CLI, login na API de gestão
e mapeamento por `QQ_ROOT`. `s3://bucket/chave` identifica a chave
do objeto no bucket. [S3 no Qumulo Core](https://docs.qumulo.com/administrator-guide/s3-api/configuring-using-s3-api.html)

```sh
qumulo-cli configure s3
qumulo-cli s3 ls
qumulo-cli s3 ls s3://meu-bucket/relatorios/
qumulo-cli s3 upload ./relatorio.pdf s3://meu-bucket/relatorios/relatorio.pdf
qumulo-cli s3 download s3://meu-bucket/relatorios/relatorio.pdf ./relatorio.pdf
```

Sem endereço, `s3 ls` lista os buckets visíveis para a chave S3. Com um
endereço, lista os objetos do bucket e permite filtrar por prefixo.

O formulário inicial de `configure` oferece a configuração S3 em terminal.
Também pode executar `configure s3` diretamente. O perfil guarda o endpoint,
a região e o ID da chave. Para scripts e containers, configure:

| Variável | Finalidade |
| --- | --- |
| `QQ_S3_ENDPOINT` | Endpoint HTTPS, por exemplo `https://qumulo.example.org:9000`. |
| `QQ_S3_REGION` | Região da assinatura S3. O padrão é `local`. |
| `QQ_S3_ACCESS_KEY_ID` | ID de uma chave S3 Qumulo. |
| `QQ_S3_SECRET_ACCESS_KEY` | Chave secreta S3. Em terminal é pedida com entrada oculta se não estiver definida. |

A validação TLS usa a confiança do sistema operativo. Se o endpoint usar uma
CA privada, instale-a na máquina ou na imagem do container em que o
executável roda. A chave secreta não é gravada no perfil. O ID e o segredo
aparecem mascarados em `configure list`.

O upload consulta a chave com `HeadObject` antes de enviar o ficheiro.
Para substituir um objeto existente, use `--force`. Se o servidor negar a
consulta, a CLI termina sem enviar o ficheiro. No Core 7.6.4.1, a consulta e a
escrita são pedidos separados. Uma escrita concorrente na mesma chave entre
esses pedidos pode ser substituída. Use chaves únicas quando houver vários
processos a escrever no mesmo bucket. O suporte a escritas condicionais foi
introduzido no Core 7.9.0.5. [Histórico de funcionalidades do Qumulo Core](https://docs.qumulo.com/administrator-guide/upgrading-qumulo-core/feature-log.html#qumulo-core-7905-quarterly)

`s3 ls` mostra as colunas `TAMANHO (BYTES)` e `CHAVE`. Um erro HTTP 403 indica
que o S3 recusou o pedido. Confirme se a chave está associada à identidade
esperada, se a política do bucket permite a operação e se a ACL permite o
acesso. Para criar objetos, verifique `s3:PutObject` e o direito de criar
ficheiros no diretório de destino. [Permissões S3 no Qumulo](https://docs.qumulo.com/administrator-guide/s3-api/managing-access-to-s3-buckets.html)

O download só publica o ficheiro local após concluir a transferência e requer
`--force` para substituir um ficheiro local existente. Cada chamada transfere
um ficheiro. A implementação usa `PutObject` sem multipart.

### Remover um objeto

```sh
qumulo-cli s3 rm 's3://meu-bucket/relatorios/sonda-descartavel.txt'
qumulo-cli s3 rm 's3://meu-bucket/diretorio-vazio/'
```

O comando pede confirmação e envia um único `DeleteObject` pela chave exata.
Use `--yes` (`-y`) para confirmar em automação. Para um diretório vazio,
mantenha a barra final tal como aparece em `s3 ls`. A CLI lista esse prefixo
antes de enviar o DELETE e recusa a operação se encontrar objetos dentro dele.
A operação é limitada a uma chave e exclui a raiz do bucket. O Core aplica o
pedido ao alvo que estiver na chave quando o receber. Evite executar o comando
sobre uma chave ou um diretório em atualização por outro processo.

Em buckets com versionamento ativo, o S3 cria um marcador de exclusão e as
versões anteriores ficam preservadas. Uma resposta de sucesso também é
possível se a chave já estava ausente. Um HTTP 403 indica que deve verificar
`s3:DeleteObject` e a ACL aplicável. [Remoção e versionamento no Qumulo](https://docs.qumulo.com/administrator-guide/s3-api/supported-s3-functionality-known-limits.html)

## Administração

```sh
qumulo-cli admin cluster
qumulo-cli admin buckets
qumulo-cli admin smb-shares
qumulo-cli admin nfs-exports
qumulo-cli admin snapshots
qumulo-cli api --anonymous GET /v1/version
qumulo-cli api --show-headers GET /v1/cluster/settings
```

As listagens `admin buckets`, `admin smb-shares`, `admin nfs-exports` e
`admin snapshots` devolvem JSON indentado, pronto para leitura ou
redirecionamento para ficheiro. Quando um endpoint devolve `paging.next`,
use-o para consultar a página seguinte com `api GET`.

`api` aceita caminhos versionados no mesmo cluster. Para operações com corpo,
use `--data-file caminho.json` ou `--data-file -` para ler de stdin. Pode ajustar
`--content-type` e enviar um ETag com `--if-match`. A disponibilidade de cada
endpoint e as permissões necessárias dependem da versão e do RBAC do Qumulo Core.
Consulte o [guia oficial da API REST](https://docs.qumulo.com/rest-api-guide/).

### Chaves e permissões S3

```sh
qumulo-cli admin access-key create --user local:leitor
qumulo-cli admin bucket-access grant --bucket lab-s3 --user local:leitor --role read
qumulo-cli admin bucket-access acl --bucket lab-s3 --user local:leitor --role read
qumulo-cli admin bucket-access acl --bucket lab-s3 --user local:leitor --role read --inherit descendants
qumulo-cli admin bucket-access acl --bucket lab-s3 --user local:leitor --role read --inherit descendants --apply
```

Para entregar um bucket privado, execute e valide cada passo com a conta de
gestão do cluster. Neste exemplo, o diretório pai `/S3Bucket` já existe.

1. Crie a conta local com `qumulo-cli admin user create --name simulacao-user`.
   Use `--group` para escolher o grupo principal. O padrão é `Users`. A CLI gera uma palavra-passe de login aleatória sem a guardar nem mostrar. A autenticação S3 usa a chave emitida no passo 3.
2. Crie o bucket com `qumulo-cli admin bucket create --name simulacao-s3 --path /S3Bucket/simulacao-s3 --create-path`.
   O Core aplica a política privada inicial. Use `--create-path` quando o
   diretório do bucket ainda precisar de ser criado.
3. Emita a chave com `qumulo-cli admin access-key create --user local:simulacao-user`.
   Guarde o ID e o segredo num destino privado.
4. Conceda acesso com `qumulo-cli admin bucket-access grant --bucket simulacao-s3 --user local:simulacao-user --permissions rwd`.
   Se o Core omitir o ETag, só acrescente `--exclusive-policy-edit` quando
   puder garantir que nenhum outro operador ou processo editará a política.
   A CLI relê a política antes de gravar, mas o Core pode aceitar alterações
   concorrentes entre essa leitura e a gravação.
5. Reveja a ACE com `qumulo-cli admin bucket-access acl --bucket simulacao-s3 --user local:simulacao-user --permissions rwd --inherit descendants`.
   Repita com `--apply` para aplicar a ACE.
6. Configure a chave com `qumulo-cli configure s3` e valide com
   `qumulo-cli s3 ls s3://simulacao-s3`.

`--permissions` aceita `r`, `w`, `d`, `rw`, `rd`, `wd` e `rwd`, em
qualquer ordem e sem repetir letras. `r` permite listar e ler, `w` permite
enviar objetos e `d` permite removê-los. Os comandos acrescentam permissões.
Para saber quais já existem, consulte a política, o RBAC e as
ACLs do cluster. O upload com verificação de existência precisa de leitura
e pode precisar de listagem. A remoção de diretórios vazios também lista o
prefixo. Os perfis `--role read` e `--role read-write` continuam disponíveis.

`access-key create` escreve um único JSON com `access_key_id` e
`secret_access_key` em stdout. Encaminhe a saída para um destino privado, sem
logs. A CLI usa as credenciais de gestão configuradas e o Core associa a nova
chave ao utilizador indicado. Cada identidade pode ter até duas chaves e o
segredo só é recuperável na resposta de criação. Para emitir chaves para outro
utilizador, o endpoint REST exige o privilégio `S3_CREDENTIALS_WRITE`.
[API de chaves S3](https://docs.qumulo.com/rest-api-guide/s3-server-methods-v1/s3_access-keys.html)

`grant` dá acesso para listar e obter objetos e consultar a localização do
bucket. `read-write` também permite gravar, eliminar e usar uploads multipart.
O comando preserva regras existentes e verifica o acesso que o utilizador tem
por política e RBAC. Se essas permissões já permitem escrita, reveja-as antes
de pedir `read`. Um `Deny` aplicável impede a concessão, salvo quando o RBAC
autoriza a operação. O operador precisa dos privilégios
`PRIVILEGE_S3_BUCKETS_READ` e `PRIVILEGE_S3_BUCKETS_WRITE`.
[Políticas de bucket](https://docs.qumulo.com/administrator-guide/s3-api/managing-access-policies-for-s3-buckets.html)

Use um bucket com política explícita que represente os acessos atuais. Sem
política, o Core permite operações S3 de objetos a utilizadores autenticados
sujeitas às permissões do sistema de ficheiros. Adicionar apenas uma regra
nesse estado mudaria o acesso implícito dos demais utilizadores. Para
atualizar uma política existente, por padrão a CLI exige um ETag forte e usa `If-Match`.
O changelog do Core retira essa precondição da API de políticas na versão
7.11.0. Se o Core omitir o ETag, a edição exclusiva descrita acima fica
disponível mediante autorização explícita. Um HTTP 412 indica outra edição. Uma nova
execução volta a consultar as regras.
[Changelog da API do Core](https://docs.qumulo.com/rest-api-guide/change-log.html#qumulo-core-7110-quarterly)

No Core 7.6.4.1, build `333573.1.11`, a consulta de um bucket de teste com
política explícita devolveu as regras no corpo, sem ETag nos cabeçalhos.
Em ambiente real, `grant` recusou a gravação e, após o operador acrescentar
a regra com `qq` no bucket descartável, reconheceu as permissões já concedidas.
A emissão de uma chave, o diagnóstico de ACL da raiz e a listagem e leitura
por S3 também foram confirmados. Os dois utilizadores de teste listaram o
bucket e leram a mesma sonda. O leitor recebeu `AccessDenied` em `PutObject`.
O escritor, cuja regra S3 já permitia `PutObject`, conseguiu criar um objeto
novo depois de receber a ACE `Add file` na raiz do bucket, sem herança.

Para aceder aos objetos, a identidade precisa da política S3 aplicável e dos
direitos de ficheiros. `acl` consulta os direitos efetivos no diretório
registado e mostra a ACE para essa identidade. Com `--apply --inherit none`
a ACE aplica-se à raiz do bucket. Com `--apply --inherit descendants`, a CLI
acrescenta a ACE à raiz, aos subdiretórios existentes e aos ficheiros regulares
existentes. As ACEs dos diretórios também estabelecem a herança para novos
descendentes. Use o comando sem `--apply` para consultar o alcance e a ACE
proposta.

A aplicação preserva as ACEs existentes, usa o ETag de cada ACL em `If-Match`
e não reaplica ACEs idênticas. Links simbólicos, ficheiros com múltiplos links e
outras entradas especiais são ignorados. Se uma alteração falhar, o comando
para e indica quantas ACLs foram escritas. Pode repeti-lo depois de resolver a
causa. Evite mover entradas durante a operação: o Core não aplica as alterações
de todo o bucket numa única transação. As permissões da política S3 continuam
a aplicar-se.
[Permissões S3 no sistema de ficheiros](https://docs.qumulo.com/administrator-guide/s3-api/managing-access-to-s3-buckets.html)

#### Homologação num cluster de teste

Registe `revision_id` com `qumulo-cli api --anonymous GET /v1/version`. Use o
cluster de teste com gestão HTTPS alcançável,
CA confiável e S3 ativado em HTTPS. Configure o cliente S3 para endereçamento
path-style. As portas padrão de gestão e S3 são 8000 e 9000.
[Configuração S3 do Core](https://docs.qumulo.com/administrator-guide/s3-api/configuring-using-s3-api.html)

1. Prepare um bucket descartável autorizado, um objeto de teste e dois
   utilizadores comuns. Dê ao segundo utilizador permissões próprias na política
   explícita. Registe se consegue listar, ler e escrever antes da mudança.
2. Emita uma chave para o primeiro utilizador, conceda `read` e verifique
   a ACL. Para demonstrar que a política limita a escrita, o primeiro
   utilizador deve ter direitos de criação na ACL do diretório de teste e
   nenhum RBAC que autorize escrita S3.
3. Use as chaves do primeiro utilizador para executar `list-objects-v2` e
   `get-object` com êxito. Execute `put-object` para um nome descartável e
   confirme a negação pela política. Repita as operações do segundo utilizador
   e compare com os resultados anteriores.
4. Remova os artefactos descartáveis e revogue as chaves de teste emitidas.
   Registe apenas a versão, as operações e os resultados.

## Estrutura do projeto

| Caminho | Responsabilidade |
| --- | --- |
| `main.go` | Inicia o executável, trata a interrupção e define o código de saída. |
| `internal/cli/` | Comandos, ajuda, perfil local e transferências. Os testes ficam junto do código. |
| `internal/qumulo/` | Cliente REST e operações de ficheiros do Qumulo Core. |
| `internal/s3store/` | Configuração do cliente S3 nativo em Go. |
| `bin/` | Executáveis gerados pelo Makefile. |

O projeto tem um único executável, com o ponto de entrada na raiz.
Durante o desenvolvimento, use `go run . --help`.
Consulte o [guia de organização de módulos do Go](https://go.dev/doc/modules/layout).

## Testes

```sh
go test ./...
go test -race ./...
go vet ./...
```

Os testes usam um servidor HTTPS simulado. Antes de usar num cluster de
produção, valide a conectividade e a versão da API no cluster de homologação.
