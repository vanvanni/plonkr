package proxmox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/plugin/plugintest"
)

func unpinnedClient(t *testing.T, endpoint string) *client {
	t.Helper()
	d, err := plugintest.Decode(fmt.Sprintf("endpoint = %q\ntoken_id = \"plonkr@pve!deploy\"\ntoken_secret = \"test-secret\"\n", endpoint), "proxmox", Plugin().Settings, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := configure(d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.http.CloseIdleConnections)
	return c
}

func TestTLSApprovalBeforeCredentials(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "PVEAPIToken=plonkr@pve!deploy=test-secret" {
			t.Error("missing token")
		}
		if r.Method == "POST" && r.FormValue("hostname") != "web" {
			t.Error("lost POST body")
		}
		io.WriteString(w, `{"data":null}`)
	}))
	defer s.Close()
	c := unpinnedClient(t, s.URL)
	if err := c.request(t.Context(), "POST", "/nodes", url.Values{"hostname": {"web"}}, nil); err == nil || requests.Load() != 0 {
		t.Fatal("unapproved certificate received credentials", err)
	}
	for _, denial := range []error{errors.New("declined"), context.Canceled} {
		ctx := plugin.WithTLSApproval(t.Context(), func(context.Context, string, string) error { return denial })
		if err := c.request(ctx, "POST", "/nodes", nil, nil); !errors.Is(err, denial) || requests.Load() != 0 {
			t.Fatal(err)
		}
	}
	approved := 0
	ctx := plugin.WithTLSApproval(t.Context(), func(_ context.Context, endpoint, fingerprint string) error {
		approved++
		sum := sha256.Sum256(s.Certificate().Raw)
		if endpoint != c.endpoint || fingerprint != hex.EncodeToString(sum[:]) || requests.Load() != 0 {
			t.Fatal("incorrect trust challenge")
		}
		return nil
	})
	for range 2 {
		c.http.CloseIdleConnections()
		if err := c.request(ctx, "POST", "/nodes", url.Values{"hostname": {"web"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if approved != 1 || requests.Load() != 2 {
		t.Fatalf("approvals=%d requests=%d", approved, requests.Load())
	}

	// Another client/run must not inherit the approval.
	if err := unpinnedClient(t, s.URL).request(t.Context(), "GET", "/nodes", nil, nil); err == nil {
		t.Fatal("trust escaped the run")
	}

	// A changed certificate must fail without another prompt or an API request.
	key := s.TLS.Certificates[0].PrivateKey
	template := *s.Certificate()
	template.SerialNumber = big.NewInt(999)
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, template.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	changed := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("changed server received credentials") }))
	changed.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	changed.StartTLS()
	defer changed.Close()
	c.endpoint = changed.URL
	if err := c.request(ctx, "GET", "/nodes", nil, nil); err == nil || approved != 1 {
		t.Fatal("certificate change accepted", err)
	}
}

func TestTrustedCATLSDoesNotPrompt(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"data":null}`) }))
	defer s.Close()
	c := unpinnedClient(t, s.URL)
	c.http.Transport = s.Client().Transport
	ctx := plugin.WithTLSApproval(t.Context(), func(context.Context, string, string) error { t.Fatal("trusted certificate prompted"); return nil })
	if err := c.request(ctx, "GET", "/nodes", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestInsecureTLS(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "PVEAPIToken=plonkr@pve!deploy=test-secret" {
			t.Error("missing API token")
		}
		io.WriteString(w, `{"data":null}`)
	}))
	defer s.Close()
	for _, tc := range []struct {
		settings               string
		configureOK, requestOK bool
	}{
		{"insecure = true", true, true},
		{"insecure = false", true, false},
		{"insecure = \"true\"", false, false},
		{"insecure = null", false, false},
		{"insecure = true\ntls_fingerprint = \"" + strings.Repeat("00", 32) + "\"", false, false},
	} {
		d, err := plugintest.Decode(fmt.Sprintf("endpoint = %q\ntoken_id = \"plonkr@pve!deploy\"\ntoken_secret = \"test-secret\"\n%s\n", s.URL, tc.settings), "proxmox", Plugin().Settings, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		c, err := configure(d)
		if (err == nil) != tc.configureOK {
			t.Fatalf("%s: %v", tc.settings, err)
		}
		if err != nil {
			continue
		}
		ctx := plugin.WithTLSApproval(t.Context(), func(context.Context, string, string) error { t.Fatal("unexpected trust prompt"); return nil })
		// For the secure case, absence of an approver must reject the server.
		if !tc.requestOK {
			ctx = t.Context()
		}
		err = c.request(ctx, "GET", "/nodes", nil, nil)
		c.http.CloseIdleConnections()
		if (err == nil) != tc.requestOK {
			t.Fatalf("%s: %v", tc.settings, err)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("requests=%d", requests.Load())
	}
}
