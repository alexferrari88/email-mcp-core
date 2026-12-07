// Command fixture runs a synthetic IMAP inbox for the performance harness.
package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

type literal struct{ *bytes.Reader }

const (
	fixtureAddress = "bench@example.invalid"
	fixtureBody    = "Hello,\r\n\r\nYou can review the quarterly report on Friday. The figures through June are ready, and the next update will cover July. Reply if you would like a copy of the financial summary.\r\n\r\nThanks,\r\nMorgan\r\n"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: fixture WORK_DIRECTORY")
	}
	if err := serve(os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func serve(dir string) error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()

	certificate, caPEM, err := fixtureCert()
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.pem"), caPEM, 0600); err != nil {
		return err
	}
	password := rand.Text()
	if err := os.WriteFile(filepath.Join(dir, "mail_password"), []byte(password), 0600); err != nil {
		return err
	}
	if err := writeConfig(dir, listener.Addr().(*net.TCPAddr).Port); err != nil {
		return err
	}

	memory := imapmemserver.New()
	user := imapmemserver.NewUser(fixtureAddress, password)
	memory.AddUser(user)
	if err := user.Create("INBOX", nil); err != nil {
		return err
	}
	for i := 1; i <= 25; i++ {
		sent := time.Date(2026, 6, i, 12, 0, 0, 0, time.UTC)
		headers := []string{
			"From: Morgan Reed <morgan@example.invalid>",
			"To: Bench User <" + fixtureAddress + ">",
			fmt.Sprintf("Subject: Quarterly report update %02d", i),
			"Date: " + sent.Format(time.RFC1123Z),
			fmt.Sprintf("Message-ID: <update-%02d@example.invalid>", i),
			"MIME-Version: 1.0",
			"Content-Type: text/plain; charset=utf-8",
		}
		raw := []byte(strings.Join(headers, "\r\n") + "\r\n\r\n" + fixtureBody)
		if _, err := user.Append("INBOX", &literal{bytes.NewReader(raw)}, &imap.AppendOptions{Time: sent}); err != nil {
			return err
		}
	}
	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memory.NewSession(), nil, nil
		},
	})
	fmt.Println("ready")
	return server.Serve(tls.NewListener(listener, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{certificate},
	}))
}

func writeConfig(dir string, port int) error {
	config := map[string]any{
		"accounts": []map[string]any{{
			"id":      "bench",
			"address": fixtureAddress,
			"imap": map[string]any{
				"host":          "127.0.0.1",
				"port":          port,
				"tls":           "tls",
				"username":      fixtureAddress,
				"password_file": filepath.Join(dir, "mail_password"),
			},
		}},
	}
	body, err := json.Marshal(config)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "config.json"), body, 0600)
}

func fixtureCert() (tls.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Email MCP Core Benchmark"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: der,
	}), nil
}
