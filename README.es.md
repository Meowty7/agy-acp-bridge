# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![Licencia](https://img.shields.io/badge/license-MIT-64748B?style=flat-square)](LICENSE)

[English](README.md) | **Español**

`agy-acp-bridge` expone tu `agy` autenticado como API compatible con OpenAI. En ACP con streaming, OpenCode ejecuta las herramientas bajo sus propios permisos. Un proceso `agy acp` atiende varias conversaciones; el puente reanuda su sesión ACP cuando es posible.

Elige el plugin de OpenCode o un endpoint independiente compatible con OpenAI en `127.0.0.1` (Linux, Windows y macOS; `amd64`/`arm64`).
Ambas opciones requieren la CLI oficial `agy`, autenticada y en el `PATH`.

## Inicio rápido con OpenCode

El plugin requiere además OpenCode V2, Git en el `PATH` y acceso a GitHub para la URL `github:`.

```sh
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"
```

Para instalarlo solo en un proyecto, consulta la [configuración del plugin por proyecto](docs/configuration.md#install-and-run).

## Instalar el puente independiente

Descarga un [binario precompilado](https://github.com/Meowty7/agy-acp-bridge/releases) (no requiere Git) o usa Go 1.27+:

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

`@latest` instala actualmente v0.3.1. Para lean y TOON, usa `@main` o un checkout del código
fuente. Consulta [rutas y nombres de binario](docs/configuration.md#go-install-and-prebuilt-binaries). La instalación
del tarball npm/pnpm/Bun está en [opencode/README.md](opencode/README.md).

## Inicio rápido del puente independiente

El modo independiente usa `print` por defecto; elige ACP para usar el backend persistente `agy acp` en el puerto 8789:

```sh
AGY_PROXY_BACKEND=acp AGY_PROXY_PORT=8789 agy-acp-bridge
```

El ejemplo anterior usa `http://127.0.0.1:8789/v1`; el servidor independiente usa el puerto 8788
por defecto. Para Windows, OpenCode manual, tokens y systemd, consulta la
[configuración del puente independiente](docs/configuration.md#install-and-run).

## Cómo funciona

Los binarios v0.3.1 no incluyen lean ni TOON. En ACP con código fuente actual, `AGY_PROXY_ACP_LEAN` vacío o sin definir selecciona lean con `AGY_PROXY_ACP_BUILTINS=deny` (valor predeterminado) y ACP estándar con `allow`; `=0` fuerza el modo estándar y `=1` da error con `allow`. TOON requiere código fuente que lo incluya y permanece desactivado salvo que `AGY_PROXY_TOON_TOOLS` liste nombres exactos, separados por comas, de herramientas del cliente aptas; solo se aplica a sus resultados durante ACP en vivo, no en `print`, y se configura por herramienta, no por modelo. Consulta [cómo usar el binario lean](docs/configuration.md#testing-lean-with-the-plugin) y la [configuración de resultados](docs/configuration.md#tool-results).

## Rendimiento

OpenCode 2.4.5 usó un perfil limpio y un proveedor manual (sin plugin), con un puente ACP lean precalentado, compilado en `35adfda`. Son medianas de tres ejecuciones por tarea y configuración; se compara la pila completa OpenCode + puente con la CLI directa:

| Tarea | Pila OpenCode + puente (ACP lean) | CLI `agy` directa |
| --- | ---: | ---: |
| Exploración de varios archivos | 99 285 tokens | 249 171 tokens |
| Edición corta | 29 266 tokens | 43 300 tokens |

Los totales incluyen lecturas de caché y no miden la cuota. Consulta la [metodología y los límites](docs/benchmarks.md#clean-profile-baseline).

## Documentación

[Configuración](docs/configuration.md) · [Cómo funciona](docs/how-it-works.md) · [Benchmarks](docs/benchmarks.md)

## Desarrollo

Ejecuta `go vet ./... && go test -race ./...` y `node --test opencode/test/launcher.test.js`.

## Alcance y términos

Implementa un subconjunto de la API OpenAI Chat Completions (`/v1/chat/completions`, `/v1/models`). Las peticiones sin streaming devuelven texto sin llamadas a herramientas del cliente.

Antigravity y su CLI `agy` pertenecen a su proveedor. Este proyecto independiente no distribuye la CLI ni está afiliado ni respaldado por su proveedor ni por OpenAI.

Las [FAQ de Antigravity](https://antigravity.google/docs/faq#can-i-use-third-party-software-such-as-claude-code-openclaw-or-opencode-with-my-antigravity-account) (en inglés) permiten ejecutar el harness de Antigravity sin modificar a través de sus interfaces compatibles, por ejemplo integrándolo en una interfaz de terceros mediante ACP. No permiten usar las credenciales de Antigravity directamente en software de terceros, reutilizar el harness como «un proxy de modelo en bruto para un bucle de agente externo o un backend de inferencia», ni compartir el acceso entre usuarios, y advierten que las infracciones pueden suspender tu acceso a Antigravity, con posibilidad de apelar y sin afectar al resto de tu cuenta de Google. Para agentes de terceros que llamen a los modelos directamente, recomiendan una clave de API de Gemini. Este puente ejecuta el proceso oficial `agy acp` y no lee sus credenciales, pero las herramientas las ejecuta tu cliente, no `agy`. No afirmamos cómo clasifica el proveedor esta configuración. Eres responsable de usar tu cuenta conforme a sus términos; lee las FAQ antes de usar una suscripción personal a través de cualquier puente.

## Licencia

[MIT](LICENSE)
