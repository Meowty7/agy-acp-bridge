# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-64748B?style=flat-square)](LICENSE)
[![Platforms](https://img.shields.io/badge/platforms-Linux%20%7C%20Windows%20%7C%20macOS-64748B?style=flat-square)](#instalar-el-puente-independiente)

[English](README.md) | **Español**

Usa los modelos de Antigravity en OpenCode a través de tu CLI `agy` con la sesión iniciada.

Este puente en Go conecta la CLI oficial de Antigravity ACP con OpenCode y otros clientes compatibles con OpenAI.

- Con streaming ACP, OpenCode aplica sus propios permisos a las llamadas de herramientas al usar Antigravity.
- Un proceso `agy acp` persistente sirve las conversaciones; cada conversación tiene una sesión ACP que envía solo los mensajes nuevos por turno cuando se puede reutilizar.
- Elige el plugin de OpenCode o un endpoint local compatible con OpenAI mediante ACP. ACP funciona en Linux, Windows y macOS (`amd64` y `arm64`).

Instalación: [plugin de OpenCode](#inicio-rápido-con-opencode) · [puente independiente](#instalar-el-puente-independiente)

## Inicio rápido con OpenCode

Requisitos:

- OpenCode V2 (probado con 2.4.5), `git` en el `PATH` y acceso a GitHub para el comando de instalación `github:`. OpenCode usa Git para instalar el plugin.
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

OpenCode busca nuevas versiones 0.3.x al arrancar y las instala. Para quedarte en una versión
concreta, fija una etiqueta: `github:Meowty7/agy-acp-bridge#v0.3.1::path:opencode`. Para actualizar
una instalación fijada, cambia a la nueva etiqueta. Para migrar una referencia antigua
`::path:npm`, quita esa entrada del plugin y añade la referencia `::path:opencode`.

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
  detiene cuando se para el servidor de OpenCode que lo inició.
- **Reutiliza:** un puente reconocido en `127.0.0.1:8789` tras verificar su token; si la
  verificación falla, la configuración da error. Si otro programa ocupa ese puerto, el plugin
  arranca en un puerto libre de forma predeterminada. Un `port` configurado explícitamente se
  intenta tal cual y da error si otro programa ocupa ese puerto. Consulta [puertos y reutilización](docs/configuration.md#testing-lean-with-the-plugin).
- **No toca:** tu modelo predeterminado ni una entrada `providers.antigravity` existente.

## Instalar el puente independiente

Esta sección instala el puente independiente, para otros clientes o para configurar el proveedor
a mano. No la necesitas para el plugin de OpenCode. La CLI oficial de Antigravity (`agy`) debe
estar en tu `PATH` con la sesión iniciada.

**Go** (Go 1.27 o superior):

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

El binario se instala en `GOBIN` o `GOPATH/bin` (por defecto `~/go/bin`); añade esa carpeta al
`PATH` o ejecuta el binario con su ruta completa.

**npm, pnpm o Bun**, desde el tarball adjunto a cada release en GitHub:

```sh
npm  install -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
pnpm add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
bun  add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
```

El lanzador normalmente requiere Node.js 18 o posterior. Para ejecutarlo sin instalación global,
usa `npx` o `pnpm dlx` con la URL del tarball, o Bun con
`bunx --bun -p @meowty7/agy-acp-bridge@<url> agy-acp-bridge` (probado con el tarball v0.3.1).
La forma original `bunx -p <url> agy-acp-bridge` también funciona.

El paquete es un lanzador pequeño sin scripts de instalación (`postinstall`). En la primera ejecución descarga el binario para tu sistema operativo y arquitectura desde la misma release, verifica su checksum en `SHA256SUMS` y lo guarda en caché en `~/.cache/agy-acp-bridge/<version>/` (o `%LOCALAPPDATA%\agy-acp-bridge\<version>\` en Windows). Detalles: [opencode/README.md](opencode/README.md).

**Binario precompilado**: Descargar un binario precompilado no requiere Git. Obtén el binario para tu plataforma (`linux`, `windows` o `darwin`, `amd64` o `arm64`) y `SHA256SUMS` desde la [página de releases](https://github.com/Meowty7/agy-acp-bridge/releases), y verifica su checksum. Desde v0.3.1 también puedes confirmar dónde se compiló con `gh attestation verify <archivo> --repo Meowty7/agy-acp-bridge`.
Ejecuta el archivo descargado por su nombre (en Unix, `chmod +x <archivo>` y `./<archivo>`;
en PowerShell, `.\<archivo>.exe`) o colócalo en el `PATH` con el nombre `agy-acp-bridge`.

## Inicio rápido del puente independiente

El modo independiente arranca en `print` (heredado) salvo que elijas ACP; define `AGY_PROXY_BACKEND=acp` para usar ACP.

**Linux / macOS:**

```sh
AGY_PROXY_BACKEND=acp AGY_PROXY_PORT=8789 agy-acp-bridge
```

**Windows (PowerShell):**

```powershell
$env:AGY_PROXY_BACKEND="acp"; $env:AGY_PROXY_PORT="8789"; agy-acp-bridge
```

El puente escucha en `127.0.0.1` y genera un token bearer local en `${XDG_CONFIG_HOME:-~/.config}/agy-proxy/token` (`%USERPROFILE%\.config\agy-proxy\token` en Windows) al arrancar por primera vez. Ese token solo protege la API HTTP local; no es una credencial del proveedor.

Desde otra terminal Linux/macOS, envía una petición de prueba:

```sh
curl http://127.0.0.1:8789/v1/chat/completions \
  -H "Authorization: Bearer $(cat "${XDG_CONFIG_HOME:-$HOME/.config}/agy-proxy/token")" \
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

Elige `antigravity/gemini-4-neon#high` para esfuerzo alto, por ejemplo. Sin una variante seleccionada, OpenCode usa el `modelID` configurado (`medium` en este ejemplo de Neon). Los IDs que el puente no reconoce usan el modelo predeterminado. Para establecer Neon como modelo predeterminado, ejecuta `agy-acp-bridge opencode-config --set-default` y copia también el campo `model` en el nivel superior.

Si tus agentes o comandos guardados usan selectores antiguos con el esfuerzo como sufijo, cambia, por ejemplo, `antigravity/gemini-4-neon-high` por `antigravity/gemini-4-neon#high`.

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

## Cómo funciona

Con ACP y streaming, OpenCode u otro cliente de Chat Completions recibe `tool_calls`, aplica sus propios permisos, ejecuta las herramientas aprobadas y devuelve los resultados. `agy` gestiona el acceso al modelo y el inicio de sesión; el token bearer del puente solo protege la API HTTP local.

```text
Cliente ── POST /v1/chat/completions ──► puente ── ACP por stdio ──► agy acp ──► modelo
   ▲                                       ▲                             │
   │                                       └── POST /mcp ◄── relé ◄──────┘  (tool calls)
   └──── tool_calls en stream ─────────────┘
```

- Un proceso persistente de `agy acp` se comparte entre conversaciones; cuando se puede reutilizar la sesión, solo se envían los mensajes nuevos de cada turno.
- Las herramientas del cliente llegan al modelo como MCP; las herramientas nativas de `agy` se deniegan de forma predeterminada.
- Los resultados grandes se recortan para respetar el límite inline de `agy`, pero el texto completo sigue disponible.
- Los catálogos de skills y MCP de OpenCode se acortan antes de llegar a `agy`; los streams envían señales SSE (*keep-alive*) durante turnos largos.

> [!NOTE]
> El **modo ACP** (`AGY_PROXY_BACKEND=acp`, recomendado) funciona en Linux, Windows y macOS (`amd64` y `arm64`). El modo heredado `print` depende de `ss` en Linux para enrutar herramientas.

Para personalizar el estilo de respuesta, define `AGY_PROXY_STYLE` antes de arrancar el puente;
se ignora si está vacío o solo contiene espacios. `AGY_PROXY_CAVEMAN=0` desactiva el estilo y tiene
prioridad. Estos ajustes solo cambian la presentación de las respuestas, no las instrucciones de
herramientas. Un puente iniciado por el plugin hereda el entorno de OpenCode; si se reutiliza uno,
configura el entorno del servicio que lo inicia. `AGY_PROXY_CAVEMAN=0` funciona en v0.3.1;
`AGY_PROXY_STYLE` requiere compilar el código fuente actual.

Las compilaciones del código fuente actual usan ACP lean de forma predeterminada cuando
`AGY_PROXY_ACP_BUILTINS=deny` (el valor predeterminado) y `AGY_PROXY_ACP_LEAN` no está definido o
está vacío. Lean inicia `agy` con un agente mínimo en un directorio temporal y desactiva las
personalizaciones y herramientas nativas, pero conserva las instrucciones del cliente y las
herramientas MCP. Define `AGY_PROXY_ACP_LEAN=0` para forzar ACP estándar o `=1` para forzar lean.
Con `AGY_PROXY_ACP_BUILTINS=allow`, si `AGY_PROXY_ACP_LEAN` no está definido o está vacío se usa
ACP estándar automáticamente; forzar lean con `=1` en esa configuración da error. Los binarios
empaquetados de v0.3.1 no incluyen lean; solo está disponible al compilar el código fuente actual.
El backend independiente sigue usando `print` de forma predeterminada; el plugin de OpenCode sigue
seleccionando ACP.

El lanzador del plugin v0.3.1 descarga el puente v0.3.1 aunque instales el plugin desde el código
fuente. Para probar lean, compila el puente con `go install ./cmd/agy-acp-bridge` desde un checkout
y define `AGY_ACP_BRIDGE_BIN` con su ruta absoluta en el entorno con el que se inicia el servidor de
OpenCode. Un servidor que ya está ejecutándose no hereda variables que definas después en la
terminal. Para probar con un puente aparte, configura un `port` libre en el plugin o asegúrate de
que no haya un puente existente; consulta el [ejemplo de puerto del plugin](docs/configuration.md#testing-lean-with-the-plugin).
`opencode --standalone` por sí solo no evita que se reutilice un puente en el puerto configurado
(8789 de forma predeterminada).

TOON es experimental y permanece desactivado salvo que `AGY_PROXY_TOON_TOOLS` liste nombres exactos
de herramientas del cliente aptas, separados por comas, que devuelvan tablas JSON planas, por ejemplo
`AGY_PROXY_TOON_TOOLS=lookup_records` (nombre ficticio). Solo se aplica a los resultados de esas
herramientas durante ACP en vivo, no al backend `print`, y no se configura por modelo. Requiere
código fuente que incluya TOON; v0.3.1 no lo incluye. Consulta la
[configuración](docs/configuration.md#tool-results) y los
[benchmarks experimentales de TOON](docs/benchmarks.md#experimental-toon-tool-results); el uso de
caché varió entre modelos.

Si lo instalaste solo para un proyecto, quita la entrada del plugin de su `opencode.json`.
Para desinstalarlo globalmente, ejecuta `opencode plugin remove` con la misma cadena que instalaste, por
ejemplo `opencode plugin remove "github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"`.
La limpieza de cachés es opcional; no la hagas si el puente independiente las usa:

- los binarios de `${AGY_ACP_BRIDGE_CACHE:-${XDG_CACHE_HOME:-~/.cache}/agy-acp-bridge/}` (o
  `%LOCALAPPDATA%\agy-acp-bridge\` en Windows);
- los archivos de trabajo de `${XDG_CACHE_HOME:-~/.cache}/agy-proxy/` (o
  `%USERPROFILE%\.cache\agy-proxy\` en Windows). Consulta
  [las rutas y opciones de caché](docs/configuration.md#npm-launcher).

El puente que arranca el plugin usa un token temporal y no escribe ningún archivo de token.
`~/.config/agy-proxy/token` solo existe si también ejecutaste el puente independiente.

## Rendimiento

OpenCode 2.4.5 con el puente (perfil limpio, ACP lean, puente compilado desde
`main`) frente a `agy` directamente. En ambos casos se usó agy 1.5.25 y
`gemini-4-neon-medium`, con los mismos prompts y la misma instantánea del repositorio.
OpenCode usó un proveedor configurado manualmente, sin el plugin; el puente ACP
ya estaba precalentado, así que la comparación no mide el arranque en frío.

| Tarea | Configuración | Tiempo total | Tokens totales |
| --- | --- | ---: | ---: |
| Exploración de varios archivos | OpenCode + puente (ACP lean) | 55,6 s | 99 285 |
| Exploración de varios archivos | CLI `agy` | 64,1 s | 249 171 |
| Edición corta | OpenCode + puente (ACP lean) | 22,8 s | 29 266 |
| Edición corta | CLI `agy` | 24,2 s | 43 300 |

Cada fila muestra la mediana de tres ejecuciones; las 12 ejecuciones pasaron
todas las comprobaciones. Los tokens totales incluyen las lecturas de caché.
Consulta la [metodología, el desglose de tokens y la variación entre
ejecuciones](docs/benchmarks.md#clean-profile-baseline). La
[comparación sintética de lean](docs/benchmarks.md#lean-acp-mode) es una prueba aparte.

En Linux x86-64, el proceso del puente Go usó **unos 10 MiB de RAM (RSS)** en
reposo tras una respuesta corta con ACP lean, compilado desde `35adfda`. Las
[mediciones de memoria](docs/benchmarks.md#memory-footprint) incluyen el proceso
separado `agy acp`, la comparación con la CLI interactiva y el plugin opcional de OpenCode.

Estos benchmarks son mediciones de referencia para la configuración probada.
Puedes compartir sugerencias, correcciones y resultados propios en
[GitHub Issues](https://github.com/Meowty7/agy-acp-bridge/issues).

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
