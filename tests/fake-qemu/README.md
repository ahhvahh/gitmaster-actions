# Fake QEMU — simulador para testes Go

Projeto de teste isolado no repositório, sem KVM, sem VM e sem imagem de sistema operacional. Não é um executor de produção.

O executável substitui **qemu-img** e **qemu-system-x86_64** somente em um PATH privado do processo de teste. Os comandos QMP e QGA recebem JSON por sockets Unix, como nos protocolos reais. Nenhum comando guest é executado no host. O disco simulado contém apenas uma assinatura QCOW2 de quatro bytes e não pode ser usado com QEMU real.

## Uso manual e CI

A partir da raiz do repositório, em Linux:

```sh
fake_bin="$(mktemp -d)"
go build -o "$fake_bin/fake-qemu" ./tests/fake-qemu
ln -s fake-qemu "$fake_bin/qemu-img"
ln -s fake-qemu "$fake_bin/qemu-system-x86_64"
# Apenas para o processo de teste escolhido:
# PATH="$fake_bin:$PATH" FAKE_QEMU_SCENARIO=ok <comando-de-teste>
```

O teste deve criar e limpar um diretório de estado privado e uma base fictícia com assinatura QCOW2 (bytes 51 46 49 fb). O simulador cria apenas o overlay solicitado; a base nunca é modificada. Não instalar os executáveis no PATH global. A remoção do diretório temporário é responsabilidade do harness de testes.

Defina `FAKE_QEMU_ARGV_LOG` com caminho absoluto para registrar em JSON Lines os argumentos recebidos pelos dois executáveis: CPU, RAM, KVM, imagem base, overlay, dispositivos e sockets podem ser conferidos pelo teste Go. Cada instância tem estado próprio. O socket QMP é indicado por `-qmp unix:...`; o socket QGA por `-chardev socket,id=qga,path=...` (id alternativo: guest-agent). O cliente atual ainda não abre o canal QGA; o simulador prepara esse contrato para a próxima etapa.

| FAKE_QEMU_SCENARIO | Resultado simulado |
|---|---|
| ok (ou vazio) | imagem criada, QMP running, QGA ping, comando concluído com exit 0 |
| image-error | qemu-img retorna falha |
| startup-error | processo QEMU termina com erro antes do socket |
| qmp-error | query-status devolve GenericError |
| paused | query-status devolve paused |
| qga-error | Guest Agent devolve GenericError |
| guest-exit | comando termina com exit 7 e stderr |
| truncated | Guest Agent sinaliza stdout truncado |
| partial-write | Guest Agent confirma menos bytes que o solicitado |
| timeout | não responde ao comando alvo até conexão fechar ou deadline |
| disconnect | encerra conexão sem resposta |
| malformed | envia resposta não JSON |

O Guest Agent simula guest-sync, guest-sync-delimited, guest-ping, guest-exec, guest-exec-status, guest-file-open/write/flush/close. O primeiro poll de execução indica processo em andamento; o segundo conclui com stdout/stderr em Base64. Arquivos e comandos são simulados, sem efeitos no host. O QMP negocia qmp_capabilities e responde a query-status; IDs de requisição são devolvidos nas respostas. Não é emulação completa de QEMU, QGA ou QCOW2.

Referências oficiais: [QMP](https://www.qemu.org/docs/master/interop/qmp-spec.html), [QGA](https://www.qemu.org/docs/master/interop/qemu-ga-ref.html). Homologação de boot, isolamento, KVM, montagem e funcionamento de imagens reais exige QEMU real posteriormente.

Integração: o pipeline Go executa `go test -race -count=1 ./...` via `tests/run.sh --mode unit`. `TestNativeQEMUWithFake` compila o simulador temporariamente, testa o provisionador real Go com perfis, argumentos, QMP, falhas e limpeza; `TestGuestAgentWireScenarios` testa o contrato simulado do QGA (ainda não o cliente de produção). O pipeline exige Linux amd64 para não ignorar a suíte nativa. Para executar somente esses casos: `go test -race -count=1 -v ./src ./tests/fake-qemu -run 'TestNativeQEMUWithFake|TestGuestAgentWireScenarios'`. Nenhuma imagem ou KVM é exigida.
