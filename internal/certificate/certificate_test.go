package certificate_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/tlscert"
	"qits.wohlben.eu/qits-projects-goservice/internal/certificate"
)

type token struct{}

func (token) Token(context.Context) (string, error) { return "t", nil }

func clearEnv(t *testing.T) {
	t.Helper()
	t.Setenv(tlscert.EnvCertFile, "")
	t.Setenv(tlscert.EnvKeyFile, "")
	t.Setenv(tlscert.EnvSerial, "")
	t.Setenv(tlscert.EnvURL, "https://certificates.qits.example.test/certificates/api/public-certificate")
	t.Setenv("QITS_DOMAIN", "example.test")
}

// writePair writes a self-signed certificate and its key as the deployer's files.
func writePair(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(0xab), Subject: pkix.Name{CommonName: "*.qits.example.test"}, DNSNames: []string{"*.qits.example.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(60 * 24 * time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalPKCS8PrivateKey(key)
	dir := t.TempDir()
	certFile, keyFile = filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	must(os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), 0o600))
	return certFile, keyFile
}

// A deployer that names no file gets no holder: the service serves as before.
func TestNoFilesNoHolder(t *testing.T) {
	clearEnv(t)
	t.Setenv(tlscert.EnvCertFile, "  ")
	h, err := certificate.FromEnv(tlscert.Options{Tokens: token{}})
	if err != nil || h != nil {
		t.Fatalf("%v %v", h, err)
	}
}

// Naming one file without the other, or a pair that does not load, refuses
// the start; a pair that loads is served at once, with no fetch.
func TestFromEnvTakesTheDeployersFilesOrRefuses(t *testing.T) {
	clearEnv(t)
	certFile, keyFile := writePair(t)

	t.Setenv(tlscert.EnvCertFile, certFile)
	if _, err := certificate.FromEnv(tlscert.Options{Tokens: token{}}); err == nil || !strings.Contains(err.Error(), "half a certificate pair") {
		t.Fatalf("one file: %v", err)
	}
	t.Setenv(tlscert.EnvKeyFile, filepath.Join(t.TempDir(), "missing.key"))
	if _, err := certificate.FromEnv(tlscert.Options{Tokens: token{}}); err == nil {
		t.Fatal("a key that does not load started the service")
	}
	t.Setenv(tlscert.EnvKeyFile, keyFile)
	h, err := certificate.FromEnv(tlscert.Options{Tokens: token{}, ServedHosts: []string{"projects.qits.example.test"}})
	if err != nil || h == nil || !h.Ready() {
		t.Fatalf("%v %v", h, err)
	}
	if h.Serial() != "ab" {
		t.Fatalf("serial %q", h.Serial())
	}
}

func TestTheListenerIsDurableAndHearsOnlyCertificateEvents(t *testing.T) {
	clearEnv(t)
	certFile, keyFile := writePair(t)
	t.Setenv(tlscert.EnvCertFile, certFile)
	t.Setenv(tlscert.EnvKeyFile, keyFile)
	h, err := certificate.FromEnv(tlscert.Options{Tokens: token{}})
	if err != nil {
		t.Fatal(err)
	}
	l := certificate.Listener(h)
	if l.ConsumerID != "qits-projects-goservice.certificates" {
		t.Fatalf("consumer id %q is storage", l.ConsumerID)
	}
	if len(l.Names) != 2 || l.Names[0] != tlscert.EventIssued || l.Names[1] != tlscert.EventExpiring {
		t.Fatalf("names %v", l.Names)
	}
	handle := func(name, payload string) error {
		return l.Handle(context.Background(), nil, eventstream.Frame{Name: name, Payload: payload})
	}
	// A certificate of another kind, or one the holder already covers, asks for nothing.
	if err := handle(tlscert.EventIssued, `{"kind":"internal","serial":"ff","names":["x"]}`); err != nil {
		t.Fatalf("an internal certificate: %v", err)
	}
	if err := handle(tlscert.EventIssued, `{"kind":"public","serial":"ab","names":["*.qits.example.test"]}`); err != nil {
		t.Fatalf("a covered certificate: %v", err)
	}
	// A payload that does not decode is the listener's error, so the event is retried or parked.
	if err := handle(tlscert.EventIssued, `{`); err == nil || !strings.Contains(err.Error(), "does not decode") {
		t.Fatalf("issued: %v", err)
	}
	if err := handle(tlscert.EventExpiring, `nope`); err == nil || !strings.Contains(err.Error(), "does not decode") {
		t.Fatalf("expiring: %v", err)
	}
	if err := handle("qits.something.else", `x`); err != nil {
		t.Fatalf("an unrelated event: %v", err)
	}
}
