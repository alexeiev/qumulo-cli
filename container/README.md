# Qumulo CLI em container

A imagem usa Red Hat UBI 9 Minimal e executa `qumulo-cli` como entrypoint.
Está disponível para Linux AMD64 e ARM64 com a mesma tag da
[release no GitHub](https://github.com/alexeiev/qumulo-cli/releases).
A tag `latest` aponta para a versão estável mais alta. Em Jobs e outras
automações, fixe uma tag `vX.Y.Z` para controlar quando a versão muda.
Nos exemplos, use a tag que pretende executar e o nome do repositório no Docker Hub.

## Aceder ao S3 do Qumulo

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
  docker.io/ceievfa/qumulo-cli:vX.Y.Z s3 ls s3://meu-bucket/relatorios/
```

Para confiar numa CA privada, monte um bundle PEM de CAs confiáveis e aponte
`SSL_CERT_FILE` para o caminho do ficheiro dentro do container.

## Download num Job do OpenShift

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
          image: docker.io/ceievfa/qumulo-cli:vX.Y.Z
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

## Licença e código-fonte

A Qumulo CLI é distribuída sob a GNU GPL v3. Consulte a
[release correspondente à tag da imagem](https://github.com/alexeiev/qumulo-cli/releases)
para obter o código-fonte e os scripts de build. A licença está incluída na
imagem em `/usr/share/licenses/qumulo-cli/LICENSE`.
