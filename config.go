package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Archivo de configuración opcional (ETIQUETAS_CONFIG, o data/config.json si
// existe). Se aplica en cada arranque y gana sobre lo guardado en /admin para
// las claves que trae: sirve para tener la configuración de una instalación
// fuera de la base y del repo. `etiquetas export-config` genera uno desde la
// base actual.
type archivoConfig struct {
	Settings   map[string]any   `json:"settings"`
	Remitentes []map[string]any `json:"remitentes"`
}

func rutaConfig() string {
	if p := os.Getenv("ETIQUETAS_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(dataDir, "config.json")
}

func aplicarConfig() error {
	ruta := rutaConfig()
	b, err := os.ReadFile(ruta)
	if os.IsNotExist(err) && os.Getenv("ETIQUETAS_CONFIG") == "" {
		return nil // sin archivo: todo se maneja desde /admin
	}
	if err != nil {
		return err
	}
	var cfg archivoConfig
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return fmt.Errorf("%s: %w", ruta, err)
	}
	cambios := map[string]string{}
	for k, v := range cfg.Settings {
		if _, ok := defaultSettings[k]; !ok || k == "auth_password_hash" {
			return fmt.Errorf("%s: setting desconocido %q", ruta, k)
		}
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case bool:
			s = fmt.Sprint(b2i(x))
		case []any:
			l := make([]string, len(x))
			for i, e := range x {
				l[i] = fmt.Sprint(e)
			}
			s = jsonList(l)
		default:
			s = fmt.Sprint(x) // números
		}
		if k == "smtp_password" {
			s = enc(s)
		}
		cambios[k] = s
	}
	setSettings(cambios)
	for _, r := range cfg.Remitentes {
		row := Row{}
		for k, v := range r {
			switch k {
			case "nombre", "celular", "localidad", "logo", "email_from", "smtp_user", "smtp_password":
				row[k] = strings.TrimSpace(fmt.Sprint(v))
			case "es_default":
				d, _ := v.(bool)
				row[k] = int64(b2i(d))
			default:
				return fmt.Errorf("%s: campo de remitente desconocido %q", ruta, k)
			}
		}
		row["nombre"], row["celular"] = normNombre(row.S("nombre")), normTel(row.S("celular"))
		if row.S("nombre") == "" {
			return fmt.Errorf("%s: remitente sin nombre", ruta)
		}
		if row.I("es_default") == 1 {
			dbExec("UPDATE remitentes SET es_default=0")
		}
		// upsert por nombre; los remitentes que no están en el archivo no se tocan
		if ex := queryRow("SELECT id FROM remitentes WHERE nombre=? COLLATE NOCASE", row.S("nombre")); ex != nil {
			actualizarRemitente(ex.I("id"), row)
		} else {
			crearRemitente(row)
		}
	}
	logf("configuración aplicada desde %s (%d settings, %d remitentes)", ruta, len(cambios), len(cfg.Remitentes))
	return nil
}

// exportarConfig vuelca lo guardado en la base (con contraseñas SMTP en claro:
// guardalo con permisos 600 y fuera del repo).
func exportarConfig() ([]byte, error) {
	cfg := archivoConfig{Settings: map[string]any{}}
	for _, r := range query("SELECT key, value FROM settings ORDER BY key") {
		k, v := r.S("key"), r.S("value")
		if _, ok := defaultSettings[k]; !ok || k == "auth_password_hash" || v == defaultSettings[k] {
			continue // sólo lo que difiere del default
		}
		switch k {
		case "smtp_password":
			v = dec(v)
		case "regions", "agencies":
			cfg.Settings[k] = parseLista(v)
			continue
		}
		cfg.Settings[k] = v
	}
	for _, r := range listarRemitentes() {
		m := map[string]any{"nombre": r.S("nombre"), "es_default": r.I("es_default") == 1}
		for _, k := range []string{"celular", "localidad", "logo", "email_from", "smtp_user"} {
			if v := r.S(k); v != "" {
				m[k] = v
			}
		}
		if v := dec(r.S("smtp_password")); v != "" {
			m["smtp_password"] = v
		}
		cfg.Remitentes = append(cfg.Remitentes, m)
	}
	return json.MarshalIndent(cfg, "", "  ")
}
