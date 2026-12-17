// PDF de la etiqueta A4.
//
// Estética minimalista en escala de grises (muchas impresoras ignoran
// print-color-mode, así que el formato NO lleva color): Helvetica, kickers en
// gris, una hairline gris y el número en negro. La ÚNICA excepción es el logo
// del remitente, que se estampa a color. Las coordenadas son las de la versión
// ReportLab (origen abajo a la izquierda, en puntos); fpdf mide desde arriba,
// así que todo pasa por fy().
package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-pdf/fpdf"
	qrcode "github.com/skip2/go-qrcode"
)

const mm = 72 / 25.4

func logosDir() string { return filepath.Join(dataDir, "logos") }

type etiqueta struct {
	pdf  *fpdf.Fpdf
	tr   func(string) string // UTF-8 → cp1252 (las fuentes core de PDF)
	W, H float64
}

func (e *etiqueta) fy(y float64) float64 { return e.H - y }

func (e *etiqueta) gray(g float64) {
	v := int(g*255 + 0.5)
	e.pdf.SetTextColor(v, v, v)
	e.pdf.SetFillColor(v, v, v)
}

func (e *etiqueta) font(bold bool, size float64) {
	st := ""
	if bold {
		st = "B"
	}
	e.pdf.SetFont("Helvetica", st, size)
}

func (e *etiqueta) width(s string) float64 { return e.pdf.GetStringWidth(e.tr(s)) }

func (e *etiqueta) text(x, y float64, s string) { e.pdf.Text(x, e.fy(y), e.tr(s)) }

func (e *etiqueta) textRight(x, y float64, s string) { e.text(x-e.width(s), y, s) }

func (e *etiqueta) textCenter(x, y float64, s string) { e.text(x-e.width(s)/2, y, s) }

// box: rectángulo de trazo fino; (x, y) es la esquina inferior izquierda.
func (e *etiqueta) box(x, y, w, h float64) {
	e.pdf.SetDrawColor(46, 46, 46) // gris 0.18
	e.pdf.SetLineWidth(1.0)
	e.pdf.Rect(x, e.fy(y+h), w, h, "D")
}

// kicker: etiqueta de sección en mayúsculas y gris.
func (e *etiqueta) kicker(s string, x, y float64) {
	e.gray(0.45)
	e.font(true, 9)
	e.text(x, y, strings.ToUpper(s))
	e.gray(0)
}

// drawFit achica la fuente hasta minSize para que entre en maxW; si aún no
// entra, recorta con elipsis.
func (e *etiqueta) drawFit(s string, x, y float64, bold bool, size, maxW, minSize float64) {
	e.font(bold, size)
	for size > minSize && e.width(s) > maxW {
		size--
		e.font(bold, size)
	}
	if e.width(s) > maxW {
		r := []rune(s)
		for len(r) > 0 && e.width(string(r)+"…") > maxW {
			r = r[:len(r)-1]
		}
		if len(r) > 0 {
			s = string(r) + "…"
		} else {
			s = ""
		}
	}
	e.text(x, y, s)
}

// qr dibuja el código como vectores (1 módulo de borde, como antes).
func (e *etiqueta) qr(data string, x, y, size float64) {
	q, err := qrcode.New(data, qrcode.Medium)
	if err != nil {
		return
	}
	q.DisableBorder = true
	bm := q.Bitmap()
	cell := size / float64(len(bm)+2)
	top := e.fy(y + size)
	e.gray(0)
	for i, row := range bm {
		for j := 0; j < len(row); j++ {
			if !row[j] {
				continue
			}
			k := j // tramo horizontal: sin costuras entre módulos vecinos
			for k+1 < len(row) && row[k+1] {
				k++
			}
			e.pdf.Rect(x+float64(j+1)*cell, top+float64(i+1)*cell, float64(k-j+1)*cell, cell, "F")
			j = k
		}
	}
}

func logoPath(envio Row) string {
	name := strings.TrimSpace(envio.S("rem_logo"))
	if name == "" {
		return ""
	}
	p := filepath.Join(logosDir(), filepath.Base(name))
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// renderLabel devuelve los bytes del PDF del envío en el idioma lang.
func renderLabel(envio Row, lang string) ([]byte, error) {
	baseURL := strings.TrimRight(getSetting("base_url"), "/")
	if baseURL == "" {
		baseURL = "http://localhost:8088"
	}
	pdf := fpdf.New("P", "pt", "A4", "")
	pdf.SetMargins(0, 0, 0)
	pdf.SetAutoPageBreak(false, 0)
	pdf.AddPage()
	W, H := pdf.GetPageSize()
	e := &etiqueta{pdf: pdf, tr: pdf.UnicodeTranslatorFromDescriptor(""), W: W, H: H}
	t := func(k string) string { return tr(lang, k) }
	margin := 15 * mm
	innerW := W - 2*margin

	// ---- Encabezado: título + Nº/fecha + QR ----
	top := H - margin
	e.font(true, 30)
	e.text(margin, top-22, t("pdf.title"))

	anchorX := W - margin
	if envio.I("incluir_qr") != 0 {
		qs := 28 * mm
		e.qr(fmt.Sprintf("%s/envios/%d", baseURL, envio.I("id")), W-margin-qs, top-qs, qs)
		anchorX = W - margin - qs - 6*mm
	}
	e.gray(0)
	e.font(true, 16)
	e.textRight(anchorX, top-8, fmt.Sprintf("%s %05d", t("pdf.number"), envio.I("id")))
	e.gray(0.45)
	e.font(false, 11)
	e.textRight(anchorX, top-24, fmtDT(envio["created_at"]))
	e.gray(0)

	// hairline bajo el encabezado
	pdf.SetDrawColor(46, 46, 46)
	pdf.SetLineWidth(1.4)
	pdf.Line(margin, e.fy(top-30*mm), W-margin, e.fy(top-30*mm))

	y := top - 38*mm

	// ---- Banner PAGA DESTINO ----
	if envio.I("paga_destino") != 0 {
		bh := 15 * mm
		e.gray(0)
		pdf.Rect(margin, e.fy(y), innerW, bh, "F")
		e.gray(1)
		e.font(true, 25)
		e.textCenter(W/2, y-bh+4.5*mm, t("pdf.pays_dest"))
		e.gray(0)
		y -= bh + 8*mm
	}

	// ---- Remitente (con logo si tiene) ----
	remNombre := envio.S("rem_nombre")
	if remNombre == "" {
		remNombre = getSetting("brand_name")
	}
	tel := ""
	if c := envio.S("rem_celular"); c != "" {
		tel = t("pdf.phone_inline") + " " + c
	}
	var partes []string
	for _, p := range []string{remNombre, tel, envio.S("rem_localidad")} {
		if p != "" {
			partes = append(partes, p)
		}
	}
	logo := logoPath(envio)
	rh := 22 * mm
	e.box(margin, y-rh, innerW, rh)
	e.kicker(t("pdf.sender"), margin+4*mm, y-7*mm)
	logoW := 16 * mm
	remMaxW := innerW - 8*mm
	if logo != "" {
		remMaxW -= logoW + 5*mm
	}
	e.drawFit(strings.Join(partes, "   ·   "), margin+4*mm, y-15*mm, false, 14, remMaxW, 10)
	if logo != "" {
		if info := pdf.RegisterImageOptions(logo, fpdf.ImageOptions{ImageType: "PNG"}); info != nil && pdf.Ok() {
			// preserveAspectRatio: entra en el cuadrado logoW y queda centrado
			iw, ih := info.Width(), info.Height()
			s := min(logoW/iw, logoW/ih)
			w, h := iw*s, ih*s
			x0 := W - margin - 4*mm - logoW + (logoW-w)/2
			y0 := y - rh + (rh-logoW)/2 + (logoW-h)/2
			pdf.ImageOptions(logo, x0, e.fy(y0+h), w, h, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
		}
		pdf.ClearError() // un logo roto no impide la etiqueta
	}
	y -= rh + 6*mm

	// ---- Destinatario (prominente) ----
	dh := 58 * mm
	e.box(margin, y-dh, innerW, dh)
	e.kicker(t("pdf.recipient"), margin+4*mm, y-8*mm)
	e.drawFit(envio.S("dest_nombre"), margin+4*mm, y-20*mm, true, 24, innerW-8*mm, 14)
	e.font(false, 15)
	lineY := y - 32*mm
	if c := envio.S("dest_cedula"); c != "" {
		e.text(margin+4*mm, lineY, t("pdf.id")+" "+c)
	}
	if c := envio.S("dest_celular"); c != "" {
		e.text(margin+95*mm, lineY, t("pdf.phone")+" "+c)
	}
	loc := strings.TrimSpace(envio.S("dest_localidad"))
	depto := strings.TrimSpace(envio.S("dest_departamento"))
	destino := ""
	switch {
	case loc != "" && depto != "":
		destino = fmt.Sprintf("%s %s (%s)", t("pdf.destination"), loc, depto)
	case loc != "" || depto != "":
		destino = t("pdf.destination") + " " + loc + depto
	}
	if destino != "" {
		e.drawFit(destino, margin+4*mm, y-44*mm, true, 17, innerW-8*mm, 11)
	}
	y -= dh + 6*mm

	// ---- Entrega ----
	eh := 24 * mm
	e.box(margin, y-eh, innerW, eh)
	titulo := t("pdf.home")
	if envio.S("entrega_tipo") == "agencia" {
		titulo = t("pdf.pickup")
	}
	e.font(true, 15)
	e.text(margin+4*mm, y-9*mm, titulo)
	e.drawFit(strings.TrimSpace(envio.S("entrega_detalle")), margin+4*mm, y-18*mm, false, 14, innerW-8*mm, 10)
	y -= eh + 6*mm

	// ---- Pie: contenido / firma ----
	if c := envio.S("contenido"); c != "" {
		e.drawFit(t("pdf.contents")+" "+c, margin, y-6*mm, false, 12, innerW, 9)
	}
	if envio.I("incluir_firma") != 0 {
		e.font(false, 10)
		e.gray(0.4)
		e.text(margin, margin, t("pdf.signature"))
		e.gray(0)
	}

	var buf bytes.Buffer
	err := pdf.Output(&buf)
	return buf.Bytes(), err
}
