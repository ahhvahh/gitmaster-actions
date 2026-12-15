# ARQ-004 — Primeira etapa do provisionamento QEMU/KVM

Estado: código inicial na develop, ainda sem integração ao scheduler ou homologação em host KVM. O contrato Runtime existente está separado do adaptador legado. A API StartNativeQEMU seleciona um perfil do YAML administrativo existente e usa diretamente qemu-img e qemu-system-x86_64, sem chamar InsulaVM.

- Linux amd64; imagem QCOW2 bootável e confiável, preparada pelo administrador.
- Diretório de estado absoluto, existente e privado (modo 0700); executáveis fornecidos pelo PATH confiável do serviço. QEMU deve rodar como usuário dedicado sem root, autorizado em /dev/kvm. Não há fallback para TCG.
- Overlay QCOW2 por instância, imagem base preservada, vCPUs e RAM do perfil. Disco virtual herda o tamanho da base nesta etapa.
- QMP em socket Unix privado, negociação qmp_capabilities e query-status. O status running não comprova que o sistema operacional terminou de iniciar.
- Sem rede ou compartilhamento de diretórios nesta etapa; a API permite consultar status e encerrar o processo, removendo a área temporária somente após confirmação de término.
- O chamador deve invocar Stop após uso. Reconciliação após queda do serviço e limitação de recursos globais ainda não implementadas. Não usar em produção.
- Pendências: transporte autenticado/agent, readiness do guest, transferência de snapshot, execução de comandos, artefatos, isolamento por job, integração ao scheduler, catálogo nativo completo e remoção das dependências InsulaVM do runtime antigo. Podman permanece pendente.

Referências: [QEMU invocation](https://www.qemu.org/docs/master/system/invocation.html), [qemu-img](https://www.qemu.org/docs/master/tools/qemu-img.html), [QMP](https://www.qemu.org/docs/master/interop/qmp-spec.html).
