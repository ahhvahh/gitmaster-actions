<!-- A-BIOMA-DOC-STANDARD -->

# ARQ-003 — Executores nativos por Job: QEMU/KVM e containers OCI

**Decisão aprovada em 14/12/2026. Estado: arquitetura alvo; implementação e homologação pendentes.** Este documento prevalece sobre as descrições do runtime anterior para novas implementações. O InsulaVM deixa de ser uma dependência da arquitetura alvo; não se trata de uma troca já implementada.

## Escolha do desenvolvedor

Cada Job define seu ambiente de compilação ou teste no YAML. É permitido combinar VMs e containers na mesma Action, sem impor um runtime por repositório. O servidor publica um catálogo administrativo de perfis autorizados; o desenvolvedor escolhe o tipo e o perfil, não os privilégios, dispositivos ou caminhos do host.

Proposta de contrato v2 (ainda não aceito pelo parser atual):

```yaml
version: 2
name: ci
triggers:
  - event: commit
    branches: [develop, main]
jobs:
  unit:
    executor: podman
    profile: go-ci-container
    steps:
      - run: go test ./...
  integration:
    executor: qemu
    profile: debian13-kvm
    needs: [unit]
    steps:
      - run: go test -tags=integration ./...
```

- `qemu`: máquina virtual com aceleração KVM e kernel próprio.
- `podman`: container OCI, com imagens compatíveis com o ecossistema Docker, preferencialmente rootless.
- `docker`: extensão prevista para uso do Docker Engine propriamente dito caso necessário; não confundir compatibilidade de imagens OCI com um backend Docker já implementado. O primeiro escopo contempla QEMU e Podman; a interface não deve impedir um adaptador Docker.
- Tipo de executor obrigatório no novo contrato. Perfil incompatível, executor ausente/desabilitado ou recurso indisponível deve falhar de forma explícita, sem executar no host nem trocar silenciosamente de runtime. A política administrativa pode restringir containers a código confiável.

## Material de compilação e comandos

O GitMaster deve obter o conteúdo autorizado do repositório e o YAML do mesmo SHA imutável, montar um snapshot ZIP (ou TAR.GZ compatível), incluindo os scripts versionados necessários, e fornecer o pacote ao GitMaster Actions. O SHA256 do pacote e do YAML são registrados antes da execução. Não usar o estado mutável da working tree nem buscar scripts de outra revisão implicitamente.

Cada Job recebe sua própria cópia do pacote no workspace da VM ou container. Cada Step pode declarar `run` com comandos inline ou invocar um script do repositório por caminho relativo, por exemplo:

```yaml
steps:
  - name: Compilar
    run: bash ./scripts/build.sh
  - name: Testar
    working_directory: src
    run: go test ./...
```

O campo `working_directory` é relativo ao workspace; caminhos absolutos e escapes do workspace são rejeitados na configuração. O script faz parte do snapshot, não é um arquivo arbitrário do host. A imagem/perfil precisa fornecer o interpretador e ferramentas necessários. O mesmo contrato vale para QEMU e Podman; o executor inicia os comandos exclusivamente no ambiente isolado, em sequência, preservando logs e códigos de retorno. Os artefatos de saída da compilação são distintos do snapshot de entrada e sua transferência entre Jobs exige contrato explícito.

## Diretórios e artefatos de compilação/publicação

Contrato alvo comum aos executores, com diretórios exclusivos por Action/Job/tentativa, provisionados pelo serviço:

| Caminho no ambiente | Acesso | Finalidade |
| --- | --- | --- |
| `/source` | somente leitura | snapshot autorizado e scripts versionados |
| `/workspace` | leitura/escrita | cópia de trabalho, compilação e testes |
| `/artifacts/build` | leitura/escrita | binários, relatórios e saídas intermediárias selecionadas |
| `/artifacts/publish` | leitura/escrita | material pronto para distribuição (.deb, .apk, arquivos compactados etc.) |

QEMU/KVM pode usar VirtioFS (daemon e socket privados por exportação, suporte no guest); Podman utiliza bind mounts privados com permissões equivalentes. A cópia de trabalho é inicializada a partir do snapshot verificado. O administrador escolhe se o perfil permite compartilhamento; no modo sem compartilhamento, o executor transfere entrada e coleta saídas por transporte autenticado, mantendo os mesmos caminhos. Para código não confiável, preferir VM sem compartilhamento. O YAML nunca fornece caminhos absolutos do host, sockets ou montagens arbitrárias.

Os diretórios de saída pertencem exclusivamente ao Job; não são o repositório de publicação definitivo. Ao terminar os comandos, o serviço recolhe somente arquivos regulares declarados, com limites administrativos de tamanho/quantidade, rejeitando escapes, links e arquivos especiais, calcula SHA256 e registra nome, tamanho, Job, revisão e resultado. O executor deve ser parado ou ter sua escrita revogada antes da validação final para evitar alterações concorrentes. O armazenamento final é controlado pelo serviço, fora do acesso de escrita do ambiente de execução; sua retenção é configurável. Saídas de falha podem ser retidas para diagnóstico, mas nunca promovidas a publicação. A transferência entre Jobs é explícita e somente de artefatos verificados; não há workspace compartilhado entre Jobs.

O desenvolvedor define comandos individuais em `steps[].run` ou chama scripts versionados; pode separar compilação, testes e empacotamento em Steps. O perfil fornece shell, SDK e dependências (por exemplo, dpkg-deb ou Android SDK/Gradle). O GitMaster Actions prepara e registra artefatos, sem publicar automaticamente em repositórios externos. O GitMaster realiza a publicação efetiva após o gate de sucesso, mediante política e credenciais próprias; o Job não recebe credenciais do publicador. Assinatura de APK/pacote, quando necessária, deve usar processo autorizado e segredos isolados.

## Arquitetura e ciclo de vida

GitMaster continua responsável pelo Git, SHA imutável, snapshot e publicação. GitMaster Actions mantém parser, DAG, fila, workers, logs e SQLite independente, selecionando um executor por Job elegível. Evoluir a interface Runtime existente para validação de perfil, provisionamento, readiness, transferência do snapshot, preparação de diretórios, execução, coleta de artefatos, cancelamento e limpeza; workspace e identidade são por instância, sem estado global mutável compartilhado.

1. Validar manifesto, dependências, catálogo e snapshot; persistir Action, Jobs e Commands antes do agendamento.
2. Reservar recursos e persistir identidade/intenção de provisionamento de cada Job; provisionar ambiente descartável.
3. Entregar cópia privada do snapshot verificado; executar Steps sequencialmente no mesmo ambiente do Job; capturar stdout, stderr, código de saída e falhas de infraestrutura.
4. Recolher e validar os artefatos declarados, revogando a escrita do ambiente antes da validação final; persistir manifesto e hashes. Jobs independentes podem executar em paralelo dentro de limites globais e por Action; dependentes aguardam sucesso. Não compartilham filesystem. Transferência de artefatos entre Jobs exige contrato explícito; não presumir que um binário criado em outro Job esteja disponível.
5. Destruir somente recursos pertencentes ao Job, inclusive em cancelamento, timeout e restart; persistir resultado e cleanup. Não liberar publicação diante de falha, resultado ausente ou limpeza não confirmada. Não repetir comandos com efeitos colaterais automaticamente.

## QEMU/KVM direto

Perfis administrativos indicam imagem QCOW2 base imutável, arquitetura, vCPU, RAM, workspace e política de rede. Criar overlay por Job com qemu-img, iniciar qemu-system com KVM explicitamente habilitado, supervisionar processo e QMP privado, usar transporte guest autenticado (SSH ou agente conforme contrato técnico a validar). Identidade do processo e diretórios devem ser reconciliáveis após queda. Não conceder ao workflow acesso arbitrário ao QMP, dispositivos, rede privilegiada ou host. Imagens devem ser preparadas previamente; nenhum passo do workflow roda no host.

## Containers OCI

Perfis administrativos fixam imagem por digest, CPU, memória, limites de processos e workspace. Criar container e armazenamento de trabalho exclusivos por Job; executar comandos dentro do container; remover ao final. Sem privileged, socket Docker/Podman do host, montagem arbitrária do host ou credenciais do serviço. Rede restrita e usuário sem privilégios. Containers compartilham o kernel do host e não equivalem ao isolamento de uma VM; para código não confiável, preferir VM com política restritiva.

## Migração e critérios de aceite

- Validar mounts somente leitura e escrita isolada, modo sem compartilhamento, geração de .deb/.apk por comandos do desenvolvedor, manifesto SHA256, retenção, recuperação, rejeição de caminhos/links inseguros e bloqueio de publicação após falha.

- Preservar v1 durante transição com caminho documentado de migração; não mudar silenciosamente a semântica de VM compartilhada antiga. Atualizar exemplos, catálogo, CLI, API e testes para v2.
- Implementar adaptadores QEMU e Podman e seleção por Job; atualizar persistência com executor, perfil/digest, identidade e cleanup por Job. Incluir contexto de execução na validação idempotente e no gate de publicação.
- Migrar GitMaster consumidor e código legacy antes de remover dependência Go, chamadas, opções e configurações InsulaVM; preservar histórico SQLite e documentação histórica identificada.
- Testar parser, DAG, escolha mista, concorrência, isolamento, timeout, cancelamento, falha de startup, recuperação, logs, códigos de saída, imagem base intacta e ausência de recursos órfãos. Homologar em host Linux com KVM e Podman reais; mocks não comprovam isolamento real.
- A migração termina quando build/testes passam e o fluxo completo GitMaster → Actions → executor → gate funciona sem InsulaVM. Não anunciar suporte antes da validação.

## Referências técnicas oficiais

- [QEMU — opções de execução](https://www.qemu.org/docs/master/system/invocation.html)
- [QEMU — qemu-img](https://www.qemu.org/docs/master/tools/qemu-img.html)
- [Podman — run](https://docs.podman.io/en/latest/markdown/podman-run.1.html)
- [VirtioFS — documentação do kernel Linux](https://docs.kernel.org/filesystems/virtiofs.html)
- [QEMU — daemon VirtioFS](https://virtio-fs.gitlab.io/qemu/tools/virtiofsd.html)
