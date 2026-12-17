// App web de etiquetas para encomiendas.
//
// Open source y agnóstica: marca, remitentes, regiones, agencias, idioma,
// impresora y SMTP se configuran desde /admin y persisten en la base. Bilingüe
// (es/en) vía i18n.json. Un solo binario: plantillas y estáticos van embebidos.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed templates static
var assets embed.FS

const maxUpload = 16 << 20 // 16 MB por foto de ticket

func ticketsDir() string { return filepath.Join(dataDir, "tickets") }

// ---------------- sesión (cookie firmada) ----------------
// Guarda el login y los mensajes flash. HttpOnly + SameSite=Lax: Lax y no
// Strict porque el QR de la etiqueta abre /envios/<id> desde otra app; Lax
// igual no manda la cookie en un POST de otro origen (el CSRF que importa).

const sesionDuracion = 30 * 24 * time.Hour

var secretKey []byte

type sesion struct {
	Auth    bool        `json:"a,omitempty"`
	Desde   int64       `json:"t,omitempty"` // login: vence a los 30 días
	Flashes [][2]string `json:"f,omitempty"`
	sucia   bool
}

func firmar(b []byte) string {
	m := hmac.New(sha256.New, secretKey)
	m.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func leerSesion(r *http.Request) *sesion {
	s := &sesion{}
	c, err := r.Cookie("session")
	if err != nil {
		return s
	}
	payload, firma, ok := strings.Cut(c.Value, ".")
	b, err1 := base64.RawURLEncoding.DecodeString(payload)
	f, err2 := base64.RawURLEncoding.DecodeString(firma)
	if !ok || err1 != nil || err2 != nil {
		return s
	}
	m := hmac.New(sha256.New, secretKey)
	m.Write(b)
	if !hmac.Equal(m.Sum(nil), f) || json.Unmarshal(b, s) != nil {
		return &sesion{}
	}
	if s.Auth && time.Since(time.Unix(s.Desde, 0)) > sesionDuracion {
		s.Auth = false
	}
	return s
}

func (s *sesion) guardar(w http.ResponseWriter) {
	if !s.sucia {
		return
	}
	b, _ := json.Marshal(s)
	c := &http.Cookie{Name: "session", Value: firmar(b), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if s.Auth {
		c.MaxAge = int(sesionDuracion.Seconds())
	}
	if !s.Auth && len(s.Flashes) == 0 {
		c.Value, c.MaxAge = "", -1
	}
	http.SetCookie(w, c)
}

// ---------------- contexto del request ----------------

type ctx struct {
	w    http.ResponseWriter
	r    *http.Request
	ses  *sesion
	lang string
}

func (c *ctx) t(key string, kv ...any) string { return tr(c.lang, key, kv...) }

func (c *ctx) flash(cat, msg string) {
	c.ses.Flashes = append(c.ses.Flashes, [2]string{cat, msg})
	c.ses.sucia = true
}

func (c *ctx) redirect(to string) {
	c.ses.guardar(c.w)
	http.Redirect(c.w, c.r, to, http.StatusFound)
}

func (c *ctx) form(k string) string { return c.r.FormValue(k) }
func (c *ctx) has(k string) bool    { return c.r.FormValue(k) != "" }
func (c *ctx) trim(k string) string { return strings.TrimSpace(c.r.FormValue(k)) }

func (c *ctx) json(v any) {
	c.w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(c.w).Encode(v)
}

// safeReferrer: el Referer sólo si es del mismo host; si no, el inicio.
func (c *ctx) safeReferrer() string {
	if u, err := url.Parse(c.r.Referer()); err == nil && c.r.Referer() != "" && u.Host == c.r.Host {
		return c.r.Referer()
	}
	return "/"
}

func authActiva() bool { return getSetting("auth_password_hash") != "" }

// ---------------- plantillas ----------------

var (
	pages = map[string]*template.Template{}
	cssV  string
)

var baseFuncs = template.FuncMap{
	"t":      func(k string, kv ...any) string { return k }, // se reemplaza por request
	"fmt_dt": fmtDT,
	"n5":     func(v any) string { return fmt.Sprintf("%05d", toInt(v)) },
	"truthy": func(v any) bool { return truthy(fmt.Sprint(v)) },
	// color: va crudo a un <style>; sólo #rrggbb (se valida también al guardar)
	"color": func(s string) template.CSS {
		if colorRe.MatchString(s) {
			return template.CSS(s)
		}
		return ""
	},
	// g: campo de un mapa que puede ser nil o no tener la clave (form precargado)
	"g": func(m Row, k string) any {
		if m == nil || m[k] == nil {
			return ""
		}
		return m[k]
	},
}

func toInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

func cargarPlantillas() {
	css, _ := assets.ReadFile("static/style.css")
	sum := sha256.Sum256(css)
	cssV = fmt.Sprintf("%x", sum[:6]) // cache-bust: cambia si cambia el CSS
	files, _ := fs.Glob(assets, "templates/*.html")
	for _, f := range files {
		name := filepath.Base(f)
		if name == "base.html" {
			continue
		}
		pages[name] = template.Must(template.New("base.html").Funcs(baseFuncs).ParseFS(assets, "templates/base.html", f))
	}
}

func (c *ctx) render(name string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["lang"] = c.lang
	data["s"] = allSettings()
	data["regions"] = getRegions()
	data["agencies"] = getAgencies()
	data["languages"] = availableLanguages()
	data["auth_activa"] = authActiva()
	data["session_auth"] = c.ses.Auth
	data["css_v"] = cssV
	data["flashes"] = c.ses.Flashes
	if len(c.ses.Flashes) > 0 {
		c.ses.Flashes, c.ses.sucia = nil, true
	}
	tm, err := pages[name].Clone()
	if err == nil {
		tm.Funcs(template.FuncMap{"t": c.t})
		var buf bytes.Buffer
		if err = tm.Execute(&buf, data); err == nil {
			c.ses.guardar(c.w)
			// HTML dinámico (estado despachado/pago): que ni el navegador ni el
			// bfcache muestren una lista vieja tras despachar.
			c.w.Header().Set("Cache-Control", "no-store")
			c.w.Header().Set("Content-Type", "text/html; charset=utf-8")
			c.w.Write(buf.Bytes())
			return
		}
	}
	logf("plantilla %s: %v", name, err)
	http.Error(c.w, "Internal Server Error", 500)
}

// ---------------- router ----------------

type handler func(c *ctx)

var mux = http.NewServeMux()

// libres: rutas que se sirven sin sesión.
func route(pattern string, h handler, libre ...bool) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		// un error de SQLite (panic de dbExec/query) es un 500, nunca un "guardado"
		defer func() {
			if e := recover(); e != nil {
				if e == http.ErrAbortHandler {
					panic(e)
				}
				logf("%s %s: %v", r.Method, r.URL.Path, e)
				http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			}
		}()
		r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
		lang := ""
		if ck, err := r.Cookie("lang"); err == nil {
			lang = ck.Value
		}
		if lang == "" {
			lang = getSetting("language")
		}
		c := &ctx{w: w, r: r, ses: leerSesion(r), lang: normalizeLang(lang)}
		// Contraseña única, opcional: sin contraseña la app queda abierta (LAN).
		// Antes de leer el cuerpo: sin sesión no se acepta ni una subida.
		if len(libre) == 0 && authActiva() && !c.ses.Auth {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			next := r.URL.Path
			if r.URL.RawQuery != "" {
				next += "?" + r.URL.RawQuery
			}
			c.redirect("/login?next=" + url.QueryEscape(next))
			return
		}
		if r.Method == "POST" {
			// ParseForm aparte: con un cuerpo urlencoded, ParseMultipartForm
			// devuelve ErrNotMultipart y se traga el error de lectura del form.
			err := r.ParseForm()
			if err == nil {
				err = r.ParseMultipartForm(maxUpload)
			}
			if err != nil && !errors.Is(err, http.ErrNotMultipart) {
				var mbe *http.MaxBytesError
				if errors.As(err, &mbe) {
					c.flash("error", c.t("flash.img_too_big"))
					c.redirect(c.safeReferrer())
					return
				}
				// cuerpo cortado (se cayó la conexión a mitad de la subida): no
				// seguir con un form a medias, que despacharía sin la foto
				http.Error(w, "Bad Request", http.StatusBadRequest)
				return
			}
		}
		h(c)
	})
}

// id lee el {id} de la ruta; no numérico → 404.
func (c *ctx) id() (int64, bool) {
	v := c.r.PathValue("id")
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || strings.Trim(v, "0123456789") != "" {
		http.NotFound(c.w, c.r)
		return 0, false
	}
	return n, true
}

func (c *ctx) intArg(name string) int64 {
	v := c.r.URL.Query().Get(name)
	if v == "" || strings.Trim(v, "0123456789") != "" {
		return 0
	}
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

func sendFile(c *ctx, path, mimetype string) {
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(c.w, c.r)
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	c.w.Header().Set("Content-Type", mimetype)
	http.ServeContent(c.w, c.r, filepath.Base(path), st.ModTime(), f)
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	if err := initDB(); err != nil {
		log.Fatalf("%v (¿%s existe y es escribible por uid %d? / is it writable by that uid?)", err, dataDir, os.Getuid())
	}
	if len(os.Args) > 1 && os.Args[1] == "export-config" {
		b, err := exportarConfig()
		if err != nil {
			log.Fatal(err)
		}
		os.Stdout.Write(append(b, '\n'))
		return
	}
	if err := aplicarConfig(); err != nil {
		log.Fatal(err)
	}
	secretKey = []byte(sessionSecret())
	cargarPlantillas()
	registrarRutas()
	addr := envOr("ADDR", ":8000")
	log.Printf("escuchando en %s (base %s)", addr, dbPath)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 20 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func registrarRutas() {
	static, _ := fs.Sub(assets, "static")
	staticH := http.StripPrefix("/static/", http.FileServerFS(static))
	route("GET /static/", func(c *ctx) {
		// embebidos no tienen fecha: sin esto el navegador los baja en cada página
		c.w.Header().Set("Cache-Control", "public, max-age=3600")
		staticH.ServeHTTP(c.w, c.r)
	}, true)
	route("/login", login, true)
	route("POST /logout", func(c *ctx) {
		c.ses.Auth, c.ses.Flashes, c.ses.sucia = false, nil, true
		c.redirect("/login")
	})
	route("GET /idioma/{lang}", func(c *ctx) {
		http.SetCookie(c.w, &http.Cookie{Name: "lang", Value: normalizeLang(c.r.PathValue("lang")),
			Path: "/", MaxAge: 365 * 24 * 3600, SameSite: http.SameSiteLaxMode})
		c.redirect(c.safeReferrer())
	})
	route("GET /{$}", index)
	route("POST /envios", crear)
	route("GET /envios", func(c *ctx) {
		q := strings.TrimSpace(c.r.URL.Query().Get("q"))
		c.render("historico.html", map[string]any{"envios": listarEnvios(q, 200), "q": q})
	})
	route("GET /envios.csv", historicoCSV)
	route("GET /envios/{id}", func(c *ctx) {
		if e := envioOr404(c); e != nil {
			c.render("detalle.html", map[string]any{"e": e})
		}
	})
	route("POST /envios/{id}/reimprimir", reimprimir)
	route("POST /envios/{id}/despachar", despachar)
	route("POST /envios/{id}/revertir-despacho", func(c *ctx) {
		if e := envioOr404(c); e != nil {
			revertirDespacho(e.I("id"))
			c.flash("ok", c.t("flash.dispatch_reverted"))
			c.redirect(fmt.Sprintf("/envios/%d", e.I("id")))
		}
	})
	route("GET /envios/{id}/ticket", func(c *ctx) {
		if e := envioOr404(c); e != nil {
			if e.S("ticket_foto") == "" {
				http.NotFound(c.w, c.r)
				return
			}
			sendFile(c, filepath.Join(ticketsDir(), filepath.Base(e.S("ticket_foto"))), "image/jpeg")
		}
	})
	route("POST /envios/{id}/eliminar", func(c *ctx) {
		if e := envioOr404(c); e != nil {
			if f := e.S("ticket_foto"); f != "" {
				os.Remove(filepath.Join(ticketsDir(), filepath.Base(f)))
			}
			eliminarEnvio(e.I("id"))
			c.flash("ok", c.t("flash.shipment_deleted", "n", fmt.Sprintf("%05d", e.I("id"))))
			c.redirect("/envios")
		}
	})
	route("GET /envios/{id}/pdf", func(c *ctx) {
		if e := envioOr404(c); e != nil {
			pdf, err := renderLabel(e, c.lang)
			if err != nil {
				logf("pdf: %v", err)
				http.Error(c.w, "Internal Server Error", 500)
				return
			}
			c.w.Header().Set("Content-Type", "application/pdf")
			c.w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=encomienda-%05d.pdf", e.I("id")))
			c.w.Write(pdf)
		}
	})
	route("GET /api/destinatario", func(c *ctx) {
		q := c.r.URL.Query()
		r := autocompletarDestinatario(q.Get("cedula"), q.Get("celular"))
		if r == nil {
			c.json(map[string]any{"found": false})
			return
		}
		c.json(map[string]any{"found": true, "dest_nombre": r["nombre"], "dest_cedula": r["cedula"],
			"dest_celular": r["celular"], "dest_departamento": r["departamento"],
			"dest_localidad": r["localidad"], "dest_email": r["email"],
			"entrega_tipo": r["entrega_tipo"], "entrega_detalle": r["entrega_detalle"]})
	})

	// agenda de destinatarios
	route("GET /destinatarios", func(c *ctx) {
		q := strings.TrimSpace(c.r.URL.Query().Get("q"))
		c.render("destinatarios.html", map[string]any{"destinatarios": listarDestinatarios(q), "q": q})
	})
	route("GET /destinatarios/nuevo", func(c *ctx) {
		c.render("destinatario_form.html", map[string]any{"d": Row(nil), "action": "/destinatarios"})
	})
	route("POST /destinatarios", func(c *ctx) {
		if normNombre(c.form("nombre")) == "" {
			c.flash("error", c.t("flash.name_required_generic"))
			c.redirect("/destinatarios/nuevo")
			return
		}
		crearDestinatario(destForm(c))
		c.flash("ok", c.t("flash.recipient_saved"))
		c.redirect("/destinatarios")
	})
	route("GET /destinatarios/{id}/editar", func(c *ctx) {
		id, ok := c.id()
		if !ok {
			return
		}
		d := getDestinatario(id)
		if d == nil {
			http.NotFound(c.w, c.r)
			return
		}
		c.render("destinatario_form.html", map[string]any{"d": d, "action": fmt.Sprintf("/destinatarios/%d", id)})
	})
	route("POST /destinatarios/{id}", func(c *ctx) {
		id, ok := c.id()
		if !ok {
			return
		}
		if getDestinatario(id) == nil {
			http.NotFound(c.w, c.r)
			return
		}
		if normNombre(c.form("nombre")) == "" {
			c.flash("error", c.t("flash.name_required_generic"))
			c.redirect(fmt.Sprintf("/destinatarios/%d/editar", id))
			return
		}
		actualizarDestinatario(id, destForm(c))
		c.flash("ok", c.t("flash.recipient_updated"))
		c.redirect("/destinatarios")
	})
	route("POST /destinatarios/{id}/eliminar", func(c *ctx) {
		if id, ok := c.id(); ok {
			eliminarDestinatario(id)
			c.flash("ok", c.t("flash.recipient_deleted"))
			c.redirect("/destinatarios")
		}
	})

	// remitentes
	route("GET /admin/remitentes", func(c *ctx) {
		c.render("remitentes.html", map[string]any{"remitentes": listarRemitentes()})
	})
	route("GET /admin/remitentes/nuevo", func(c *ctx) {
		c.render("remitente_form.html", map[string]any{"r": Row(nil), "action": "/admin/remitentes"})
	})
	route("POST /admin/remitentes", remitenteCrear)
	route("GET /admin/remitentes/{id}/editar", func(c *ctx) {
		id, ok := c.id()
		if !ok {
			return
		}
		r := getRemitente(id)
		if r == nil {
			http.NotFound(c.w, c.r)
			return
		}
		c.render("remitente_form.html", map[string]any{"r": r, "action": fmt.Sprintf("/admin/remitentes/%d", id)})
	})
	route("POST /admin/remitentes/{id}", remitenteActualizar)
	route("POST /admin/remitentes/{id}/eliminar", func(c *ctx) {
		id, ok := c.id()
		if !ok {
			return
		}
		if r := getRemitente(id); r != nil && r.S("logo") != "" {
			os.Remove(filepath.Join(logosDir(), filepath.Base(r.S("logo"))))
		}
		eliminarRemitente(id)
		c.flash("ok", c.t("flash.sender_deleted"))
		c.redirect("/admin/remitentes")
	})
	route("GET /admin/remitentes/{id}/logo", func(c *ctx) {
		id, ok := c.id()
		if !ok {
			return
		}
		r := getRemitente(id)
		if r == nil || r.S("logo") == "" {
			http.NotFound(c.w, c.r)
			return
		}
		sendFile(c, filepath.Join(logosDir(), filepath.Base(r.S("logo"))), "image/png")
	})

	// configuración
	route("GET /admin", func(c *ctx) { c.render("settings_form.html", nil) })
	route("POST /admin", adminGuardar)
	route("POST /admin/test-email", adminTestEmail)
	// ponytail: la app no toca el USB; deja un archivo-flag en data/ y un
	// servicio del host (p. ej. un systemd .path) corre el mantenimiento.
	route("POST /admin/limpiar-cabezal", func(c *ctx) {
		if !getBool("head_clean_button") {
			http.NotFound(c.w, c.r)
			return
		}
		os.WriteFile(filepath.Join(dataDir, "limpiar-cabezal"), nil, 0o644)
		c.flash("ok", c.t("flash.head_clean_sent"))
		c.redirect("/admin")
	})
	route("GET /admin/logo", func(c *ctx) {
		name := strings.TrimSpace(getSetting("logo"))
		if name == "" {
			http.NotFound(c.w, c.r)
			return
		}
		sendFile(c, filepath.Join(logosDir(), filepath.Base(name)), "image/png")
	})
	route("GET /health", func(c *ctx) {
		c.json(map[string]any{"status": "ok", "printer": getSetting("printer")})
	})
}

// ---------------- acceso ----------------

func login(c *ctx) {
	if !authActiva() {
		c.redirect("/")
		return
	}
	if c.r.Method == "POST" {
		if checkPassword(getSetting("auth_password_hash"), c.form("clave")) {
			c.ses.Auth, c.ses.Desde, c.ses.sucia = true, time.Now().Unix(), true
			destino := c.form("next")
			// sólo rutas internas: un next absoluto sería un open redirect
			if !strings.HasPrefix(destino, "/") || strings.HasPrefix(destino, "//") || strings.HasPrefix(destino, "/\\") {
				destino = "/"
			}
			c.redirect(destino)
			return
		}
		c.flash("error", c.t("flash.bad_password"))
	}
	c.render("login.html", map[string]any{"next": c.r.URL.Query().Get("next")})
}

// ---------------- impresión + notificación ----------------

// imprimirPDF manda el PDF a CUPS con `lp`.
func imprimirPDF(pdf []byte, titulo string, gris bool) (bool, string) {
	f, err := os.CreateTemp("", "etiqueta-*.pdf")
	if err != nil {
		return false, err.Error()
	}
	defer os.Remove(f.Name())
	f.Write(pdf)
	f.Close()
	args := []string{"-t", titulo, "-o", "media=A4", "-o", "fit-to-page"}
	if p := getSetting("printer"); p != "" { // vacío = impresora por defecto de CUPS
		args = append(args, "-d", p)
	}
	if gris {
		// Algunos drivers (p. ej. escpr) IGNORAN print-color-mode; su
		// PPD usa el keyword propio Ink=MONO. Se mandan ambos.
		args = append(args, "-o", "Ink=MONO", "-o", "print-color-mode=monochrome")
	}
	cx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(cx, "lp", append(args, f.Name())...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	switch {
	case err == nil:
		return true, strings.TrimSpace(out.String())
	case errors.Is(err, exec.ErrNotFound):
		return false, "No se encontró el comando 'lp' (cups-client)."
	case cx.Err() != nil:
		return false, "Timeout esperando a la impresora."
	}
	msg := strings.TrimSpace(errb.String())
	if msg == "" {
		msg = strings.TrimSpace(out.String())
	}
	if msg == "" {
		msg = fmt.Sprintf("lp salió con código %d", cmd.ProcessState.ExitCode())
	}
	return false, msg
}

// enviarMailFn es reemplazable en los tests.
var enviarMailFn = enviarMail

// notificar avisa por email al receptor (evento "print" | "dispatch").
// Best-effort: flashea el resultado; no hace nada con SMTP off, sin email o
// con el aviso apagado.
func (c *ctx) notificar(envio Row, evento string) {
	to := strings.TrimSpace(envio.S("dest_email"))
	flag := "notify_on_dispatch"
	if evento == "print" {
		flag = "notify_on_print"
	}
	if !smtpConfigurado() || to == "" || !getBool(flag) {
		return
	}
	brand := getSetting("brand_name")
	if brand == "" {
		brand = "Encomiendas"
	}
	n := fmt.Sprintf("%05d", envio.I("id"))
	dl := ""
	if det := strings.TrimSpace(envio.S("entrega_detalle")); det != "" {
		k := "email.delivery_home"
		if envio.S("entrega_tipo") == "agencia" {
			k = "email.delivery_agency"
		}
		dl = c.t(k, "detail", det)
	}
	var subj, body, adj string
	if evento == "print" {
		subj = c.t("email.print_subject", "brand", brand, "n", n)
		body = c.t("email.print_body", "brand", brand, "n", n, "name", envio.S("dest_nombre"), "delivery_line", dl)
	} else {
		subj = c.t("email.dispatch_subject", "brand", brand, "n", n)
		body = c.t("email.dispatch_body", "brand", brand, "n", n, "name", envio.S("dest_nombre"),
			"date", fmtDT(envio["despachado_at"]), "delivery_line", dl)
		if f := envio.S("ticket_foto"); f != "" {
			adj = filepath.Join(ticketsDir(), filepath.Base(f))
		}
	}
	// Cuenta de envío: el override por remitente es TODO-O-NADA — sólo si tiene
	// su propio usuario SMTP (autenticar como X y mandar From Y cae en spam).
	var cuenta cuentaSMTP
	if rid := envio.I("rem_id"); rid != 0 {
		if rem := getRemitente(rid); rem != nil && strings.TrimSpace(rem.S("smtp_user")) != "" {
			cuenta = cuentaSMTP{rem.S("email_from"), rem.S("smtp_user"), dec(rem.S("smtp_password"))}
		}
	}
	if err := enviarMailFn(to, subj, body, adj, cuenta); err != nil {
		c.flash("error", c.t("flash.email_failed", "msg", err))
	} else {
		c.flash("ok", c.t("flash.email_sent"))
	}
}

// ---------------- envíos ----------------

func envioOr404(c *ctx) Row {
	id, ok := c.id()
	if !ok {
		return nil
	}
	e := getEnvio(id)
	if e == nil {
		http.NotFound(c.w, c.r)
	}
	return e
}

func index(c *ctx) {
	var pre Row
	if dup := c.intArg("duplicar"); dup != 0 {
		pre = getEnvio(dup)
	} else if dest := c.intArg("destinatario"); dest != 0 {
		if d := getDestinatario(dest); d != nil {
			tipo := d.S("entrega_tipo")
			if tipo == "" {
				tipo = "agencia"
			}
			pre = Row{"dest_nombre": d["nombre"], "dest_cedula": d["cedula"], "dest_celular": d["celular"],
				"dest_departamento": d["departamento"], "dest_localidad": d["localidad"], "dest_email": d["email"],
				"entrega_tipo": tipo, "entrega_detalle": d["entrega_detalle"],
				"paga_destino": int64(1)} // la agenda no guarda quién paga: vale el default
		}
	}
	c.render("index.html", map[string]any{"recientes": listarEnvios("", 10), "pre": pre,
		"remitentes": listarRemitentes(), "agendados": listarDestinatarios("")})
}

func resolverRemitente(c *ctx) Row {
	var rem Row
	if id := c.form("remitente_id"); id != "" && strings.Trim(id, "0123456789") == "" {
		n, _ := strconv.ParseInt(id, 10, 64)
		rem = getRemitente(n)
	}
	if rem == nil {
		rem = remitenteDefault()
	}
	if rem == nil {
		return Row{"rem_nombre": "", "rem_celular": "", "rem_localidad": "", "rem_logo": "", "rem_id": nil}
	}
	return Row{"rem_nombre": rem["nombre"], "rem_celular": rem["celular"], "rem_localidad": rem["localidad"],
		"rem_logo": rem["logo"], "rem_id": rem["id"]}
}

func crear(c *ctx) {
	nombre := normNombre(c.form("dest_nombre"))
	tipo := c.form("entrega_tipo")
	if tipo == "" {
		tipo = "agencia"
	}
	depto := c.trim("dest_departamento")
	if nombre == "" {
		c.flash("error", c.t("flash.name_required"))
		c.redirect("/")
		return
	}
	if origin := strings.TrimSpace(getSetting("origin_region")); origin != "" && strings.EqualFold(depto, origin) {
		c.flash("error", c.t("flash.same_origin", "region", origin))
		c.redirect("/")
		return
	}
	d := resolverRemitente(c)
	for k, v := range map[string]any{
		"dest_nombre": nombre,
		// normDoc y no soloDigitos: un pasaporte perdía la letra en la etiqueta
		"dest_cedula": normDoc(c.form("dest_cedula")), "dest_celular": normTel(c.form("dest_celular")),
		"dest_departamento": depto, "dest_localidad": c.trim("dest_localidad"),
		"dest_email": normEmail(c.form("dest_email")), "entrega_tipo": tipo,
		"entrega_detalle": c.trim("entrega_detalle"), "paga_destino": int64(b2i(c.has("paga_destino"))),
		"contenido": c.trim("contenido"), "notas": c.trim("notas"),
		"incluir_qr": int64(b2i(c.has("incluir_qr"))), "incluir_firma": int64(b2i(c.has("incluir_firma"))),
		"gris": int64(b2i(c.has("gris"))),
	} {
		d[k] = v
	}
	id := crearEnvio(d)
	if c.has("agendar") {
		agendarDesdeEnvio(d)
	}
	if c.form("salida") == "pdf" {
		c.redirect(fmt.Sprintf("/envios/%d/pdf", id))
		return
	}
	envio := getEnvio(id)
	n := fmt.Sprintf("%05d", id)
	ok, msg := imprimirEnvio(c, envio)
	if ok {
		marcarImpreso(id, true)
		c.flash("ok", c.t("flash.created_printed", "n", n))
		c.notificar(getEnvio(id), "print")
	} else {
		c.flash("error", c.t("flash.created_print_failed", "n", n, "msg", msg))
	}
	c.redirect(fmt.Sprintf("/envios/%d", id))
}

func imprimirEnvio(c *ctx, e Row) (bool, string) {
	pdf, err := renderLabel(e, c.lang)
	if err != nil {
		return false, err.Error()
	}
	return imprimirPDF(pdf, fmt.Sprintf("#%d", e.I("id")), e.I("gris") != 0)
}

func reimprimir(c *ctx) {
	e := envioOr404(c)
	if e == nil {
		return
	}
	// no se notifica al receptor en reimpresiones (sólo en la 1ª impresión)
	if ok, msg := imprimirEnvio(c, e); ok {
		marcarImpreso(e.I("id"), false)
		c.flash("ok", c.t("flash.reprinted"))
	} else {
		c.flash("error", c.t("flash.reprint_failed", "msg", msg))
	}
	c.redirect(fmt.Sprintf("/envios/%d", e.I("id")))
}

// guardarImagen: ("", nil) si no se subió nada; error traducido si falla.
func (c *ctx) guardarImagen(campo, dir, base string, maxPx int, asPNG bool) (string, error) {
	f, hdr, err := c.r.FormFile(campo)
	if err != nil || hdr.Filename == "" {
		return "", nil
	}
	defer f.Close()
	ext := ""
	if i := strings.LastIndex(hdr.Filename, "."); i >= 0 {
		ext = strings.ToLower(hdr.Filename[i+1:])
	}
	if !allowedImgExt[ext] {
		return "", errors.New(c.t("flash.img_format"))
	}
	data, err := io.ReadAll(f)
	if err == nil {
		var name string
		if name, err = normalizarImagen(data, dir, base, maxPx, asPNG); err == nil {
			return name, nil
		}
	}
	return "", errors.New(c.t("flash.img_process", "exc", err))
}

func despachar(c *ctx) {
	e := envioOr404(c)
	if e == nil {
		return
	}
	id := e.I("id")
	foto, err := c.guardarImagen("ticket", ticketsDir(), fmt.Sprintf("ticket_%05d", id), 1600, false)
	if err != nil {
		c.flash("error", err.Error())
		c.redirect(fmt.Sprintf("/envios/%d", id))
		return
	}
	marcarDespachado(id, foto)
	msg := c.t("flash.dispatched")
	if e.S("despachado_at") != "" {
		msg = c.t("flash.dispatch_updated")
	}
	if foto != "" {
		msg += c.t("flash.photo_saved")
	}
	c.flash("ok", msg)
	if !c.has("sin_aviso") {
		c.notificar(getEnvio(id), "dispatch")
	}
	c.redirect(fmt.Sprintf("/envios/%d", id))
}

// csvCell mitiga formula injection: neutraliza celdas que arranquen con = + - @.
func csvCell(v any) string {
	s := fmt.Sprint(v)
	if s != "" && strings.ContainsRune("=+-@", rune(s[0])) {
		return "'" + s
	}
	return s
}

func historicoCSV(c *ctx) {
	q := strings.TrimSpace(c.r.URL.Query().Get("q"))
	var buf bytes.Buffer
	buf.WriteString("\ufeff") // BOM para que Excel respete los acentos
	w := csv.NewWriter(&buf)
	w.Comma, w.UseCRLF = ';', true
	var head []string
	for _, k := range []string{"num", "date", "sender", "sender_phone", "recipient", "id", "phone",
		"email", "region", "locality", "delivery", "detail", "pays_dest",
		"contents", "reprints", "last_printed", "dispatched", "dispatch_date"} {
		head = append(head, c.t("csv."+k))
	}
	w.Write(head)
	yesno := func(b bool) string {
		if b {
			return c.t("csv.yes")
		}
		return c.t("csv.no")
	}
	for _, e := range listarEnvios(q, 100000) {
		entrega := c.t("delivery.home_short")
		if e.S("entrega_tipo") == "agencia" {
			entrega = c.t("delivery.agency_short")
		}
		row := []any{fmt.Sprintf("%05d", e.I("id")), fmtDT(e["created_at"]),
			e.S("rem_nombre"), e.S("rem_celular"), e.S("dest_nombre"),
			e.S("dest_cedula"), e.S("dest_celular"), e.S("dest_email"),
			e.S("dest_departamento"), e.S("dest_localidad"), entrega,
			e.S("entrega_detalle"), yesno(e.I("paga_destino") != 0),
			e.S("contenido"), e.I("reimpresiones"), fmtDT(e["last_printed_at"]),
			yesno(e.S("despachado_at") != ""), fmtDT(e["despachado_at"])}
		var out []string
		for _, v := range row {
			out = append(out, csvCell(v))
		}
		w.Write(out)
	}
	w.Flush()
	c.w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	c.w.Header().Set("Content-Disposition", "attachment; filename=encomiendas.csv")
	c.w.Write(buf.Bytes())
}

// ---------------- agenda ----------------

func destForm(c *ctx) Row {
	tipo := c.form("entrega_tipo")
	if tipo == "" {
		tipo = "agencia"
	}
	// normDoc y no soloDigitos (Python): editar un pasaporte le borraba la letra
	return Row{"nombre": normNombre(c.form("nombre")), "cedula": normDoc(c.form("cedula")),
		"celular": normTel(c.form("celular")), "departamento": c.trim("departamento"),
		"localidad": c.trim("localidad"), "email": normEmail(c.form("email")),
		"entrega_tipo": tipo, "entrega_detalle": c.trim("entrega_detalle")}
}

// ---------------- remitentes ----------------

func remFormBase(c *ctx) Row {
	return Row{"nombre": normNombre(c.form("nombre")), "celular": normTel(c.form("celular")),
		"localidad": c.trim("localidad"), "es_default": int64(b2i(c.has("es_default"))),
		"email_from": c.trim("email_from"), "smtp_user": c.trim("smtp_user")}
}

func remitenteCrear(c *ctx) {
	base := remFormBase(c)
	if base.S("nombre") == "" {
		c.flash("error", c.t("flash.name_required_generic"))
		c.redirect("/admin/remitentes/nuevo")
		return
	}
	base["smtp_password"] = c.form("smtp_password")
	id := crearRemitente(base)
	if logo, err := c.guardarImagen("logo", logosDir(), fmt.Sprintf("sender_%d", id), 600, true); err == nil && logo != "" {
		delete(base, "smtp_password")
		base["logo"] = logo
		actualizarRemitente(id, base)
	}
	c.flash("ok", c.t("flash.sender_saved"))
	c.redirect("/admin/remitentes")
}

func remitenteActualizar(c *ctx) {
	id, ok := c.id()
	if !ok {
		return
	}
	if getRemitente(id) == nil {
		http.NotFound(c.w, c.r)
		return
	}
	base := remFormBase(c)
	if base.S("nombre") == "" {
		c.flash("error", c.t("flash.name_required_generic"))
		c.redirect(fmt.Sprintf("/admin/remitentes/%d/editar", id))
		return
	}
	logo, err := c.guardarImagen("logo", logosDir(), fmt.Sprintf("sender_%d", id), 600, true)
	if err != nil {
		c.flash("error", err.Error())
		c.redirect(fmt.Sprintf("/admin/remitentes/%d/editar", id))
		return
	}
	if c.has("quitar_logo") {
		base["logo"] = ""
	} else if logo != "" {
		base["logo"] = logo
	} // si no, la clave no va: no se toca
	// contraseña SMTP propia: vacío = no tocar. Sin usuario propio se limpia
	// (no dejarla huérfana).
	if base.S("smtp_user") == "" {
		base["smtp_password"] = ""
	} else if pw := c.form("smtp_password"); pw != "" {
		base["smtp_password"] = pw
	}
	actualizarRemitente(id, base)
	c.flash("ok", c.t("flash.sender_updated"))
	c.redirect("/admin/remitentes")
}

// ---------------- configuración ----------------

var settingKeys = []string{
	"brand_name", "language", "timezone_offset", "origin_region", "id_validation",
	"printer", "base_url", "color_primary", "color_primary_deep", "color_accent",
	"smtp_host", "smtp_port", "smtp_security", "smtp_user", "smtp_from",
}

var colorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

func adminGuardar(c *ctx) {
	cambios := map[string]string{}
	pf := c.r.PostForm
	for _, k := range settingKeys {
		if _, ok := pf[k]; ok {
			cambios[k] = c.trim(k)
		}
	}
	// los colores se inyectan en un <style>: sólo #rrggbb válido
	for _, k := range []string{"color_primary", "color_primary_deep", "color_accent"} {
		if v, ok := cambios[k]; ok && !colorRe.MatchString(v) {
			delete(cambios, k)
		}
	}
	for _, k := range []string{"smtp_enabled", "notify_on_print", "notify_on_dispatch"} {
		cambios[k] = strconv.Itoa(b2i(c.has(k)))
	}
	for _, k := range []string{"regions", "agencies"} { // textarea, una por línea → JSON
		if _, ok := pf[k]; ok {
			l := parseLista(strings.ReplaceAll(c.form(k), "\r", ""))
			if l == nil {
				l = []string{}
			}
			cambios[k] = jsonList(l)
		}
	}
	// contraseñas: vacío = no tocar; se guardan cifradas at-rest
	for _, k := range []string{"smtp_password"} {
		if pw := c.form(k); pw != "" {
			cambios[k] = enc(pw)
		}
	}
	// contraseña de acceso: HASHEADA (no hace falta leerla de vuelta)
	if c.has("quitar_auth") {
		cambios["auth_password_hash"] = ""
	} else if pw := c.form("auth_password"); pw != "" {
		cambios["auth_password_hash"] = hashPassword(pw)
	}
	if logo, err := c.guardarImagen("logo", logosDir(), "brand", 600, true); err == nil && logo != "" {
		cambios["logo"] = logo
	} else if c.has("quitar_logo") {
		cambios["logo"] = ""
	}
	setSettings(cambios)
	c.flash("ok", c.t("flash.settings_saved"))
	c.redirect("/admin")
}

func adminTestEmail(c *ctx) {
	to := strings.TrimSpace(getSetting("smtp_user"))
	if to == "" {
		to = strings.TrimSpace(getSetting("smtp_from"))
	}
	if to == "" {
		c.flash("error", c.t("flash.test_email_no_addr"))
		c.redirect("/admin")
		return
	}
	brand := getSetting("brand_name")
	if brand == "" {
		brand = "Encomiendas"
	}
	if err := enviarMailFn(to, c.t("email.test_subject", "brand", brand), c.t("email.test_body", "brand", brand), "", cuentaSMTP{}); err != nil {
		c.flash("error", c.t("flash.email_failed", "msg", err))
	} else {
		c.flash("ok", c.t("flash.test_email_ok", "to", to))
	}
	c.redirect("/admin")
}
