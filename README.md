# yanote - Editor Markdown Portable

Un editor de notas Markdown de escritorio **portable**, con pestañas múltiples (estilo **Orca**), editor enriquecido con **@mdxeditor/editor**, diseño basado en **shadcn/ui**, lectura en voz alta y terminal integrada.

---

## ⬇️ Descargar

**[Página de yanote](https://aalfaray.github.io/yanote/)** · **[Última versión (.exe)](https://github.com/aalfaray/yanote/releases/latest)**

- **Instalador** (`yanote-Setup-x.y.z.exe`): recomendado. Se instala solo para tu usuario y **nunca pide permisos de administrador**. Se actualiza solo: cuando hay una versión nueva, la app te pregunta y, si aceptas, la descarga, la instala y se reinicia.
- **Abrir con yanote**: el instalador añade esta opción al clic derecho del Explorador en carpetas, en el fondo de una carpeta y en archivos `.md`. Una carpeta pasa a ser la carpeta de trabajo y abre un chat de Claude en ella; un `.md` se abre en una pestaña. Si yanote ya está abierto, se usa esa misma ventana.
- **Portable** (`yanote-Portable-x.y.z.exe`): un solo `.exe` de ~17 MB, sin instalar; guarda sus datos en una carpeta `data` junto a él. Te avisa de las versiones nuevas y abre la página de descarga. El chat con Codex usa el `codex` que tengas instalado.

> Windows puede mostrar "Windows protegió su PC" porque la app no está firmada digitalmente: pulsa *Más información → Ejecutar de todas formas*.
> El chat usa tu [Claude Code](https://claude.com/claude-code) instalado (`claude` en el PATH o en `%USERPROFILE%\.local\bin`), hablando con él por su protocolo `stream-json`. La primera vez que uses el chat, pulsa **Iniciar sesión**: se abre `claude auth login`, el inicio de sesión oficial de Claude Code, con tu cuenta de Claude o tu API key. yanote no ve tus credenciales y el uso se factura a tu propia cuenta.

## ✨ Características Principales

**Chat con Codex:** abre el menú de `+ NUEVA` y elige **Chat con Codex**. El instalador incluye el ejecutable oficial de Codex (`codex exec --experimental-json`, lo mismo que usa su SDK). Usa **Iniciar sesión en Codex** para autenticarte mediante el acceso oficial; si ya usas Codex, se conserva su sesión local. Puedes adjuntar imágenes, elegir modelos disponibles en la caché de Codex, cambiar el esfuerzo de razonamiento, detener una respuesta y retomar conversaciones después de reiniciar. Todos los chats (Claude, Codex y Antigravity) empiezan en **Acceso total**: el agente trabaja sin pedirte permiso (en Antigravity, su modo **Auto**). Puedes bajarlo en cada chat: en Codex, **Solo lectura** o **Editar carpeta**. Las operaciones que excedan el modo elegido fallan sin ampliar permisos automáticamente.

1. **Interfaz basada en shadcn/ui**
   - Paleta neutra en modo claro y colores del tema **One Dark** (VS Code) en modo oscuro, bordes finos, sombras suaves y esquinas redondeadas.
   - Controles con estados de foco y selección consistentes para usar el ratón o el teclado.
   - Barra de título personalizada sin marcos (Frameless window) perfectamente integrada.

2. **Resolución Compacta y Redimensionable**
   - Resolución inicial pequeña tipo bloc de notas flotante (`520 x 680 px`).
   - El usuario puede redimensionar libremente la ventana arrastrando sus bordes o maximizarla con el control superior.

3. **Pestañas de Markdown Múltiples (Inspirado en Orca)**
   - Permite abrir múltiples notas markdown en pestañas simultáneas.
   - Cada pestaña mantiene su propio documento independiente.
   - Botón `+ NUEVA` para crear notas rápidas tipo scratchpad (`scratch-1.md`, etc.).
   - Doble clic en cualquier pestaña para renombrar la nota (agrega `.md` automáticamente).
   - Indicador de cambios sin guardar (círculo rojo de dirty state).
   - Cierre de pestañas con alerta protectora ante cambios sin guardar.
   - Explorador de notas integrado para abrir notas existentes de la carpeta de notas.

4. **Editor Enriquecido con `@mdxeditor/editor`**
   - Encabezados (H1 - H6), negrita, cursiva, subrayado, código en línea.
   - Listas ordenadas y desordenadas.
   - Tablas interactivas y bloques de código con syntax highlighting (JS, TS, HTML, CSS, Python, Bash, SQL, etc.).
   - Alternancia instantánea entre modo visual enriquecido (WYSIWYG) y modo código fuente Markdown (Source mode) con el botón de alternancia.

5. **Lectura en Voz Alta**
   - Botón 🔊 en la barra de herramientas: leer todo, la selección, el párrafo actual o desde el cursor hasta el final.
   - Barra de reproducción con pausa, párrafo anterior/siguiente, velocidad y resaltado del párrafo que se lee.
   - Usa las voces del sistema (preferencia por español) con respaldo nativo de Windows (System.Speech).

6. **Portabilidad Total**
   - La aplicación detecta carpetas portables (`portable-data` o carpeta ejecutable) para almacenar todas las notas y configuración localmente.
   - Permite cambiar la carpeta de notas en cualquier momento desde los Ajustes.
   - Empaquetable como ejecutable único Windows (`.exe` portable) que no requiere instalación.

---

## 🚀 Inicio Rápido

### Requisitos
- Node.js 24
- Go 1.27 y la CLI de Wails: `go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.1`
- WebView2 (viene con Windows 10/11)
- Para empaquetar: NSIS (`makensis`)

La app es un backend en **Go** (carpeta `internal/`, una capa por servicio) con la ventana de **Wails** (WebView2) y la interfaz en **React** (`src/`). La página habla con Go a través de `window.yanoteAPI` (`src/lib/desktopBridge.ts`), que llama a los canales de `channels.go`.

### Instalación de dependencias
```bash
npm install
```

### Ejecutar en Desarrollo (Go + React)
```bash
npm run dev:app
```
Abre la ventana con recarga en caliente de la interfaz; la misma app también responde en `http://localhost:34115` desde el navegador.

---

## 🧪 Suite de Pruebas (20% Happy Path / 80% Pruebas Destructivas y Caos)

El proyecto cuenta con pruebas automatizadas en tres capas:

| Capa | Dónde | Cómo |
|---|---|---|
| **Backend (Go)** | `internal/**/*_test.go` | `npm run test:go`: configuración y borradores, archivos, explorador y git, cifrado del acceso móvil, PDF con Edge, traductores de Codex/Antigravity, registro de errores. |
| **Frontend** | `tests/frontend/`, `tests/e2e/` | `npm run test:web` (Vitest + Testing Library). |
| **E2E** | `e2e/` | `npm run test:e2e`: la app real (backend Go) manejada desde Playwright. |

### Ejecutar todas las pruebas:
```bash
npm test          # Vitest + go test
npm run test:e2e  # Playwright sobre el backend en Go
```

---

## 📦 Compilación y publicación

### Compilar instalador + portable en local
```bash
npm run package
```
Genera en `dist-go/` el instalador `yanote-Setup-x.y.z.exe` (por usuario, sin administrador, incluye Codex), el portable `yanote-Portable-x.y.z.exe` y `latest.yml`. `latest.yml` mantiene el formato del actualizador de la versión Electron, así que las copias 1.x instaladas pasan solas a la versión en Go: el instalador nuevo desinstala en silencio la versión Electron y conserva tus notas y ajustes.

### Publicar una versión nueva (actualización automática)
La publicación la hace GitHub Actions ([.github/workflows/release.yml](.github/workflows/release.yml)) al subir una etiqueta `v*`:

```bash
npm version 1.6.0 --no-git-tag-version          # actualiza package.json y package-lock.json
# Preparar y verificar los cambios; obtener aprobación explícita para commit y push a beta.
git add .
git commit -m "chore: release v1.6.0"
git tag -a v1.6.0 -m "Novedades de la versión:
- Lo que cambió
- Otra mejora"                                   # este texto aparece en el aviso de actualización
git push --atomic origin beta refs/tags/v1.6.0
```

El workflow comprueba que la etiqueta coincide con `package.json`, ejecuta los tests, compila y crea la release con los `.exe`. Las copias instaladas lo detectan al iniciar (y cada 6 horas) y preguntan al usuario si quiere actualizar. Publicar desde `beta` no modifica `main`; cualquier merge y push a `main` requiere una autorización explícita independiente, según [AGENTS.md](AGENTS.md). Las novedades están en [CHANGELOG.md](CHANGELOG.md).

### Landing page
La web está en [site/](site/) y se publica en GitHub Pages con [.github/workflows/pages.yml](.github/workflows/pages.yml) cada vez que cambia. Los botones de descarga apuntan siempre al `.exe` de la última release.

## 📄 Licencia

El código de yanote se publica bajo la licencia [MIT](LICENSE): puedes usarlo, modificarlo y redistribuirlo, también con fines comerciales, manteniendo el aviso de copyright.

Los instaladores incluyen Claude Code, que es software de Anthropic y sigue bajo [sus propios términos](https://www.anthropic.com/legal/commercial-terms); la licencia MIT no se aplica a ese binario. Las demás dependencias mantienen sus licencias.
