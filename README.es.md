# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-64748B?style=flat-square)](LICENSE)
[![Platforms](https://img.shields.io/badge/platforms-Linux%20%7C%20Windows%20%7C%20macOS-64748B?style=flat-square)](#instalar-el-puente-independiente)

[English](README.md) | **Español**

Usa los modelos de Antigravity en OpenCode a través de tu CLI `agy` con la sesión iniciada.

Es un puente en Go compatible con la API de OpenAI para la CLI oficial de Antigravity ACP, con herramientas MCP del lado del cliente.

En modo ACP y con streaming, OpenCode u otro cliente de Chat Completions recibe `tool_calls`,
aplica sus propios permisos, ejecuta las herramientas aprobadas y devuelve los resultados.
`agy` gestiona el acceso al modelo y el inicio de sesión. El token bearer del puente solo protege la API HTTP local.

```text
Cliente ── POST /v1/chat/completions ──► puente ── ACP por stdio ──► agy acp ──► modelo
   ▲                                       ▲                             │
   │                                       └── POST /mcp ◄── relé ◄──────┘  (tool calls)
   └──── tool_calls en stream ─────────────┘
```

- Un único proceso persistente de `agy acp` compartido entre conversaciones; solo se envían los mensajes nuevos en cada turno.
- Las herramientas del cliente llegan al modelo como herramientas MCP; las herramientas nativas de `agy` se deniegan por defecto.
- Los resultados grandes se recortan para mantenerse bajo el límite inline de `agy`; el texto completo sigue disponible para lectura.
- Los catálogos de skills y MCP de OpenCode se acortan antes de llegar a `agy`.
- Los streams envían señales SSE (*keep-alive*) durante turnos largos.

> [!NOTE]
> El **modo ACP** (`AGY_PROXY_BACKEND=acp`, recomendado) soporta **Linux, Windows y macOS** (`amd64` y `arm64`).
> El modo heredado `print` depende de `ss` en Linux para enrutar herramientas.

## Inicio rápido con OpenCode

El proveedor puede suspender el acceso a Antigravity por usos que sus términos prohíben, y este
proyecto no puede garantizar cómo clasifica esta configuración. Lee
[Alcance y términos](#alcance-y-términos) antes de usar una suscripción personal.

Requisitos:

- OpenCode V2 (probado con 2.4.5) y `git` en el `PATH`. OpenCode usa Git para instalar el plugin.
- La [CLI oficial de Antigravity](https://antigravity.google/docs/install) (`agy`, probada con
  1.5.25), con la sesión iniciada y en el `PATH`. Con la sesión iniciada, `agy usage` muestra tu cuota.

```sh
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"
```

El comando funciona igual en Bash, zsh, PowerShell y `cmd.exe`, y añade el plugin a tu
configuración global de OpenCode. En esa cadena, `#semver:^0.3.1` instala la versión 0.3.x más
reciente y `::path:opencode` indica la carpeta del repositorio que contiene el plugin. OpenCode
instala el plugin por su cuenta, uses el gestor de paquetes que uses. No necesitas Node.js ni la
instalación independiente de más abajo.

El rango `^0.3.1` se actualiza solo a versiones 0.3.x más recientes. Para revisar cada versión
antes de ejecutarla, fija una etiqueta: `github:Meowty7/agy-acp-bridge#v0.3.1::path:opencode`.

Para activarlo solo en un proyecto, añade la misma cadena al `opencode.json` de ese proyecto:

```jsonc
{
  "$schema": "https://opencode.ai/config.json",
  "plugins": ["github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"]
}
```

Después abre `/models` y escribe `Antigravity`. Deberías ver ocho familias de modelos, cada una
con sus variantes de esfuerzo (`low`, `medium`, `high` y `xhigh`, según el modelo). La captura
muestra las tres familias Gemini:

![Selector /models de OpenCode filtrado a Gemini 4 Neon, Carbon y Hydrogen de Antigravity](docs/images/opencode-model-picker.png)

Qué hace el plugin:

- **Descarga:** la primera vez, el binario del puente para tu plataforma desde la release de
  GitHub correspondiente. Necesita acceso a GitHub. En Windows no tienes que instalar ningún `.exe`.
- **Verifica:** el binario con el `SHA256SUMS` de esa release. Eso detecta una descarga dañada,
  no una release comprometida. Desde v0.3.1, cada archivo de la release tiene además una
  atestación de procedencia de GitHub, que indica que lo compiló el flujo de releases de este
  repositorio a partir de una etiqueta. El plugin no la comprueba; puedes hacerlo tú con
  `gh attestation verify <archivo> --repo Meowty7/agy-acp-bridge`.
- **Ejecuta:** el puente en `127.0.0.1` en modo ACP, sin variables de entorno que definir, y lo
  detiene al cerrar OpenCode.
- **Reutiliza:** un puente v0.3.0 o posterior que ya esté en `127.0.0.1:8789` con tu token local.
  Si otro programa ocupa ese puerto, el plugin arranca su propio puente en un puerto libre.
- **No toca:** tu modelo predeterminado ni una entrada `providers.antigravity` existente.

Consulta [Actualizaciones](#actualizaciones) para ver cómo llegan las nuevas versiones.

Para desinstalarlo, ejecuta `opencode plugin remove` con la misma cadena que instalaste, por
ejemplo `opencode plugin remove "github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"`.
Después borra:

- los binarios descargados en `~/.cache/agy-acp-bridge/` (`%LOCALAPPDATA%\agy-acp-bridge\` en
  Windows);
- los archivos de trabajo del puente en `~/.cache/agy-proxy/` (`%USERPROFILE%\.cache\agy-proxy\`
  en Windows). `agy-proxy` es el nombre interno que usa el puente para sus archivos y sus
  variables `AGY_PROXY_*`.

El puente que arranca el plugin usa un token temporal y no escribe ningún archivo de token.
`~/.config/agy-proxy/token` solo existe si también ejecutaste el puente independiente.

## Rendimiento

OpenCode con el puente (perfil limpio) frente a `agy` directamente. En ambos
casos se usó agy 1.5.25 y `gemini-4-neon-medium`, con los mismos prompts y la
misma versión del repositorio.

| Tarea | Configuración | Tiempo total | Tokens totales |
| --- | --- | ---: | ---: |
| Exploración de varios archivos | OpenCode + puente | 57,4 s | 180,1 mil |
| Exploración de varios archivos | CLI `agy` | 72,8 s | 239,9 mil |
| Edición corta | OpenCode + puente | 22,8 s | 68,3 mil |
| Edición corta | CLI `agy` | 20,8 s | 43,9 mil |

Cada fila muestra la mediana de tres ejecuciones. Ambas configuraciones pasaron
todas las comprobaciones. Los tokens totales incluyen las lecturas de caché.
Consulta la [metodología, el desglose de tokens y la variación entre
ejecuciones](docs/benchmarks.md#clean-profile-baseline).

En Linux x86-64, el proceso del puente Go usó **unos 9 MiB de RAM (RSS)** en
reposo tras una respuesta corta. Las [mediciones de memoria](docs/benchmarks.md#memory-footprint)
incluyen el proceso separado `agy acp`, la comparación con la CLI interactiva
y el plugin opcional de OpenCode.

Estos benchmarks son mediciones de referencia para la configuración probada.
Puedes compartir sugerencias, correcciones y resultados propios en
[GitHub Issues](https://github.com/Meowty7/agy-acp-bridge/issues).

## Instalar el puente independiente

Esta sección instala el puente independiente, para otros clientes o para configurar el proveedor
a mano. No la necesitas para el plugin de OpenCode. La CLI oficial de Antigravity (`agy`) debe
estar en tu `PATH` con la sesión iniciada.

**Go** (Go 1.27 o superior):

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

**npm, pnpm o Bun**, desde el tarball adjunto a cada release en GitHub:

```sh
npm  install -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
pnpm add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
bun  add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
```

Para ejecutarlo sin instalación global, pasa la misma URL a `npx`, `pnpm dlx` o
`bunx -p <url> agy-acp-bridge`, seguida de los argumentos del puente.

El paquete es un lanzador pequeño sin scripts de instalación (`postinstall`). En la primera ejecución descarga el binario para tu sistema operativo y arquitectura desde la misma release, verifica su checksum en `SHA256SUMS` y lo guarda en caché en `~/.cache/agy-acp-bridge/<version>/` (o `%LOCALAPPDATA%\agy-acp-bridge\<version>\` en Windows). Detalles: [opencode/README.md](opencode/README.md).

**Binario precompilado**: descarga el binario para tu plataforma (`linux`, `windows` o `darwin`, `amd64` o `arm64`) y `SHA256SUMS` desde la [página de releases](https://github.com/Meowty7/agy-acp-bridge/releases), y verifica su checksum. Desde v0.3.1 también puedes confirmar dónde se compiló con `gh attestation verify <archivo> --repo Meowty7/agy-acp-bridge`.

## Inicio rápido del puente independiente

El backend predeterminado es el modo heredado `print`, así que define `AGY_PROXY_BACKEND=acp`.

**Linux / macOS:**

```sh
AGY_PROXY_BACKEND=acp AGY_PROXY_PORT=8789 agy-acp-bridge
```

**Windows (PowerShell):**

```powershell
$env:AGY_PROXY_BACKEND="acp"; $env:AGY_PROXY_PORT="8789"; agy-acp-bridge
```

El puente escucha en `127.0.0.1` y genera un token bearer local en `${XDG_CONFIG_HOME:-~/.config}/agy-proxy/token` (`%USERPROFILE%\.config\agy-proxy\token` en Windows) al arrancar por primera vez. Ese token solo protege la API HTTP local; no es una credencial del proveedor.

```sh
curl http://127.0.0.1:8789/v1/chat/completions \
  -H "Authorization: Bearer $(cat ~/.config/agy-proxy/token)" \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemini-4-neon-medium","messages":[{"role":"user","content":"Reply with OK"}]}'
```

### OpenCode

**Opción 1: Plugin de OpenCode V2.** Consulta [Inicio rápido con OpenCode](#inicio-rápido-con-opencode).

**Opción 2: Puente independiente + configuración manual**

Genera la configuración del proveedor para OpenCode V2:

```sh
agy-acp-bridge opencode-config
```

Combina `providers.antigravity` de la salida en el `opencode.json` o `opencode.jsonc` de tu proyecto, o en `~/.config/opencode/opencode.json` para acceso global (`$XDG_CONFIG_HOME/opencode/` si está definido). El comando solo imprime JSON; no lee tu token, no edita archivos ni inicia servicios. Usa `--port` o `--token-file` si tu puente usa otro puerto o ruta de token.

El catálogo generado incluye una sola entrada por familia de modelo, con variantes de esfuerzo (`low`, `medium`, `high`, `xhigh` según el modelo). Por ejemplo:

```jsonc
{
  "providers": {
    "antigravity": {
      "name": "Antigravity",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "baseURL": "http://127.0.0.1:8789/v1",
        "apiKey": "{file:~/.config/agy-proxy/token}"
      },
      "models": {
        "gemini-4-neon": {
          "name": "Gemini 4 Neon",
          "modelID": "gemini-4-neon-medium",
          "capabilities": {
            "tools": true,
            "input": ["text", "image"],
            "output": ["text"],
            "reasoning": { "supported": true, "effort": ["low", "medium", "high", "xhigh"] }
          },
          "limit": { "context": 1000000, "output": 65536 }
        }
      }
    }
  }
}
```

Elige `antigravity/gemini-4-neon#high` para esfuerzo alto, por ejemplo. Sin variante, OpenCode usa `medium`. Para establecer Neon como modelo predeterminado, ejecuta `agy-acp-bridge opencode-config --set-default` y copia también el campo `model` en el nivel superior.

### Servicio systemd de usuario (Linux)

```ini
[Unit]
Description=agy-acp-bridge (ACP mode)

[Service]
Environment=AGY_PROXY_BACKEND=acp
Environment=AGY_PROXY_PORT=8789
ExecStart=%h/go/bin/agy-acp-bridge
Restart=always

[Install]
WantedBy=default.target
```

`ExecStart` supone una instalación con `go install`; ajusta la ruta si instalaste de otra forma. Asegúrate de que el `PATH` del servicio incluya `agy`. Ejecuta un solo puente ACP por perfil de `agy`.

## Actualizaciones

Las notas de cada versión están en la [página de releases](https://github.com/Meowty7/agy-acp-bridge/releases).

- **Plugin de OpenCode con `#semver:^0.3.1`**: OpenCode busca una etiqueta 0.3.x más reciente
  al arrancar y cada 24 horas, la instala y recarga el plugin. El plugin nuevo descarga y
  verifica el binario del puente de la misma versión. Para una versión menor posterior, como
  0.4.x, cambia el rango tú mismo; sigue las releases del repositorio para enterarte. Ten en
  cuenta que así se ejecuta código nuevo sin que lo revises antes.
- **Plugin de OpenCode fijado a una etiqueta**, como `#v0.3.1`: OpenCode conserva esa versión y
  `opencode plugin check` no avisa de etiquetas más recientes. Cambia la etiqueta para actualizar. Fija una etiqueta si quieres revisar cada release antes de
  ejecutarla.
- **Instalado con `#v0.3.0::path:npm`**: esa versión sigue funcionando. Desde v0.3.1 la
  carpeta del plugin es `opencode`, así que ejecuta `opencode plugin remove "github:Meowty7/agy-acp-bridge#v0.3.0::path:npm"`
  y después el comando de [Inicio rápido con OpenCode](#inicio-rápido-con-opencode).
- **Servicio del puente en el puerto 8789**: el plugin solo reutiliza puentes v0.3.0 o
  posteriores. Si hay uno anterior en ese puerto, el plugin no carga y muestra
  `Cannot verify the ACP bridge`. Actualiza o detén ese servicio.
- **npm, pnpm o Bun**: instala la URL del tarball de la nueva release.
- **Go**: vuelve a ejecutar `go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest`.

## Documentación

| Documento | Contenido |
| --- | --- |
| [docs/configuration.md](docs/configuration.md) | Todas las variables de entorno y sus valores por defecto |
| [docs/how-it-works.md](docs/how-it-works.md) | Sesiones, relé de herramientas, política de permisos, recorte de resultados y de prompt |
| [docs/benchmarks.md](docs/benchmarks.md) | Tiempos y tokens medidos frente a la CLI directa, metodología y límites |

## Desarrollo

```sh
go vet ./... && go test -race ./...   # offline: agy simulado, loopback, sin cuenta
node --test opencode/test/launcher.test.js # lanzador npm/pnpm/Bun
scripts/release-assets.sh 0.3.1 dist  # binarios Linux/Windows/macOS, SHA256SUMS, tarball npm
```

## Alcance y términos

Implementa un subconjunto de la API OpenAI Chat Completions (`/v1/chat/completions`, `/v1/models`). Las peticiones sin streaming devuelven texto sin llamadas a herramientas del cliente.

Antigravity y su CLI `agy` pertenecen a su proveedor. Este proyecto independiente no distribuye la CLI ni está afiliado ni respaldado por su proveedor ni por OpenAI.

Las [FAQ de Antigravity](https://antigravity.google/docs/faq#can-i-use-third-party-software-such-as-claude-code-openclaw-or-opencode-with-my-antigravity-account) (en inglés) permiten ejecutar el harness de Antigravity sin modificar a través de sus interfaces compatibles, por ejemplo integrándolo en una interfaz de terceros mediante ACP. No permiten usar las credenciales de Antigravity directamente en software de terceros, reutilizar el harness como «un proxy de modelo en bruto para un bucle de agente externo o un backend de inferencia», ni compartir el acceso entre usuarios, y advierten que las infracciones pueden suspender tu acceso a Antigravity, con posibilidad de apelar y sin afectar al resto de tu cuenta de Google. Para agentes de terceros que llamen a los modelos directamente, recomiendan una clave de API de Gemini. Este puente ejecuta el proceso oficial `agy acp` y no lee sus credenciales, pero las herramientas las ejecuta tu cliente, no `agy`. No afirmamos cómo clasifica el proveedor esta configuración. Eres responsable de usar tu cuenta conforme a sus términos; lee las FAQ antes de usar una suscripción personal a través de cualquier puente.

## Licencia

[MIT](LICENSE)
