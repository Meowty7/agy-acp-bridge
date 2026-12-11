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
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.3.3::path:opencode"
```

Para instalarlo solo en un proyecto, consulta la [configuración del plugin por proyecto](docs/configuration.md#install-and-run).

## Instalar el puente independiente

Descarga un [binario precompilado](https://github.com/Meowty7/agy-acp-bridge/releases) (no requiere Git) o usa Go 1.27+:

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

Consulta [rutas y nombres de binarios](docs/configuration.md#go-install-and-prebuilt-binaries).
La instalación del tarball con npm/pnpm/Bun está en [opencode/README.md](opencode/README.md).

## Inicio rápido del puente independiente

Inicia el puente independiente en el puerto 8789, el que OpenCode consulta para reutilizar un puente:

```sh
AGY_PROXY_PORT=8789 agy-acp-bridge
```

El ejemplo anterior usa `http://127.0.0.1:8789/v1`; el servidor independiente usa el puerto 8788
por defecto. Para Windows, OpenCode manual, tokens y systemd, consulta la
[configuración del puente independiente](docs/configuration.md#install-and-run).

## Cómo funciona

Desde v0.3.2, ACP lean es el modo predeterminado tanto para el puente independiente como para el
plugin de OpenCode. Usa `AGY_PROXY_ACP_LEAN=0` para volver al ACP estándar o `AGY_PROXY_BACKEND=print`
para usar el modo independiente anterior. TOON es experimental y solo se activa para los resultados
ACP aptos de las herramientas del cliente que se enumeren por su nombre exacto en
`AGY_PROXY_TOON_TOOLS`. Consulta la
[configuración de ACP](docs/configuration.md#acp-backend) y los
[resultados de herramientas](docs/configuration.md#tool-results).
Define `AGY_PROXY_AGY_TELEMETRY=off` para iniciar `agy` con `--disable-telemetry` (desactiva las
analíticas de trayectoria y los registros de eventos; los prompts siguen yendo a Google para la
generación); consulta la [configuración del servidor](docs/configuration.md#server).
Define `AGY_PROXY_COMPACT_AT` (por ejemplo `250K`) para compactar las sesiones Gemini entre turnos
cuando alcancen ese tamaño; está desactivado por defecto, así que agy compacta por su cuenta cerca de
512K tokens. Solo funciona cuando agy ofrece `/compact` — en ACP estándar (`AGY_PROXY_ACP_LEAN=0`),
no en ACP lean (el predeterminado), donde el puente registra una vez por sesión que la compactación
no está disponible; con OpenCode en modo lean, usa en su lugar la compactación propia de OpenCode
(`compaction.buffer` en `opencode.json`, por ejemplo `750000` para compactar modelos con ventana de
1M cerca de 250K). Consulta la [configuración de ACP](docs/configuration.md#acp-backend).
La compactación en segundo plano de OpenCode (`compaction.background`, activa por defecto) conserva
todo lo ocurrido desde el resumen junto a este, por lo que cada compactación recarga un historial
grande sin caché en una nueva sesión de agy (60–190K tokens observados, 16–120 s) mientras el
resumen sigue esperando al turno en curso en la misma sesión; como opción para compactaciones más
cortas y baratas, puedes configurar `"compaction": { "background": false }` en `opencode.json`
(OpenCode conserva entonces unos `compaction.keep.tokens`, 15K por defecto, junto al resumen, a
cambio de esperar al resumen al alcanzar el umbral).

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
