# Etiquetas de Encomiendas · Parcel Labels

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-ready-2496ED?logo=docker&logoColor=white)
![i18n](https://img.shields.io/badge/i18n-es%20%C2%B7%20en-127C66)
![PRs welcome](https://img.shields.io/badge/PRs-welcome-brightgreen)

[Español](#instalación) · [English](#english)

Self-hosted web app to create and print **parcel/shipping labels** (A4 PDF) from
your phone or desktop, with a printable QR, an address book, dispatch tracking
with a receipt photo, CSV export, and optional **email notifications** to the
recipient. Everything (brand, senders, regions, agencies, printer, language,
SMTP) is configured from an **admin screen** — no code editing.

Bilingual **es/en**. Ships with a Uruguay preset (departments, courier agencies,
national-ID check digit) that you can edit or replace.

## Screenshots

<table>
  <tr>
    <td align="center" width="50%">
      <img src="docs/img/nuevo-envio.png" width="380" alt="New shipment form"><br>
      <sub>Nuevo envío · <i>New shipment</i></sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/img/configuracion.png" width="380" alt="Settings / admin"><br>
      <sub>Configuración · <i>Settings</i></sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <img src="docs/img/detalle.png" width="380" alt="Shipment detail and dispatch"><br>
      <sub>Detalle + despacho · <i>Detail + dispatch</i></sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/img/historico.png" width="380" alt="History list"><br>
      <sub>Histórico · <i>History</i></sub>
    </td>
  </tr>
</table>

<details>
<summary>🌙 Modo oscuro · <i>Dark mode</i></summary>

<img src="docs/img/nuevo-envio-dark.png" width="380" alt="New shipment in dark mode">
</details>

---

## Instalación

Pasos pensados para seguirse tal cual (por una persona o por un agente). Cada uno
tiene cómo verificar que salió bien.

### Requisitos
- Linux con **Docker** y el plugin **compose** (`docker compose version` responde).
- **CUPS** en el host con la impresora ya agregada (`lpstat -p` la lista). Sin CUPS
  la app funciona igual, pero solo genera el PDF (botón «Solo PDF»).
- Puerto libre en el host (8088 por defecto).

### Pasos
```bash
git clone https://github.com/juanmreyesa/etiquetas-encomiendas.git
cd etiquetas-encomiendas

# 1. La carpeta de datos tiene que existir y ser del usuario que corre la app.
#    Si la crea Docker queda de root y la app no puede escribir la base.
mkdir -p data

# 2. (Opcional) Ajustes del host. Sin .env todo usa los defaults.
cp .env.example .env
#    Editar .env: APP_UID/APP_GID = salida de `id -u` / `id -g`,
#    PRINTER = nombre exacto de la cola (`lpstat -p`), BASE_URL = URL con la que
#    se llega desde el celular (ej. http://192.168.1.50:8088; va en el QR).

# 3. Construir y levantar (la primera vez tarda: compila Go; en una Raspberry Pi ~13 min).
docker compose up -d --build

# 4. Verificar
curl -s http://localhost:8088/health     # → {"printer":"...","status":"ok"}
docker logs etiquetas                    # → "escuchando en :8000 (base /data/etiquetas.db)"
```

### Primer uso
1. Abrir `http://<host>:8088/admin/remitentes` y crear **al menos un remitente**
   (sin remitente no se pueden crear envíos). O cargarlo por `data/config.json`
   (ver abajo).
2. En `/admin` revisar impresora, URL base, regiones/agencias y, si se quieren avisos
   por email, el SMTP (botón «Enviar email de prueba»).
3. Crear un envío en `/` con «Solo PDF» para ver la etiqueta, y después uno con
   «Imprimir» para probar la impresora.

### Sin Docker
Requiere Go 1.26+ y `lp` (paquete `cups-client`).
```bash
go build -o etiquetas .
mkdir -p data && ETIQUETAS_DB=./data/etiquetas.db ADDR=:8088 ./etiquetas
```

### Actualizar
```bash
git pull && docker compose up -d --build
```
La base se migra sola al arrancar (cambios idempotentes, no borra datos). Todo el
estado está en `data/`: no se toca al actualizar.

### Backup
Copiar la carpeta `data/` entera: `etiquetas.db` (SQLite), `tickets/` (fotos),
`logos/`, `session.key` y `config.json` si existe. Sin `session.key` (o sin la
`ETIQUETAS_SECRET` que se haya usado) las contraseñas SMTP guardadas no se pueden
leer y hay que volver a cargarlas.

## Configuración

Hay tres capas; la de más abajo gana:

| Capa | Dónde | Cuándo se aplica |
|---|---|---|
| Variables de entorno | `.env` / `docker-compose.yml` | Solo como valor inicial de `printer` y `base_url` |
| Pantalla de configuración | `/admin`, `/admin/remitentes` | Al guardar; queda en la base |
| Archivo | `data/config.json` (o la ruta en `ETIQUETAS_CONFIG`) | En **cada arranque**, pisa lo de `/admin` en las claves que trae |

Usá el archivo si querés tener la configuración de una instalación versionada o
reproducible. Lo que esté en el archivo **no se puede cambiar desde `/admin`** (vuelve
al valor del archivo al reiniciar).

### Variables de entorno

| Variable | Default | Para qué |
|---|---|---|
| `APP_UID` / `APP_GID` | `1000` | Usuario del contenedor (dueño de `./data`). Solo compose |
| `PORT` | `8088` | Puerto del host. Solo compose |
| `PRINTER` | vacío | Cola de CUPS inicial; vacío = impresora por defecto de CUPS |
| `BASE_URL` | `http://localhost:8088` | URL inicial del QR de la etiqueta |
| `SECRET_KEY` | vacío | Firma de la cookie de sesión. Vacío = se genera `data/session.key` |
| `ETIQUETAS_SECRET` | vacío | Cifra las contraseñas SMTP en la base. Vacío = usa `SECRET_KEY` o `session.key`. **No cambiarla con contraseñas cargadas** |
| `ETIQUETAS_DB` | `/data/etiquetas.db` | Ruta de la base |
| `ETIQUETAS_CONFIG` | `data/config.json` | Ruta del archivo de configuración. Si se define y no existe, la app no arranca |
| `ADDR` | `:8000` | Dirección donde escucha dentro del contenedor |
| `CUPS_SERVER` | — | Imprimir por IPP a otro host en vez del socket montado |

### `data/config.json`
Ejemplo completo en [`config.example.json`](config.example.json). Formato:
```json
{
  "settings":   { "printer": "Mi_Impresora", "smtp_enabled": true },
  "remitentes": [ { "nombre": "Mi Tienda", "celular": "099 000 000", "es_default": true } ]
}
```
- Una clave desconocida o mal escrita **frena el arranque** con el nombre en el log
  (`docker logs etiquetas`).
- Los remitentes se buscan por nombre: si existe se actualiza, si no se crea. Los que
  no están en el archivo no se tocan ni se borran.
- Las contraseñas van en claro en el archivo y se guardan cifradas en la base:
  `chmod 600 data/config.json`.
- Para armarlo desde una instalación que ya está andando:
  `docker exec etiquetas etiquetas export-config > data/config.json` (exporta solo lo
  que difiere de los defaults).

**Claves de `settings`:**

| Clave | Default | Valores |
|---|---|---|
| `brand_name` | `Encomiendas` | Nombre en el encabezado |
| `language` | `es` | `es`, `en` (o cualquier idioma agregado en `i18n.json`) |
| `timezone_offset` | `-3` | Horas respecto a UTC |
| `origin_region` | `Montevideo` | Región del remitente; se bloquean envíos a esa región. Vacío = sin bloqueo |
| `id_validation` | `uy_ci` | `uy_ci` (dígito verificador de cédula uruguaya, solo avisa) o `none` |
| `printer` | `$PRINTER` | Cola de CUPS |
| `base_url` | `$BASE_URL` | URL del QR |
| `color_primary`, `color_primary_deep`, `color_accent` | paleta verde/dorado | `#RRGGBB` |
| `logo` | vacío | Nombre de un PNG en `data/logos/` (o subirlo en `/admin`) |
| `regions`, `agencies` | preset Uruguay | Lista JSON de textos |
| `smtp_enabled` | `false` | Avisos por email al destinatario |
| `smtp_host`, `smtp_port`, `smtp_security` | —, `587`, `starttls` | `starttls`, `ssl` o `none` |
| `smtp_user`, `smtp_password`, `smtp_from` | vacío | Cuenta saliente global |
| `notify_on_print`, `notify_on_dispatch` | `true` | Cuándo se avisa |
| `head_clean_button` | `false` | Muestra un botón en `/admin` que crea `data/limpiar-cabezal`, para que un servicio del host (ej. un `systemd.path`) haga la limpieza de cabezal |

**Campos de cada remitente:** `nombre` (obligatorio), `celular`, `localidad`, `logo`
(PNG en `data/logos/`), `es_default`, y opcionalmente una cuenta de correo propia:
`email_from`, `smtp_user`, `smtp_password` (usa host/puerto del SMTP global).

## Problemas comunes

| Síntoma | Causa / solución |
|---|---|
| El contenedor se reinicia y el log dice `unable to open database file (14)` | `./data` no existe o es de root (la creó Docker): `sudo chown -R $(id -u):$(id -g) data && docker compose up -d` |
| Imprimir da «The printer or class does not exist» | `PRINTER`/`printer` no coincide con `lpstat -p`, o CUPS no corre en el host (`systemctl status cups`) |
| Imprime a color aunque se pidió gris | Se manda `-o Ink=MONO` y `print-color-mode=monochrome`; si el driver no respeta ninguno, configurarlo en CUPS |
| El QR abre `localhost` en el celular | Poner la IP/host real en `base_url` |
| No llegan los emails | `smtp_enabled` en `true` y probar con «Enviar email de prueba» en `/admin`; el destinatario tiene que tener email |
| La app no arranca tras editar `config.json` | El log nombra la clave inválida o el error de JSON |
| Cambios en `/admin` que «vuelven solos» al reiniciar | Esa clave está en `data/config.json` |

## Seguridad
Pensada para una LAN privada. Se puede poner una contraseña única en `/admin > Acceso`
(vacía = abierta). No la expongas a internet sin HTTPS adelante (Caddy, nginx, etc.).

## Funciones
- Alta de envíos con **remitente seleccionable** (con logo opcional) y destinatario
  (documento, celular, email, región, localidad, agencia/domicilio). Nombres a
  Mayúsculas Iniciales; documento y celular normalizados.
- **Etiqueta PDF A4** con QR opcional, banner *PAGA DESTINO*, línea de firma y logo
  del remitente; formato en gris (el logo va a color).
- Impresión directa por `lp` (CUPS) o descarga del PDF.
- **Histórico** con búsqueda, reimpresión, duplicado, borrado y **export CSV**.
- **Agenda de destinatarios** con autocompletado por documento/celular.
- **Despacho** con **foto del ticket** (se achica en el navegador antes de subir).
- **Avisos por email** al destinatario al crear el envío y al despacharlo (con la foto).
- **Modo oscuro** y **es/en**, conmutables desde el encabezado.

## Desarrollo
```bash
go test ./...      # usa una base temporal y un `lp` falso: no imprime ni toca data/
go vet ./...
```

| Archivo | Qué tiene |
|---|---|
| `main.go` | Rutas HTTP, sesión, impresión |
| `db.go` | Esquema SQLite, migraciones, settings y defaults |
| `config.go` | `data/config.json` y `export-config` |
| `label.go` | PDF de la etiqueta y QR |
| `mail.go` | Envío SMTP |
| `util.go` | i18n, cifrado (Fernet), hashes, normalización de imágenes y emails |
| `templates/`, `static/` | HTML (`html/template`), CSS y JS; embebidos en el binario |
| `i18n.json` | Textos por idioma |

**Agregar un idioma:** copiar el bloque `es` de `i18n.json` a una clave nueva (ej. `pt`),
traducir los valores y agregarlo en `names`. Aparece en el selector; el PDF y los emails
lo siguen.

**Stack:** Go (un binario estático) · SQLite (`modernc.org/sqlite`, sin cgo) ·
`go-pdf/fpdf` · `skip2/go-qrcode` · `disintegration/imaging` · Docker.

---

## English

Same install steps as [Instalación](#instalación) — the commands are language-neutral:

```bash
git clone https://github.com/juanmreyesa/etiquetas-encomiendas.git && cd etiquetas-encomiendas
mkdir -p data                       # must exist and be owned by APP_UID before first start
cp .env.example .env                # optional: APP_UID/APP_GID, PORT, PRINTER (`lpstat -p`), BASE_URL
docker compose up -d --build
curl -s http://localhost:8088/health   # {"printer":"...","status":"ok"}
```
Then create at least one sender at `/admin/remitentes` (no shipments without one) and
review `/admin`. Requirements: Docker with the compose plugin, and CUPS on the host for
printing (without it, PDF only).

**Configuration layers** (later wins): env vars (initial `printer`/`base_url` only) →
`/admin` (stored in the DB) → `data/config.json`, re-applied on **every start** and
overriding `/admin` for the keys it contains. Senders are upserted by name; unknown keys
stop the app with the key name in `docker logs etiquetas`. Generate one from a running
install with `docker exec etiquetas etiquetas export-config > data/config.json`
(SMTP passwords in clear text: `chmod 600`). Key reference: the tables above, or
[`config.example.json`](config.example.json).

**Backup** = the whole `data/` folder (keep `session.key`, or the `ETIQUETAS_SECRET` you
set: without it stored SMTP passwords can't be decrypted). **Update** = `git pull &&
docker compose up -d --build`; the schema migrates itself.

Meant for a private LAN; an optional single password lives in `/admin`. Put HTTPS in
front before exposing it. Tests: `go test ./...` (temp DB, fake `lp`).
