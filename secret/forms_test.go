package secret_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/vanvanni/plonkr/secret"
)

func TestDerivedFormsEveryWriteBoundary(t *testing.T) {
	value := "SENTINEL-7f3a\" ?+/秘密\nsecond-sensitive-line\n"
	encodedJSON, _ := json.Marshal(value)
	forms := []string{
		value,
		base64.StdEncoding.EncodeToString([]byte(value)),
		base64.RawStdEncoding.EncodeToString([]byte(value)),
		base64.URLEncoding.EncodeToString([]byte(value)),
		base64.RawURLEncoding.EncodeToString([]byte(value)),
		url.QueryEscape(value), url.PathEscape(value),
		string(encodedJSON[1 : len(encodedJSON)-1]),
		"second-sensitive-line",
	}
	r := &secret.Redactor{}
	r.AddForms(secret.New(value))
	defer r.Clear()
	for _, form := range forms {
		if got := r.Text("|" + form + "|"); got != "|[sensitive]|" {
			t.Fatal("text redaction failed for a derived form")
		}
		for first := 0; first <= len(form); first++ {
			for second := first; second <= len(form); second++ {
				var out bytes.Buffer
				w := secret.NewWriter(&out, r)
				for _, part := range []string{"|", form[:first], form[first:second], form[second:], "|"} {
					if _, err := w.Write([]byte(part)); err != nil {
						t.Fatal(err)
					}
				}
				if err := w.Flush(); err != nil {
					t.Fatal(err)
				}
				if out.String() != "|[sensitive]|" {
					t.Fatalf("derived form leaked at write offsets %d/%d", first, second)
				}
			}
		}
	}
}

func TestFormsShortArmorAndOverlap(t *testing.T) {
	r := &secret.Redactor{}
	defer r.Clear()
	for _, short := range []string{"", "1", "42", "abc"} {
		r.AddForms(secret.New(short))
	}
	if got := r.Text("1 42 abc"); got != "1 42 abc" {
		t.Fatal("short values obscure output")
	}
	r.AddForms(secret.New("----not-armor"))
	r.AddForms(secret.New("-----BEGIN PRIVATE KEY-----\nabcdefghijk\n-----END PRIVATE KEY-----\n"))
	if got := r.Text("-----BEGIN PRIVATE KEY-----\nabcdefghijk"); got != "-----BEGIN PRIVATE KEY-----\n[sensitive]" {
		t.Fatal("armor line redacted or body line leaked")
	}
	r.AddForms(secret.New("credential"))
	r.AddForms(secret.New("credential-longer"))
	var out bytes.Buffer
	w := secret.NewWriter(&out, r)
	_, _ = w.Write([]byte("credential"))
	_, _ = w.Write([]byte("-longer"))
	_ = w.Flush()
	if out.String() != "[sensitive]" {
		t.Fatal("overlapping secret suffix leaked")
	}
}

func TestFormsConcurrentUse(t *testing.T) {
	r := &secret.Redactor{}
	defer r.Clear()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			value := strings.Repeat(string(rune('A'+i)), 30)
			for range 50 {
				r.AddForms(secret.New(value))
				if got := r.Text(value); got != "[sensitive]" {
					t.Error("concurrent redaction failed")
				}
			}
		})
	}
	wg.Wait()
}

func FuzzFormsStreaming(f *testing.F) {
	f.Add("sensitive-value", uint8(7))
	f.Add("quoted\"\n秘密", uint8(2))
	f.Fuzz(func(t *testing.T, value string, split uint8) {
		if len(value) < 4 || len(value) > 1024 || strings.Contains(value, "[sensitive]") {
			return
		}
		r := &secret.Redactor{}
		r.AddForms(secret.New(value))
		defer r.Clear()
		encoded := base64.StdEncoding.EncodeToString([]byte(value))
		at := int(split) % (len(encoded) + 1)
		var out bytes.Buffer
		w := secret.NewWriter(&out, r)
		_, _ = w.Write([]byte(encoded[:at]))
		_, _ = w.Write([]byte(encoded[at:]))
		_ = w.Flush()
		if out.String() != "[sensitive]" {
			t.Fatal("encoded value leaked across writes")
		}
	})
}

func TestAddFormsClearsOriginalBufferIncludingShortValues(t *testing.T) {
	for _, raw := range []string{"private-value", "42", ""} {
		v := secret.New(raw)
		r := &secret.Redactor{}
		r.AddForms(v)
		r.Clear()
		if strings.Trim(v.Reveal(), "\x00") != "" {
			t.Fatal("original owned buffer retained secret")
		}
	}
}
