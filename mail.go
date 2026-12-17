package main

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ---------------- email (SMTP desde settings) ----------------
// Best-effort: devuelve error y nunca corta el flujo de impresión/despacho.

func hdr(s string) string { // sin CR/LF: evita header injection
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
}

func smtpConfigurado() bool { return getBool("smtp_enabled") && getSetting("smtp_host") != "" }

type cuentaSMTP struct{ From, User, Password string }

// plainAuth: AUTH PLAIN sin el chequeo de TLS de net/smtp (con seguridad
// "none" el usuario eligió conscientemente un servidor sin cifrado).
type plainAuth struct{ user, pass string }

func (a plainAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
}
func (a plainAuth) Next([]byte, bool) ([]byte, error) { return nil, nil }

// loginAuth: AUTH LOGIN (Zimbra/Exchange); net/smtp sólo trae PLAIN y CRAM-MD5.
type loginAuth struct{ user, pass string }

func (a loginAuth) Start(*smtp.ServerInfo) (string, []byte, error) { return "LOGIN", nil, nil }
func (a loginAuth) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	if strings.Contains(strings.ToLower(string(from)), "user") {
		return []byte(a.user), nil
	}
	return []byte(a.pass), nil
}

// enviarMail manda texto plano con adjunto JPEG opcional. Host/puerto/seguridad
// salen del SMTP global; c puede traer la cuenta propia de un remitente.
func enviarMail(to, subject, body, adjunto string, c cuentaSMTP) error {
	to = strings.TrimSpace(to)
	if to == "" {
		return errors.New("sin destinatario")
	}
	host := getSetting("smtp_host")
	if host == "" {
		return errors.New("SMTP no configurado")
	}
	if c.User == "" {
		c.User = getSetting("smtp_user")
		c.Password = dec(getSetting("smtp_password"))
	}
	from := hdr(c.From)
	if from == "" {
		from = hdr(getSetting("smtp_from"))
	}
	if from == "" {
		from = hdr(c.User)
	}
	envFrom := from
	if a, err := mail.ParseAddress(from); err == nil {
		envFrom = a.Address
	}
	rcpt := hdr(to)
	if a, err := mail.ParseAddress(rcpt); err == nil {
		rcpt = a.Address
	}

	// --- mensaje MIME ---
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\n",
		from, hdr(to), mime.QEncoding.Encode("utf-8", hdr(subject)), time.Now().Format(time.RFC1123Z))
	texto := func(w io.Writer) {
		q := quotedprintable.NewWriter(w)
		q.Write([]byte(body))
		q.Close()
	}
	foto, _ := os.ReadFile(adjunto) // si no se puede leer, va sin adjunto
	if adjunto == "" || foto == nil {
		msg.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		texto(&msg)
	} else {
		mw := multipart.NewWriter(&msg)
		fmt.Fprintf(&msg, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", mw.Boundary())
		p, _ := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		texto(p)
		name := filepath.Base(adjunto)
		p, _ = mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {"image/jpeg"},
			"Content-Transfer-Encoding": {"base64"},
			"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": name})},
		})
		b64 := base64.StdEncoding.EncodeToString(foto)
		for len(b64) > 76 {
			fmt.Fprintf(p, "%s\r\n", b64[:76])
			b64 = b64[76:]
		}
		fmt.Fprintf(p, "%s\r\n", b64)
		mw.Close()
	}

	// --- envío ---
	port, _ := strconv.Atoi(getSetting("smtp_port"))
	if port == 0 {
		port = 587
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	seg := strings.ToLower(getSetting("smtp_security"))
	tlsCfg := &tls.Config{ServerName: host}
	dialer := &net.Dialer{Timeout: 20 * time.Second}
	var conn net.Conn
	var err error
	if seg == "ssl" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	cl, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return err
	}
	defer cl.Close()
	if seg == "starttls" {
		if err = cl.StartTLS(tlsCfg); err != nil {
			return err
		}
	}
	if c.User != "" {
		var auth smtp.Auth = plainAuth{c.User, c.Password}
		if ok, mechs := cl.Extension("AUTH"); ok && !strings.Contains(mechs, "PLAIN") && strings.Contains(mechs, "LOGIN") {
			auth = loginAuth{c.User, c.Password}
		}
		if err = cl.Auth(auth); err != nil {
			return err
		}
	}
	if err = cl.Mail(envFrom); err != nil {
		return err
	}
	if err = cl.Rcpt(rcpt); err != nil {
		return err
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err = w.Write(msg.Bytes()); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}
