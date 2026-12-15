<!-- A-BIOMA-DOC-STANDARD -->
<!-- A-BIOMA-DOC-REVISADO -->

# FLUX-001 — Executar uma Action na VM isolada

> **Fluxo alvo:** [ARQ-003](../arquitetura/ARQ-003-executores-nativos.md) substitui a VM por Action pelo ambiente descartável por Job selecionado no YAML. A sequência abaixo é histórica durante a migração e permanece como referência do código legado.

**Estado:** implementado em `SubmitYAML`/`runSubmittedAction` com testes simulados. O teste real em KVM/Libvirt não foi realizado.

## Fluxo alvo v2 — compilação, testes e material de publicação

1. Receber snapshot e YAML da revisão autorizada, validar hashes, dependências, perfis e declarações de artefatos.
2. Provisionar VM QEMU/KVM ou container Podman descartável por Job; preparar /source somente leitura, /workspace gravável e /artifacts/build e /artifacts/publish exclusivos. Usar compartilhamento autorizado pelo perfil ou transferência sem compartilhamento.
3. Executar cada Step do YAML no ambiente, incluindo comandos individuais, scripts de build, testes e empacotamento; persistir logs e códigos de retorno.
4. Encerrar a escrita do ambiente; coletar saídas declaradas, verificar limites, caminhos, tipo de arquivo e SHA256, armazenar manifesto e material em área controlada pelo serviço. Não executar scripts de publicação no host.
5. Limpar VM/container e mounts temporários, persistir resultado e cleanup. O GitMaster pode recuperar o material verificado (por exemplo .deb e .apk) e publicar somente após gate de sucesso e autorização. Falhas ou limpeza não confirmada bloqueiam publicação.

O contrato detalhado está em [CONTR-003](../contratos/CONTR-003-gitmaster-workflow.md) e [ARQ-003](../arquitetura/ARQ-003-executores-nativos.md). Este fluxo ainda não foi implementado.

## Entradas do fluxo legado

- `SubmitRequest`: YAML `[]byte`, formato explícito, origem opcional e TAR.GZ autorizado opcional.
- `Options`: caminhos administrativos de `actions.db`, configuração InsulaVM, workers, scripts de bootstrap confiáveis e imagens.
- `RunFile(ctx, path)` e `RunYAML(ctx, []byte)` são wrappers **síncronos** para o formato `action-v1`; submetem à mesma rotina e aguardam o estado terminal.

## Sequência real

```mermaid
sequenceDiagram
    autonumber
    participant C as Consumidor
    participant A as Engine
    participant D as actions.db
    participant I as InsulaVM
    C->>A: SubmitYAML(ctx, request)
    A->>A: Validar YAML, perfil e TAR.GZ
    A->>D: Conferir replay, hashes e origem
    A->>D: Transação Action + Jobs + Commands + evento
    A-->>C: Action.ID + pending
    A->>A: Agendar worker limitado
    A->>D: Action starting
    A->>I: StartVMWithOptions(profile)
    I-->>A: VM ID
    A->>D: Persistir VM ID + cleanup pending
    opt TAR.GZ informado
        A->>I: DeployToVM(snapshot validado)
    end
    loop Jobs em ordem topológica
        loop Commands sequenciais
            A->>D: Command running
            A->>I: ExecVM(VMID, working_directory, run)
            I-->>A: Console textual + exit/erro
            A->>D: Logs, exit code e status
        end
    end
    A->>I: StopVM(VMID) com contexto independente
    A->>D: Cleanup + Action status terminal
    C->>A: WaitAction / GetActionDetails
    A-->>C: Histórico persistido
```

## Falhas e estados

- Rejeitar YAML/formato/perfil/arquivo inválido **antes de criar VM**. Se a solicitação for aceita, os IDs dos Jobs e Commands já existem no banco.
- Exit code remoto não zero gera comando `failed`; `allow_failure` tolera **somente** a falha remota conhecida. Dependentes de Jobs com falha são `skipped`.
- Transporte, timeout, armazenamento e falha de bootstrap resultam em Action `failed`; registros pendentes/em execução são encerrados com status terminal. Cancelamento explícito retorna `cancelled`, exceto quando o cleanup falha, caso em que a Action registra `failed`.
- O callback do console utiliza contexto de escrita independente para persistir logs recebidos durante cancelamento. O console é texto decorado, não byte stream nativo.
- Cleanup falho registra `cleanup_status=failed` e `cleanup_error`; o operador pode chamar `ReconcileInterrupted` posteriormente. Falhas de persistência nunca são declaradas como sucesso.
- Reinício reconhece Actions interrompidas e conserva histórico; **não retoma steps**, nem executa automaticamente comandos pendentes.

## Consultas e interfaces

`GetActionDetails` recupera cabeçalho, origem, Jobs, Commands, VM, cleanup e eventos; `ListCommandLogs` e `ListCommandOutputs` paginam linhas e chunks. Os métodos são descritos em [INTF-GO-001](../interfaces/go/INTF-GO-001-biblioteca-publica.md).

## Referências

[Contrato action-v1](../contratos/CONTR-001-configuracao-action.md) · [Workflow GitMaster](../contratos/CONTR-003-gitmaster-workflow.md) · [Banco](../persistencia/PERS-001-registro-execucoes.md)