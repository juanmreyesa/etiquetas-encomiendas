package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// La base de los tests va SIEMPRE a un directorio temporal: nunca a la de
// ETIQUETAS_DB del entorno (así se pisó la de prod el 2026-11-27).
func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "etq-test")
	dbPath = filepath.Join(dir, "etiquetas.db")
	os.Setenv("PATH", dir) // sin `lp` real: nunca imprimir en un test
	os.WriteFile(filepath.Join(dir, "lp"), []byte("#!/bin/sh\necho request id is test-1\n"), 0o755)
	if err := initDB(); err != nil {
		panic(err)
	}
	secretKey = []byte("test")
	cargarPlantillas()
	registrarRutas()
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// Valores generados por la versión Python (cryptography / werkzeug): lo que ya
// está guardado en una base existente se tiene que seguir leyendo.
func TestCompatibilidadPython(t *testing.T) {
	t.Setenv("ETIQUETAS_SECRET", "clave-de-prueba")
	tok := "gAAAAABrIvMRjzJk9-DxQOKnqItx1EBFzp0ivLZy13Uu5U92tSnhGReHGBrFTxiufZAHv4NNiabvFD1ZPpkuTd-bJmWflEkygnGWLvp3WvqPB4rq1RrSu_U="
	if got := dec(tok); got != "contraseña-smtp" {
		t.Fatalf("fernet python: %q", got)
	}
	if dec("texto plano viejo") != "texto plano viejo" || dec(enc("ida y vuelta")) != "ida y vuelta" {
		t.Fatal("enc/dec")
	}
	for _, h := range []string{
		"scrypt:32768:8:1$2nInwl7LHLArKuQ9$69596270afb72c8cd3bac92f9d6715ae93f86311e6fb303235a99db7c0b145abc99bc61af804f2d59bea19a86b0c4f968e52f33a638215f9c305bc885d05ab2a",
		"pbkdf2:sha256:1000000$obanL4aUsqKaGBJk$b24da06b0a6e4e097e1f13428ab10cc5f34f979fddc02846375936710c8103b6",
		hashPassword("secreta"),
	} {
		if !checkPassword(h, "secreta") || checkPassword(h, "otra") {
			t.Fatalf("hash %s", h[:20])
		}
	}
}

func TestNormalizacion(t *testing.T) {
	casos := map[string][2]string{
		"nombre":   {normNombre("  juan  PÉREZ "), "Juan Pérez"},
		"tel":      {normTel("+598 98 111-222"), "+59898111222"},
		"doc":      {normDoc("a22.018-728"), "A22018728"},
		"gmail":    {normEmail(" x@gmial.con "), "x@gmail.com"},
		"gmail.uy": {normEmail("x@gmail.com.uy"), "x@gmail.com"},
		"hotmial":  {normEmail("x@Hotmial.com"), "x@hotmail.com"},
		"propio":   {normEmail("x@mail.empresa.com.uy"), "x@mail.empresa.com.uy"},
		"icloud":   {normEmail("x@icloud.co.uk"), "x@icloud.co.uk"},
		"fecha":    {fmtDT("2026-12-16T14:40:34-03:00"), "16/12/2026 14:40"},
		"csv":      {csvCell("=HYPERLINK(1)") + csvCell("Ana"), "'=HYPERLINK(1)Ana"},
	}
	for k, c := range casos {
		if c[0] != c[1] {
			t.Errorf("%s: %q, quería %q", k, c[0], c[1])
		}
	}
}

func do(t *testing.T, method, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestFlujoEnvio(t *testing.T) {
	for _, p := range []string{"/", "/admin", "/destinatarios", "/admin/remitentes", "/envios", "/envios.csv", "/health"} {
		if w := do(t, "GET", p, nil); w.Code != 200 {
			t.Fatalf("GET %s: %d", p, w.Code)
		}
	}
	rid := crearRemitente(Row{"nombre": "Acme", "celular": "099", "localidad": "MVD", "es_default": int64(1)})
	if w := do(t, "POST", "/envios", url.Values{"dest_nombre": {"x"}, "dest_departamento": {"Montevideo"}}); w.Header().Get("Location") != "/" {
		t.Fatal("el guard de origen no bloqueó")
	}
	w := do(t, "POST", "/envios", url.Values{"remitente_id": {itoa(rid)}, "dest_nombre": {"juan  PEREZ"},
		"dest_cedula": {"1.234.567-2"}, "dest_departamento": {"Canelones"}, "entrega_tipo": {"agencia"},
		"incluir_qr": {"on"}, "salida": {"impresora"}})
	e := listarEnvios("", 1)[0]
	if w.Header().Get("Location") != "/envios/"+itoa(e.I("id")) || e.S("dest_nombre") != "Juan Perez" ||
		e.S("dest_cedula") != "12345672" || e.S("rem_nombre") != "Acme" || e.S("last_printed_at") == "" {
		t.Fatalf("crear: %v %v", w.Header(), e)
	}
	if w := do(t, "GET", "/envios/"+itoa(e.I("id"))+"/pdf", nil); !bytes.HasPrefix(w.Body.Bytes(), []byte("%PDF")) {
		t.Fatal("pdf")
	}

	// despacho con foto de 3000x2000: se guarda achicada a 1600
	var foto bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 3000, 2000))
	img.Set(0, 0, color.White)
	jpeg.Encode(&foto, img, nil)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("ticket", "t.jpg")
	fw.Write(foto.Bytes())
	mw.Close()
	req := httptest.NewRequest("POST", "/envios/"+itoa(e.I("id"))+"/despachar", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	mux.ServeHTTP(httptest.NewRecorder(), req)
	e = getEnvio(e.I("id"))
	f, err := os.Open(filepath.Join(ticketsDir(), e.S("ticket_foto")))
	if err != nil || e.S("despachado_at") == "" {
		t.Fatalf("despacho: %v %v", err, e)
	}
	cfg, _, _ := image.DecodeConfig(f)
	f.Close()
	if cfg.Width != 1600 {
		t.Fatalf("foto %dx%d", cfg.Width, cfg.Height)
	}

	// color inválido no entra al <style>
	do(t, "POST", "/admin", url.Values{"color_primary": {"red}body{display:none"}})
	if getSetting("color_primary") != "#127C66" {
		t.Fatal("color inválido guardado")
	}
}

func TestAcceso(t *testing.T) {
	setSettings(map[string]string{"auth_password_hash": hashPassword("buena")})
	defer setSettings(map[string]string{"auth_password_hash": ""})
	if w := do(t, "GET", "/envios", nil); w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Fatal("sin sesión no redirige al login")
	}
	if w := do(t, "GET", "/api/destinatario?cedula=1", nil); w.Code != 401 {
		t.Fatal("la api no da 401")
	}
	antes := len(listarDestinatarios(""))
	do(t, "POST", "/destinatarios", url.Values{"nombre": {"Colado"}})
	if len(listarDestinatarios("")) != antes {
		t.Fatal("un POST sin sesión ejecutó la acción")
	}
	if w := do(t, "POST", "/login", url.Values{"clave": {"mala"}}); w.Code != 200 {
		t.Fatal("clave mala no vuelve al form")
	}
	w := do(t, "POST", "/login", url.Values{"clave": {"buena"}, "next": {"//evil.example"}})
	ck := w.Result().Cookies()
	if w.Header().Get("Location") != "/" || len(ck) == 0 || !ck[0].HttpOnly || ck[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("login: %v %v", w.Header(), ck)
	}
	if w := do(t, "GET", "/envios", nil, ck[0]); w.Code != 200 {
		t.Fatal("con sesión no entra")
	}
	ck[0].Value = "x" + ck[0].Value // firma rota
	if w := do(t, "GET", "/envios", nil, ck[0]); w.Code != 302 {
		t.Fatal("aceptó una cookie adulterada")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Una subida cortada a mitad de camino (se cayó el WiFi) NO puede marcar el
// envío como despachado: era el escenario real de las fotos perdidas.
func TestSubidaCortadaNoDespacha(t *testing.T) {
	id := crearEnvio(Row{"dest_nombre": "Corte", "entrega_tipo": "agencia"})
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("ticket", "t.jpg")
	fw.Write(bytes.Repeat([]byte{0xff}, 4096)) // sin cerrar el multipart
	req := httptest.NewRequest("POST", "/envios/"+itoa(id)+"/despachar", bytes.NewReader(body.Bytes()))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if getEnvio(id).S("despachado_at") != "" || w.Code != http.StatusBadRequest {
		t.Fatalf("subida cortada: %d, despachado=%q", w.Code, getEnvio(id).S("despachado_at"))
	}
}

// Si SQLite falla, la respuesta es un error, no un "guardado".
func TestErrorDeBaseNoEsExito(t *testing.T) {
	db.Exec("CREATE TRIGGER falla BEFORE INSERT ON destinatarios WHEN NEW.nombre='Falla' BEGIN SELECT RAISE(ABORT,'x'); END")
	defer db.Exec("DROP TRIGGER falla")
	w := do(t, "POST", "/destinatarios", url.Values{"nombre": {"falla"}})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("error de base devolvió %d (%s)", w.Code, w.Header().Get("Location"))
	}
}

// Un form urlencoded que no se pudo leer entero no puede guardarse como vacío:
// /admin apagaría los avisos (checkboxes ausentes = 0) y diría "guardado".
func TestFormIlegibleNoPisaSettings(t *testing.T) {
	setSettings(map[string]string{"notify_on_dispatch": "1"})
	req := httptest.NewRequest("POST", "/admin", strings.NewReader("brand_name="+strings.Repeat("x", 17<<20)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mux.ServeHTTP(httptest.NewRecorder(), req)
	if getSetting("notify_on_dispatch") != "1" {
		t.Fatal("un form ilegible apagó los avisos")
	}
}

// Heredados de Python (auditoría de Codex, ronda 3): un pasaporte no es la
// cédula con los mismos dígitos, ni pierde la letra al editarlo.
func TestPasaporteNoEsCedula(t *testing.T) {
	ced := crearDestinatario(Row{"nombre": "Dueño Cédula", "cedula": "22018728"})
	if r := destinatarioPorCedula("A22018728"); r != nil && r.I("id") == ced {
		t.Fatal("el pasaporte matcheó la cédula numérica de otra persona")
	}
	if r := destinatarioPorCedula("2.201.872-8"); r == nil || r.I("id") != ced {
		t.Fatal("la misma cédula con puntos y guión no matchea")
	}
	do(t, "POST", "/destinatarios/"+itoa(ced), url.Values{"nombre": {"Dueño"}, "cedula": {"a22.018.728"}})
	if got := getDestinatario(ced).S("cedula"); got != "A22018728" {
		t.Fatalf("editar guardó %q", got)
	}
}

func TestArchivoConfig(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ETIQUETAS_CONFIG", ruta)
	os.WriteFile(ruta, []byte(`{"settings": {"printer": "Cola_X", "regions": ["Norte", "Sur"],
		"smtp_password": "s3creta", "head_clean_button": true, "timezone_offset": -5},
		"remitentes": [{"nombre": "ana  GOMEZ", "celular": "099 1", "es_default": true, "smtp_password": "x"}]}`), 0o600)
	if err := aplicarConfig(); err != nil {
		t.Fatal(err)
	}
	if getSetting("printer") != "Cola_X" || !getBool("head_clean_button") || getSetting("timezone_offset") != "-5" ||
		strings.Join(getRegions(), ",") != "Norte,Sur" || dec(getSetting("smtp_password")) != "s3creta" ||
		getSetting("smtp_password") == "s3creta" {
		t.Fatalf("settings: %v", allSettings())
	}
	if r := remitenteDefault(); r.S("nombre") != "Ana Gomez" || dec(r.S("smtp_password")) != "x" {
		t.Fatalf("remitente: %v", r)
	}
	if err := aplicarConfig(); err != nil || len(query("SELECT id FROM remitentes WHERE nombre='Ana Gomez'")) != 1 {
		t.Fatal("reaplicar duplica el remitente")
	}
	b, _ := exportarConfig()
	if !strings.Contains(string(b), `"printer": "Cola_X"`) || !strings.Contains(string(b), `"s3creta"`) {
		t.Fatalf("export: %s", b)
	}
	os.WriteFile(ruta, []byte(`{"settings": {"printr": "typo"}}`), 0o600)
	if aplicarConfig() == nil {
		t.Fatal("clave con typo aceptada")
	}
}
