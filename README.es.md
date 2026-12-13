# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![Licencia](https://img.shields.io/badge/license-MIT-64748B?style=flat-square)](LICENSE)

[English](README.md) | **Español**

`agy-acp-bridge` conecta OpenCode con la CLI oficial de Antigravity. Inicia sesión con `agy`
y comprueba que esté en el `PATH`. OpenCode ejecuta las herramientas con sus propios permisos.

El plugin usa un puente HTTP local por defecto. Desde la versión v0.4.0 también puedes
conectarte directamente a `agy acp` con el proveedor nativo. Para otros clientes compatibles
con OpenAI, usa el [puente HTTP independiente](#instalar-el-puente-independiente)
(Linux, Windows y macOS; `amd64`/`arm64`).

## Inicio rápido con OpenCode

El plugin requiere además OpenCode V2, Git en el `PATH` y acceso a GitHub para la URL `github:`.

```sh
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.4.0::path:opencode"
```

Este comando registra **Antigravity** por HTTP. Si ya usas `^0.3.8`, cambia la versión
a `^0.4.0` en la entrada actual del plugin y recarga OpenCode. Consulta la
[instalación por proyecto](docs/configuration.md#project-only-plugin) y la
[gestión opcional de turnos por HTTP](docs/configuration.md#opencode-turn-handling-opt-in).

### Proveedor nativo (vista previa)

Para usar ACP directamente por entrada y salida estándar, añade esta entrada en `plugins`
de `opencode.json` **en lugar de** la cadena del ejemplo anterior. El enlace con las
herramientas requiere Node.js 18 o posterior en el `PATH`.

```json
{
  "plugins": [
    {
      "package": "github:Meowty7/agy-acp-bridge#semver:^0.4.0::path:opencode",
      "options": { "native": true }
    }
  ]
}
```

Recarga OpenCode y selecciona **Antigravity Native** o prueba:

```sh
opencode run -m "antigravity-native/gemini-4-hydrogen#low" "Responde solo OK"
```

El modo nativo funciona sin binario de Go, puerto HTTP ni token del puente. El indicador de
contexto muestra la última ocupación que comunica ACP, incluso si el turno usa varias herramientas.
Consulta [cómo se reutilizan las sesiones, los límites y cómo volver a HTTP](docs/configuration.md#native-opencode-provider-preview).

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

El puente HTTP mantiene un proceso
`agy acp`, da a cada conversación su propia sesión de agy y solo le envía los mensajes que todavía
no ha visto. Las herramientas se ejecutan en OpenCode con sus propios permisos: agy las llama a
través de un relay MCP del puente. Desde v0.3.2 el puente usa ACP lean por defecto, así que agy
solo ofrece al modelo las herramientas de OpenCode, no las suyas. El modo nativo inicia un
proceso `agy acp` por conversación activa. Los detalles están en
[cómo funciona](docs/how-it-works.md).

## Ajustes recomendados de OpenCode

El plugin declara una ventana de 1M de tokens para los modelos Gemini, así que OpenCode no compacta
hasta cerca de 850K y agy compacta antes, hacia 512K. Hasta entonces, cada llamada al modelo vuelve a
leer todo el contexto. Para compactar antes y que cada compactación sea corta, añade esto a
`opencode.json`:

```jsonc
{
  "compaction": {
    "buffer": 750000,
    "background": false
  }
}
```

- `buffer: 750000` compacta los modelos con ventana de 1M hacia los 250K tokens. Los modelos con
  una ventana de 750K o menos lo ignoran y mantienen el valor por defecto de OpenCode.
- `background: false` escribe el resumen cuando toca compactar. Con el puente HTTP, un resumen escrito
  en segundo plano espera igualmente al turno en curso en la misma sesión de agy, y todo lo que pasa
  después de empezarlo se conserva junto a él, así que en nuestras mediciones cada compactación
  recargaba 60–190K tokens en una sesión nueva de agy. Sin resúmenes en segundo plano, OpenCode
  conserva unos 15K tokens recientes.

Los dos ajustes se aplican a todos los modelos de OpenCode. Consulta la
[configuración de compactación](https://opencode.ai/docs/compaction/) de OpenCode.

## Ajustes opcionales

Defínelos en el entorno con el que arranca OpenCode (plugin) o en el del puente (independiente).
De estos ajustes, solo el de telemetría se aplica también al modo nativo.

| Variable | Efecto |
| --- | --- |
| `AGY_PROXY_AGY_TELEMETRY=off` | Inicia `agy` con `--disable-telemetry`: no envía a Google analíticas de trayectoria ni registros de eventos. Los prompts siguen yendo a Google para generar las respuestas. |
| `AGY_PROXY_TOON_TOOLS` | Experimental. Convierte a TOON los resultados aptos de las herramientas del cliente indicadas ([resultados de herramientas](docs/configuration.md#tool-results)). |
| `AGY_PROXY_ACP_LEAN=0` | ACP estándar: agy mantiene sus herramientas y comandos propios. |
| `AGY_PROXY_COMPACT_AT` | Solo ACP estándar: compacta una sesión Gemini entre turnos cuando alcanza ese tamaño, por ejemplo `250K`. En ACP lean agy no ofrece `/compact`; usa la compactación de OpenCode. |
| `AGY_PROXY_BACKEND=print` | Backend independiente anterior (`agy -p`). |

Todos los ajustes están en la [guía de configuración](docs/configuration.md).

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

Ejecuta `go vet ./... && go test -race ./...` y `npm --prefix opencode test`.

## Alcance y términos

Implementa un subconjunto de la API OpenAI Chat Completions (`/v1/chat/completions`, `/v1/models`). Las peticiones sin streaming devuelven texto sin llamadas a herramientas del cliente.

Antigravity y su CLI `agy` pertenecen a su proveedor. Este proyecto independiente no distribuye la CLI ni está afiliado ni respaldado por su proveedor ni por OpenAI.

Las [FAQ de Antigravity](https://antigravity.google/docs/faq#can-i-use-third-party-software-such-as-claude-code-openclaw-or-opencode-with-my-antigravity-account) (en inglés) permiten ejecutar el harness de Antigravity sin modificar a través de sus interfaces compatibles, por ejemplo integrándolo en una interfaz de terceros mediante ACP. No permiten usar las credenciales de Antigravity directamente en software de terceros, reutilizar el harness como «un proxy de modelo en bruto para un bucle de agente externo o un backend de inferencia», ni compartir el acceso entre usuarios, y advierten que las infracciones pueden suspender tu acceso a Antigravity, con posibilidad de apelar y sin afectar al resto de tu cuenta de Google. Para agentes de terceros que llamen a los modelos directamente, recomiendan una clave de API de Gemini. Este puente ejecuta el proceso oficial `agy acp` y no lee sus credenciales, pero las herramientas las ejecuta tu cliente, no `agy`. No afirmamos cómo clasifica el proveedor esta configuración. Eres responsable de usar tu cuenta conforme a sus términos; lee las FAQ antes de usar una suscripción personal a través de cualquier puente.

## Licencia

[MIT](LICENSE)
