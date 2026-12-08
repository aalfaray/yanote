# Cambios de yanote

## v2.2.0

- Codex muestra el uso de cada cuenta (últimas 5 horas y semana), igual que Claude.
- Aviso «Mismo correo que…» cuando dos cuentas iniciaron sesión con el mismo correo y comparten cuota.
- Agregar una cuenta crea solo una aunque pulses varias veces; antes se abrían varios inicios de sesión y uno podía guardarse en la cuenta equivocada.
- Con varias ventanas abiertas, las cuentas agregadas o quitadas en una ya no se pierden en la otra.

## v2.1.1

- Antigravity: ya puedes iniciar sesión con una segunda cuenta desde el mismo chat (antes avisaba de otro chat abierto y no dejaba continuar).

## v2.1.0

- Varias ventanas a la vez, una por proyecto: cada una guarda sus pestañas, borradores y carpeta de trabajo. Nueva opción «Nueva ventana» en el botón +.
- Varias cuentas también en Codex y en Antigravity, con el mismo menú que Claude. Al cambiar de cuenta, la conversación sigue.
- Antigravity estrena «Acceso total»: trabaja sin pedir ningún permiso.
- La ruta del proyecto aparece en los chats de Claude, Codex y Antigravity; al pulsarla se abre esa carpeta.
- Los menús desplegables se abren en su sitio, sin el efecto raro desde la esquina.

## v2.0.0

- yanote ya no usa Electron: el programa está escrito en Go con Wails (WebView2). El portable pasa de más de 150 MB a unos 17 MB y usa mucha menos memoria.
- El instalador es solo para tu usuario y nunca pide permisos de administrador. Al actualizar desde la 1.x quita la versión anterior y conserva tus notas y ajustes.
- Todos los chats empiezan en Acceso total: el agente trabaja sin pedir permiso (Antigravity: modo Auto). Se puede bajar en cada chat.
- Las pestañas de chat toman el nombre del tema que estás tratando.
- Se pueden cerrar todas las pestañas, también la última.
- Cada agente se muestra con su logo, y yanote estrena logo propio.

## v1.8.0

- Chat con Codex desde «+ NUEVA»: inicio de sesión, imágenes, elección de modelo y esfuerzo de razonamiento, y conversaciones que se retoman tras reiniciar. Permisos: Solo lectura, Editar carpeta o Acceso total.
- Acceso desde el teléfono con Orca Mobile a los chats de Claude, Codex y Antigravity: emparejado con código QR, en la misma Wi‑Fi o por Tailscale.
- Manteniendo Alt, el editor y las pestañas se desplazan más rápido.

## v1.7.0

- Modo oscuro con los colores del tema One Dark Pro de VS Code: interfaz, resaltado de código y terminal.
- Con el explorador abierto, el botón + abre los chats y terminales nuevos en la carpeta elegida ahí; el explorador ya no salta a otra carpeta al abrir una pestaña.
- La lectura en voz alta va a la misma velocidad con cualquier motor de voz: x2 lee al doble de rápido (antes podía ir a 1.4x o a 3x).
- Se quita la opción de ventana flotante (siempre encima).

## v1.6.0

- Nueva interfaz basada en shadcn/ui: paleta neutra, bordes finos, sombras suaves y controles consistentes en modo claro y oscuro.
- Diseño actualizado en pestañas, editor Markdown, terminal, chat, explorador, menús y ajustes.
- Mejoras de accesibilidad en los campos de texto y estados de foco para navegar con el teclado.
- Cambio automático de cuenta de Claude al alcanzar el límite de uso, configurable desde el menú de cuentas.
- El fondo de la ventana respeta el tema guardado durante la recarga.
- Se mantiene la recuperación de notas pendientes entre reinicios y una nota vacía en el primer inicio.
- Verificación del primer inicio y la recuperación de borradores mediante pruebas sobre Electron.
