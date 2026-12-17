// Acceso a SQLite: histórico de envíos, agenda, remitentes y configuración.
//
// La configuración (marca, idioma, regiones, agencias, impresora, SMTP, etc.)
// vive en la tabla `settings` (clave/valor) y se siembra con defaults en el
// primer arranque; todo es editable desde la Admin UI sin tocar código.
package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

// Row es una fila como mapa columna→valor: las plantillas acceden por el mismo
// nombre de columna. NULL se lee como "" (así nunca se imprime "<no value>").
type Row map[string]any

func (r Row) S(k string) string {
	if r == nil {
		return ""
	}
	switch v := r[k].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func (r Row) I(k string) int64 {
	if r == nil {
		return 0
	}
	switch v := r[k].(type) {
	case int64:
		return v
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}

var (
	dbPath  = envOr("ETIQUETAS_DB", "/data/etiquetas.db")
	dataDir string
	db      *sql.DB
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

var defaultRegions = []string{
	"Artigas", "Canelones", "Cerro Largo", "Colonia", "Durazno", "Flores",
	"Florida", "Lavalleja", "Maldonado", "Montevideo", "Paysandú",
	"Río Negro", "Rivera", "Rocha", "Salto", "San José", "Soriano",
	"Tacuarembó", "Treinta y Tres",
}

var defaultAgencies = []string{
	"DAC", "Nordeste", "Turismar", "Agencia Central", "COT", "Núñez",
	"EGA", "Cynsa", "Copay", "Rutas del Sol", "CUT Corporation",
	"Chadre", "Agencia Minuano", "Sabelín", "Cita",
}

func jsonList(l []string) string {
	b, _ := json.Marshal(l)
	return string(b)
}

// Defaults de cada setting. El seed los inserta con INSERT OR IGNORE: agregar
// una clave acá la siembra sin migración de esquema.
var defaultSettings = map[string]string{
	"brand_name":         "Encomiendas",
	"language":           "es",
	"timezone_offset":    "-3",
	"origin_region":      "Montevideo",
	"id_validation":      "uy_ci",
	"printer":            envOr("PRINTER", ""),
	"base_url":           envOr("BASE_URL", "http://localhost:8088"),
	"color_primary":      "#127C66",
	"color_primary_deep": "#0E6552",
	"color_accent":       "#B5872E",
	"logo":               "",
	"regions":            jsonList(defaultRegions),
	"agencies":           jsonList(defaultAgencies),
	"smtp_enabled":       "0",
	"smtp_host":          "",
	"smtp_port":          "587",
	"smtp_security":      "starttls",
	"smtp_user":          "",
	"smtp_password":      "",
	"smtp_from":          "",
	"notify_on_print":    "1",
	"notify_on_dispatch": "1",
	"auth_password_hash": "",
	// botón que deja data/limpiar-cabezal para que un servicio del host limpie el cabezal
	"head_clean_button": "0",
}

const schema = `
CREATE TABLE IF NOT EXISTS envios (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at        TEXT NOT NULL,
    rem_nombre        TEXT,
    rem_celular       TEXT,
    dest_nombre       TEXT NOT NULL,
    dest_cedula       TEXT,
    dest_celular      TEXT,
    dest_departamento TEXT,
    entrega_tipo      TEXT NOT NULL,
    entrega_detalle   TEXT,
    paga_destino      INTEGER NOT NULL DEFAULT 0,
    contenido         TEXT,
    notas             TEXT,
    incluir_qr        INTEGER NOT NULL DEFAULT 1,
    incluir_firma     INTEGER NOT NULL DEFAULT 1,
    gris              INTEGER NOT NULL DEFAULT 0,
    reimpresiones     INTEGER NOT NULL DEFAULT 0,
    last_printed_at   TEXT
);
CREATE TABLE IF NOT EXISTS destinatarios (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at      TEXT NOT NULL,
    nombre          TEXT NOT NULL,
    cedula          TEXT,
    celular         TEXT,
    departamento    TEXT,
    entrega_tipo    TEXT,
    entrega_detalle TEXT
);
CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT
);
CREATE TABLE IF NOT EXISTS remitentes (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at    TEXT NOT NULL,
    nombre        TEXT NOT NULL,
    celular       TEXT,
    localidad     TEXT,
    logo          TEXT,
    es_default    INTEGER NOT NULL DEFAULT 0,
    email_from    TEXT,
    smtp_user     TEXT,
    smtp_password TEXT
);`

// Columnas agregadas después del esquema inicial → migración idempotente.
var columnasExtra = map[string][][2]string{
	"envios": {
		{"rem_nombre", "TEXT"}, {"rem_celular", "TEXT"}, {"rem_localidad", "TEXT"},
		{"rem_logo", "TEXT"}, {"rem_id", "INTEGER"},
		{"incluir_qr", "INTEGER NOT NULL DEFAULT 1"},
		{"incluir_firma", "INTEGER NOT NULL DEFAULT 1"},
		{"gris", "INTEGER NOT NULL DEFAULT 0"},
		{"despachado_at", "TEXT"}, {"ticket_foto", "TEXT"},
		{"dest_localidad", "TEXT"}, {"dest_email", "TEXT"},
	},
	"destinatarios": {{"localidad", "TEXT"}, {"email", "TEXT"}},
	"remitentes":    {{"email_from", "TEXT"}, {"smtp_user", "TEXT"}, {"smtp_password", "TEXT"}},
}

func initDB() error {
	dataDir = filepath.Dir(dbPath)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	var err error
	// busy_timeout: requests concurrentes que escriben esperan en vez de "database is locked"
	db, err = sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	if _, err = db.Exec(schema); err != nil {
		return err
	}
	for tabla, cols := range columnasExtra {
		existentes := map[string]bool{}
		for _, r := range query("SELECT name FROM pragma_table_info(?)", tabla) {
			existentes[r.S("name")] = true
		}
		for _, c := range cols {
			if !existentes[c[0]] {
				if _, err = db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", tabla, c[0], c[1])); err != nil {
					return err
				}
			}
		}
	}
	for k, v := range defaultSettings {
		if _, err = db.Exec("INSERT OR IGNORE INTO settings(key, value) VALUES (?, ?)", k, v); err != nil {
			return err
		}
	}
	invalidarSettings()
	return nil
}

// query devuelve todas las filas como []Row. Un error de SQLite (base
// bloqueada, disco lleno) entra en pánico: el router lo convierte en un 500 en
// vez de seguir como si la operación hubiera salido bien.
func query(q string, args ...any) []Row {
	rows, err := db.Query(q, args...)
	if err != nil {
		panic(fmt.Errorf("sql: %w (%s)", err, q))
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []Row
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			panic(fmt.Errorf("sql scan: %w", err))
		}
		r := Row{}
		for i, c := range cols {
			switch v := vals[i].(type) {
			case nil:
				r[c] = ""
			case []byte:
				r[c] = string(v)
			default:
				r[c] = v
			}
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		panic(fmt.Errorf("sql rows: %w", err))
	}
	return out
}

func queryRow(q string, args ...any) Row {
	if rs := query(q, args...); len(rs) > 0 {
		return rs[0]
	}
	return nil
}

func dbExec(q string, args ...any) int64 {
	res, err := db.Exec(q, args...)
	if err != nil {
		panic(fmt.Errorf("sql: %w (%s)", err, q))
	}
	id, _ := res.LastInsertId()
	return id
}

// nullable: "" → NULL (para columnas que antes quedaban NULL desde Python).
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------------- fechas ----------------

func tz() *time.Location {
	h, err := strconv.ParseFloat(getSetting("timezone_offset"), 64)
	if err != nil {
		h = -3
	}
	return time.FixedZone("", int(h*3600))
}

const isoLayout = "2006-01-02T15:04:05-07:00"

func nowISO() string { return time.Now().In(tz()).Format(isoLayout) }

// fmtDT: ISO → "dd/mm/YYYY HH:MM" en la zona guardada (sin convertir).
func fmtDT(v any) string {
	s, _ := v.(string)
	if s == "" {
		return ""
	}
	for _, l := range []string{isoLayout, "2006-01-02T15:04:05.999999-07:00", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(l, s); err == nil {
			return t.Format("02/01/2006 15:04")
		}
	}
	return s
}

// ---------------- normalización ----------------

// normNombre: "JUAN  perez" → "Juan Perez".
func normNombre(s string) string {
	ws := strings.Fields(s)
	for i, w := range ws {
		r := []rune(strings.ToLower(w))
		r[0] = unicode.ToUpper(r[0])
		ws[i] = string(r)
	}
	return strings.Join(ws, " ")
}

func soloDigitos(s string) string {
	var b strings.Builder
	for _, c := range s {
		if unicode.IsDigit(c) {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// normTel conserva un '+' inicial y deja sólo dígitos.
func normTel(s string) string {
	s = strings.TrimSpace(s)
	d := soloDigitos(s)
	if strings.HasPrefix(s, "+") && d != "" {
		return "+" + d
	}
	return d
}

// normEmail: sin espacios ni CR/LF (header injection) y con typos corregidos.
func normEmail(s string) string {
	e, _ := fixEmail(strings.Join(strings.Fields(s), ""))
	return e
}

// normDoc es la MISMA normalización que sqlNorm hace en SQL. soloDigitos no
// sirve para comparar documentos con letra (pasaporte "A22018728").
func normDoc(s string) string {
	return strings.ToUpper(strings.NewReplacer(".", "", "-", "", " ", "", "+", "").Replace(s))
}

func sqlNorm(col string) string {
	return "REPLACE(REPLACE(REPLACE(REPLACE(" + col + ",'.',''),'-',''),' ',''),'+','')"
}

// ---------------- envíos ----------------

func crearEnvio(d Row) int64 {
	return dbExec(`INSERT INTO envios
	   (created_at, rem_nombre, rem_celular, rem_localidad, rem_logo, rem_id,
	    dest_nombre, dest_cedula, dest_celular, dest_departamento,
	    dest_localidad, dest_email, entrega_tipo, entrega_detalle,
	    paga_destino, contenido, notas, incluir_qr, incluir_firma, gris)
	   VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		nowISO(), d.S("rem_nombre"), d.S("rem_celular"), d.S("rem_localidad"),
		nullable(d.S("rem_logo")), d["rem_id"],
		d.S("dest_nombre"), d.S("dest_cedula"), d.S("dest_celular"), d.S("dest_departamento"),
		d.S("dest_localidad"), d.S("dest_email"), d.S("entrega_tipo"), d.S("entrega_detalle"),
		d.I("paga_destino"), d.S("contenido"), d.S("notas"),
		d.I("incluir_qr"), d.I("incluir_firma"), d.I("gris"))
}

func getEnvio(id int64) Row { return queryRow("SELECT * FROM envios WHERE id=?", id) }

func marcarImpreso(id int64, primera bool) {
	if primera {
		dbExec("UPDATE envios SET last_printed_at=? WHERE id=?", nowISO(), id)
	} else {
		dbExec("UPDATE envios SET reimpresiones=reimpresiones+1, last_printed_at=? WHERE id=?", nowISO(), id)
	}
}

// marcarDespachado conserva la fecha del PRIMER despacho (COALESCE). foto ""
// = no tocar la foto.
func marcarDespachado(id int64, foto string) {
	if foto != "" {
		dbExec("UPDATE envios SET despachado_at=COALESCE(despachado_at, ?), ticket_foto=? WHERE id=?", nowISO(), foto, id)
	} else {
		dbExec("UPDATE envios SET despachado_at=COALESCE(despachado_at, ?) WHERE id=?", nowISO(), id)
	}
}

func revertirDespacho(id int64) { dbExec("UPDATE envios SET despachado_at=NULL WHERE id=?", id) }
func eliminarEnvio(id int64)    { dbExec("DELETE FROM envios WHERE id=?", id) }

// Fecha como dd/mm/aaaa por slicing del ISO, para buscar tal como se muestra.
const fechaDDMMAAAA = "substr(created_at,9,2)||'/'||substr(created_at,6,2)||'/'||substr(created_at,1,4)"

func listarEnvios(q string, limit int) []Row {
	s := "SELECT * FROM envios"
	var args []any
	if q != "" {
		s += " WHERE dest_nombre LIKE ? OR dest_cedula LIKE ? OR dest_departamento LIKE ? OR created_at LIKE ? OR " + fechaDDMMAAAA + " LIKE ?"
		like := "%" + q + "%"
		args = []any{like, like, like, like, like}
	}
	return query(s+" ORDER BY id DESC LIMIT ?", append(args, limit)...)
}

// autocompletarDestinatario busca por cédula o celular, primero en la agenda y
// después en envíos previos. Devuelve claves uniformes (nombre, cedula, …).
func autocompletarDestinatario(cedula, celular string) Row {
	ced, cel := normDoc(cedula), normDoc(celular)
	if ced == "" && cel == "" {
		return nil
	}
	ag := "SELECT nombre, cedula, celular, departamento, localidad, email, entrega_tipo, entrega_detalle FROM destinatarios WHERE UPPER(%s)=? ORDER BY id DESC LIMIT 1"
	en := "SELECT dest_nombre AS nombre, dest_cedula AS cedula, dest_celular AS celular, dest_departamento AS departamento, dest_localidad AS localidad, dest_email AS email, entrega_tipo, entrega_detalle FROM envios WHERE UPPER(%s)=? ORDER BY id DESC LIMIT 1"
	type intento struct{ q, v string }
	var is []intento
	if ced != "" {
		is = append(is, intento{fmt.Sprintf(ag, sqlNorm("cedula")), ced})
	}
	if cel != "" {
		is = append(is, intento{fmt.Sprintf(ag, sqlNorm("celular")), cel})
	}
	if ced != "" {
		is = append(is, intento{fmt.Sprintf(en, sqlNorm("dest_cedula")), ced})
	}
	if cel != "" {
		is = append(is, intento{fmt.Sprintf(en, sqlNorm("dest_celular")), cel})
	}
	for _, i := range is {
		if r := queryRow(i.q, i.v); r != nil {
			return r
		}
	}
	return nil
}

// ---------------- agenda de destinatarios ----------------

func crearDestinatario(d Row) int64 {
	return dbExec("INSERT INTO destinatarios (created_at, nombre, cedula, celular, departamento, localidad, email, entrega_tipo, entrega_detalle) VALUES (?,?,?,?,?,?,?,?,?)",
		nowISO(), d.S("nombre"), d.S("cedula"), d.S("celular"), d.S("departamento"),
		d.S("localidad"), d.S("email"), nullable(d.S("entrega_tipo")), nullable(d.S("entrega_detalle")))
}

func actualizarDestinatario(id int64, d Row) {
	dbExec("UPDATE destinatarios SET nombre=?, cedula=?, celular=?, departamento=?, localidad=?, email=?, entrega_tipo=?, entrega_detalle=? WHERE id=?",
		d.S("nombre"), d.S("cedula"), d.S("celular"), d.S("departamento"),
		d.S("localidad"), d.S("email"), nullable(d.S("entrega_tipo")), nullable(d.S("entrega_detalle")), id)
}

func getDestinatario(id int64) Row {
	return queryRow("SELECT * FROM destinatarios WHERE id=?", id)
}

func listarDestinatarios(q string) []Row {
	s := "SELECT * FROM destinatarios"
	var args []any
	if q != "" {
		s += " WHERE nombre LIKE ? OR cedula LIKE ? OR departamento LIKE ?"
		like := "%" + q + "%"
		args = []any{like, like, like}
	}
	return query(s+" ORDER BY nombre COLLATE NOCASE", args...)
}

func eliminarDestinatario(id int64) { dbExec("DELETE FROM destinatarios WHERE id=?", id) }

// destinatarioPorCedula compara el documento normalizado entero. Sin fallback
// por sólo-dígitos (Python lo tenía): el pasaporte A22018728 matcheaba la
// cédula 22018728 de otra persona y el import le pisaba la ficha.
func destinatarioPorCedula(cedula string) Row {
	doc := normDoc(cedula)
	if doc == "" {
		return nil
	}
	return queryRow("SELECT * FROM destinatarios WHERE UPPER("+sqlNorm("cedula")+") = ? ORDER BY id DESC LIMIT 1", doc)
}

// agendarDesdeEnvio hace upsert por cédula a partir de los datos de un envío.
func agendarDesdeEnvio(d Row) {
	dest := Row{
		"nombre": d.S("dest_nombre"), "cedula": d.S("dest_cedula"), "celular": d.S("dest_celular"),
		"departamento": d.S("dest_departamento"), "localidad": d.S("dest_localidad"),
		"email": d.S("dest_email"), "entrega_tipo": d.S("entrega_tipo"), "entrega_detalle": d.S("entrega_detalle"),
	}
	if dest.S("cedula") != "" {
		if ex := destinatarioPorCedula(dest.S("cedula")); ex != nil {
			actualizarDestinatario(ex.I("id"), dest)
			return
		}
	}
	crearDestinatario(dest)
}

// ---------------- settings ----------------

// sessionSecret: clave de firma de la sesión, estable entre reinicios. Va a un
// archivo junto a la base y NO a `settings`, que se inyecta entero en las
// plantillas (un secreto ahí queda a un {{.s.x}} de salir impreso).
func sessionSecret() string {
	if v := os.Getenv("SECRET_KEY"); v != "" {
		return v
	}
	ruta := filepath.Join(dataDir, "session.key")
	if b, err := os.ReadFile(ruta); err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b))
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	val := base64.RawURLEncoding.EncodeToString(raw)
	os.WriteFile(ruta, []byte(val), 0o600)
	return val
}

// ponytail: un solo proceso → cache simple que se invalida al escribir.
var (
	settingsMu    sync.Mutex
	settingsCache map[string]string
)

func invalidarSettings() {
	settingsMu.Lock()
	settingsCache = nil
	settingsMu.Unlock()
}

func allSettings() map[string]string {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if settingsCache == nil {
		m := map[string]string{}
		for k, v := range defaultSettings {
			m[k] = v
		}
		for _, r := range query("SELECT key, value FROM settings") {
			m[r.S("key")] = r.S("value")
		}
		settingsCache = m
	}
	return settingsCache
}

func getSetting(k string) string { return allSettings()[k] }

func setSettings(m map[string]string) {
	for k, v := range m {
		dbExec("INSERT INTO settings(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", k, v)
	}
	invalidarSettings()
}

func truthy(s string) bool {
	switch strings.TrimSpace(s) {
	case "1", "true", "True", "on", "yes":
		return true
	}
	return false
}

func getBool(k string) bool { return truthy(getSetting(k)) }

// parseLista acepta JSON (como se guarda) o una entrada por línea.
func parseLista(raw string) []string {
	raw = strings.TrimSpace(raw)
	var out []string
	if strings.HasPrefix(raw, "[") {
		var l []any
		if json.Unmarshal([]byte(raw), &l) == nil {
			for _, x := range l {
				if s := strings.TrimSpace(fmt.Sprint(x)); s != "" {
					out = append(out, s)
				}
			}
			return out
		}
	}
	for _, ln := range strings.Split(raw, "\n") {
		if s := strings.TrimSpace(ln); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func getRegions() []string  { return parseLista(getSetting("regions")) }
func getAgencies() []string { return parseLista(getSetting("agencies")) }

// ---------------- remitentes ----------------

func crearRemitente(r Row) int64 {
	return dbExec("INSERT INTO remitentes (created_at, nombre, celular, localidad, logo, es_default, email_from, smtp_user, smtp_password) VALUES (?,?,?,?,?,?,?,?,?)",
		nowISO(), r.S("nombre"), r.S("celular"), r.S("localidad"), nullable(r.S("logo")),
		r.I("es_default"), r.S("email_from"), r.S("smtp_user"), enc(r.S("smtp_password")))
}

// actualizarRemitente: logo y smtp_password se escriben sólo si la clave está
// en el mapa (ausente = no tocar; "" = borrar; valor = setear).
func actualizarRemitente(id int64, r Row) {
	sets := []string{"nombre=?", "celular=?", "localidad=?", "es_default=?", "email_from=?", "smtp_user=?"}
	args := []any{r.S("nombre"), r.S("celular"), r.S("localidad"), r.I("es_default"), r.S("email_from"), r.S("smtp_user")}
	if v, ok := r["logo"]; ok {
		sets, args = append(sets, "logo=?"), append(args, v)
	}
	if v, ok := r["smtp_password"].(string); ok {
		sets, args = append(sets, "smtp_password=?"), append(args, enc(v))
	}
	dbExec("UPDATE remitentes SET "+strings.Join(sets, ", ")+" WHERE id=?", append(args, id)...)
}

func getRemitente(id int64) Row { return queryRow("SELECT * FROM remitentes WHERE id=?", id) }

func listarRemitentes() []Row {
	return query("SELECT * FROM remitentes ORDER BY es_default DESC, nombre COLLATE NOCASE")
}

func remitenteDefault() Row {
	return queryRow("SELECT * FROM remitentes ORDER BY es_default DESC, id ASC LIMIT 1")
}

func eliminarRemitente(id int64) { dbExec("DELETE FROM remitentes WHERE id=?", id) }
