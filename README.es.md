# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-Linux%20%7C%20Windows%20%7C%20macOS-64748B?style=flat-square)](#instalación)

[English](README.md) | **Español**

Un puente en Go compatible con la API de OpenAI para la CLI oficial de Antigravity ACP, con herramientas MCP del lado del cliente.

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
- Los catálogos de skills y MCP de OpenCode se acortan antes de llegar a `agy`. En el benchmark de edición corta esto ahorró unos 12k tokens de entrada sin caché por tarea.
- Los streams envían señales SSE (*keep-alive*) durante turnos largos.

> [!NOTE]
> El **modo ACP** (`AGY_PROXY_BACKEND=acp`, recomendado) soporta **Linux, Windows y macOS** (`amd64` y `arm64`).
> El modo heredado `print` depende de `ss` en Linux para enrutar herramientas.

## Instalación

También necesitas la CLI oficial de Antigravity (`agy`), autenticada, en tu `PATH`.

**Go** (Go 1.27 o superior):

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

**npm, pnpm o Bun**, desde el tarball adjunto a cada release en GitHub:

```sh
npm  install -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
pnpm add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
bun  add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
```

El paquete es un lanzador pequeño sin scripts de instalación (`postinstall`). En la primera ejecución descarga el binario para tu sistema operativo y arquitectura desde la misma release, verifica su checksum en `SHA256SUMS` y lo guarda en caché en `~/.cache/agy-acp-bridge/<version>/` (o `%LOCALAPPDATA%\agy-acp-bridge\<version>\` en Windows). Detalles: [npm/README.md](npm/README.md).

**Binario precompilado**: descarga el binario para tu plataforma (`linux`, `windows` o `darwin`, `amd64` o `arm64`) y `SHA256SUMS` desde la [página de releases](https://github.com/Meowty7/agy-acp-bridge/releases), y verifica su checksum.

## Inicio rápido

**Linux / macOS:**

```sh
AGY_PROXY_BACKEND=acp AGY_PROXY_PORT=8789 agy-acp-bridge
```

**Windows (PowerShell):**

```powershell
$env:AGY_PROXY_BACKEND="acp"; $env:AGY_PROXY_PORT="8789"; agy-acp-bridge
```

El puente escucha en `127.0.0.1` y genera un token bearer local en `${XDG_CONFIG_HOME:-~/.config}/agy-proxy/token` al arrancar por primera vez. Ese token solo protege la API HTTP local; no es una credencial del proveedor.

```sh
curl http://127.0.0.1:8789/v1/chat/completions \
  -H "Authorization: Bearer $(cat ~/.config/agy-proxy/token)" \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemini-4-neon-medium","messages":[{"role":"user","content":"Reply with OK"}]}'
```

### OpenCode

**Opción 1: Plugin de OpenCode V2**

OpenCode usa Git para instalar el plugin desde GitHub. Asegúrate de tener `git` en tu `PATH`.
Añade el paquete en `plugins` dentro del `opencode.json` de tu proyecto (o en `~/.config/opencode/opencode.json`):

```jsonc
{
  "$schema": "https://opencode.ai/config.json",
  "plugins": [
    "github:Meowty7/agy-acp-bridge#v0.3.0::path:npm"
  ]
}
```

OpenCode registra el proveedor `antigravity` con ocho familias de modelos y sus variantes de
esfuerzo. Si ya hay un puente ACP (v0.3.0 o posterior) en `127.0.0.1:8789`, lo reutiliza cuando
comprueba que el puente tiene el token local. Si no hay un puente activo, el plugin descarga, verifica y arranca el binario
Go automáticamente. En Windows no hace falta instalar un `.exe` a mano.
El plugin conserva el modelo predeterminado y cualquier entrada `providers.antigravity` que ya
hayas configurado. Sigue siendo necesario tener la CLI `agy` autenticada.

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

Asegúrate de que el `PATH` del servicio incluya `agy`. Ejecuta un solo puente ACP por perfil de `agy`.

## Rendimiento

En un perfil limpio de OpenCode, el puente completó una tarea de exploración multi-archivo en **57,4 s** frente a **72,8 s** con `agy` CLI. En una edición corta, la CLI usó menos tokens (**43,9k** frente a **68,3k**), con tiempos similares. Ambas vías pasaron todas las comprobaciones en tres ejecuciones por tarea. Consulta [docs/benchmarks.md](docs/benchmarks.md#clean-profile-baseline) para el desglose de tokens, metodología y límites.

## Documentación

| Documento | Contenido |
| --- | --- |
| [docs/configuration.md](docs/configuration.md) | Todas las variables de entorno y sus valores por defecto |
| [docs/how-it-works.md](docs/how-it-works.md) | Sesiones, relé de herramientas, política de permisos, recorte de resultados y de prompt |
| [docs/benchmarks.md](docs/benchmarks.md) | Tiempos y tokens medidos frente a la CLI directa, metodología y límites |

## Desarrollo

```sh
go vet ./... && go test -race ./...   # offline: agy simulado, loopback, sin cuenta
node --test npm/test/launcher.test.js # lanzador npm/pnpm/Bun
scripts/release-assets.sh 0.3.0 dist  # binarios Linux/Windows/macOS, SHA256SUMS, tarball npm
```

## Alcance y términos

Implementa un subconjunto de la API OpenAI Chat Completions (`/v1/chat/completions`, `/v1/models`). Las peticiones sin streaming devuelven texto sin llamadas a herramientas del cliente.

Antigravity y su CLI `agy` pertenecen a su proveedor. Este proyecto independiente no distribuye la CLI ni está afiliado ni respaldado por su proveedor ni por OpenAI. Eres responsable de usar tu cuenta conforme a los términos del proveedor; revisa las [FAQ de Antigravity](https://antigravity.google/docs/faq) sobre harnesses de terceros antes de usar una suscripción personal a través de cualquier puente.

## Licencia

Aún no se ha elegido una licencia. Hasta que se añada una, aplican las reglas de derechos de autor por defecto.
