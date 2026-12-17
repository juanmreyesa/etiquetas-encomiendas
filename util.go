package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/disintegration/imaging"
	"golang.org/x/crypto/scrypt"
	_ "golang.org/x/image/webp"
)

func logf(format string, a ...any) { log.Printf(format, a...) }

// ---------------- i18n ----------------
// Diccionarios por idioma en i18n.json (msgids semánticos en inglés). Para
// agregar un idioma: copiá el bloque "es" a una clave nueva y traducí.

//go:embed i18n.json
var i18nJSON []byte

var i18nData struct {
	Names map[string]string            `json:"names"`
	Tr    map[string]map[string]string `json:"tr"`
}

const defaultLang = "es"

func init() {
	if err := json.Unmarshal(i18nJSON, &i18nData); err != nil {
		panic(err)
	}
}

func normalizeLang(l string) string {
	if _, ok := i18nData.Tr[l]; ok {
		return l
	}
	return defaultLang
}

type langOpt struct{ Code, Name string }

func availableLanguages() []langOpt {
	var out []langOpt
	for _, c := range []string{"es", "en"} { // orden estable
		if _, ok := i18nData.Tr[c]; ok {
			out = append(out, langOpt{c, i18nData.Names[c]})
		}
	}
	for c := range i18nData.Tr {
		if c != "es" && c != "en" {
			out = append(out, langOpt{c, i18nData.Names[c]})
		}
	}
	return out
}

// tr traduce key a lang interpolando {clave} con kv (pares clave, valor). Cae a
// español y, en última instancia, devuelve la propia key.
func tr(lang, key string, kv ...any) string {
	s, ok := i18nData.Tr[normalizeLang(lang)][key]
	if !ok {
		if s, ok = i18nData.Tr[defaultLang][key]; !ok {
			s = key
		}
	}
	for i := 0; i+1 < len(kv); i += 2 {
		s = strings.ReplaceAll(s, "{"+fmt.Sprint(kv[i])+"}", fmt.Sprint(kv[i+1]))
	}
	return s
}

// ---------------- secretos at-rest (Fernet) ----------------
// Compatible con cryptography.fernet: las claves SMTP ya guardadas por la
// versión Python se siguen leyendo. La clave deriva de ETIQUETAS_SECRET (o
// SECRET_KEY), que vive FUERA de la base. Si cambia, lo cifrado queda ilegible.

func fernetKey() []byte {
	src := os.Getenv("ETIQUETAS_SECRET")
	if src == "" {
		src = os.Getenv("SECRET_KEY")
	}
	if src == "" {
		src = sessionSecret() // data/session.key, generada en el primer arranque
	}
	k := sha256.Sum256([]byte(src))
	return k[:] // [:16] firma, [16:] cifrado
}

func enc(s string) string {
	if s == "" {
		return ""
	}
	k := fernetKey()
	block, _ := aes.NewCipher(k[16:])
	pad := aes.BlockSize - len(s)%aes.BlockSize
	plain := append([]byte(s), bytes.Repeat([]byte{byte(pad)}, pad)...)
	tok := make([]byte, 25, 25+len(plain)+32)
	tok[0] = 0x80
	binary.BigEndian.PutUint64(tok[1:9], uint64(time.Now().Unix()))
	rand.Read(tok[9:25])
	ct := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, tok[9:25]).CryptBlocks(ct, plain)
	tok = append(tok, ct...)
	m := hmac.New(sha256.New, k[:16])
	m.Write(tok)
	return base64.URLEncoding.EncodeToString(m.Sum(tok))
}

// dec es tolerante: si no es un token válido (texto plano heredado), lo devuelve.
func dec(s string) string {
	if s == "" {
		return ""
	}
	raw, err := base64.URLEncoding.DecodeString(s)
	if err != nil || len(raw) < 57 || raw[0] != 0x80 || (len(raw)-57)%aes.BlockSize != 0 {
		return s
	}
	k := fernetKey()
	m := hmac.New(sha256.New, k[:16])
	m.Write(raw[:len(raw)-32])
	if !hmac.Equal(m.Sum(nil), raw[len(raw)-32:]) {
		return s
	}
	block, _ := aes.NewCipher(k[16:])
	ct := raw[25 : len(raw)-32]
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, raw[9:25]).CryptBlocks(plain, ct)
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > aes.BlockSize {
		return s
	}
	return string(plain[:len(plain)-pad])
}

// ---------------- contraseña de acceso ----------------
// Formato de werkzeug ("scrypt:N:r:p$salt$hex" / "pbkdf2:sha256:iter$salt$hex"),
// así un hash guardado por la versión Python sigue sirviendo.

func hashPassword(pw string) string {
	const alfa = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	salt := make([]byte, 16)
	rand.Read(salt)
	for i := range salt {
		salt[i] = alfa[int(salt[i])%len(alfa)]
	}
	h, _ := scrypt.Key([]byte(pw), salt, 32768, 8, 1, 64)
	return "scrypt:32768:8:1$" + string(salt) + "$" + hex.EncodeToString(h)
}

func checkPassword(hash, pw string) bool {
	parts := strings.SplitN(hash, "$", 3)
	if len(parts) != 3 {
		return false
	}
	method, salt, want := strings.Split(parts[0], ":"), []byte(parts[1]), parts[2]
	var got []byte
	switch {
	case method[0] == "scrypt" && len(method) == 4:
		n, _ := strconv.Atoi(method[1])
		r, _ := strconv.Atoi(method[2])
		p, _ := strconv.Atoi(method[3])
		got, _ = scrypt.Key([]byte(pw), salt, n, r, p, 64)
	case method[0] == "pbkdf2" && len(method) == 3 && method[1] == "sha256":
		it, _ := strconv.Atoi(method[2])
		got, _ = pbkdf2.Key(sha256.New, pw, salt, it, 32)
	default:
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(got)), []byte(want)) == 1
}

// ---------------- typos de email en dominios públicos ----------------

var (
	publicDomains = []string{"gmail", "hotmail", "outlook", "yahoo", "icloud", "protonmail"}
	forceCom      = map[string]bool{"gmail": true} // único TLD real: .com
	realNear      = map[string]bool{"mail": true, "email": true, "ymail": true, "gmil": true}
	tldTypos      = map[string]bool{"con": true, "comm": true, "cim": true, "vom": true, "xom": true, "ocm": true,
		"cmo": true, "coom": true, "cpm": true, "clm": true, "c0m": true, "coml": true}
)

// dist: Damerau-Levenshtein (la transposición cuenta 1).
func dist(as, bs string) int {
	a, b := []rune(as), []rune(bs)
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+c)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// fixEmail corrige typos (gmail.con, hotmial.com, gmail.com.uy…) → (email, corregido).
func fixEmail(raw string) (string, bool) {
	e := strings.TrimSpace(raw)
	if len([]rune(e)) > 254 || strings.Count(e, "@") != 1 {
		return e, e != raw
	}
	local, dom, _ := strings.Cut(e, "@")
	dom = strings.ToLower(dom)
	parts := strings.Split(strings.Trim(strings.ReplaceAll(dom, ",", "."), "."), ".")
	if len(parts) <= 2 || (len(parts) == 3 && parts[1] == "com") { // nunca subdominios propios
		label := parts[0]
		if !contains(publicDomains, label) && !realNear[label] && len([]rune(label)) >= 4 {
			for _, p := range publicDomains {
				if dist(label, p) == 1 {
					label = p
					break
				}
			}
		}
		if contains(publicDomains, label) {
			suffix := strings.Join(parts[1:], ".")
			sp := strings.Split(suffix, ".")
			if forceCom[label] || suffix == "" || tldTypos[sp[len(sp)-1]] {
				suffix = "com"
			}
			parts = append([]string{label}, strings.Split(suffix, ".")...)
		}
	}
	if tldTypos[parts[len(parts)-1]] {
		parts[len(parts)-1] = "com"
	}
	out := local + "@" + strings.Join(parts, ".")
	return out, out != raw
}

// ---------------- imágenes subidas ----------------

const maxImagePixels = 64_000_000 // cota contra "decompression bombs"

var allowedImgExt = map[string]bool{"jpg": true, "jpeg": true, "png": true, "webp": true}

// normalizarImagen auto-rota por EXIF, achica (sin agrandar) a maxPx y guarda
// como JPEG q85 o PNG (preserva alfa). Devuelve el nombre de archivo.
func normalizarImagen(data []byte, dir, base string, maxPx int, asPNG bool) (string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if cfg.Width*cfg.Height > maxImagePixels {
		return "", fmt.Errorf("imagen demasiado grande (%dx%d)", cfg.Width, cfg.Height)
	}
	img, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return "", err
	}
	img = imaging.Fit(img, maxPx, maxPx, imaging.Lanczos)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := base + ".jpg"
	if asPNG {
		name = base + ".png"
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	defer f.Close()
	if asPNG {
		err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(f, img)
	} else {
		err = imaging.Encode(f, img, imaging.JPEG, imaging.JPEGQuality(85))
	}
	return name, err
}
