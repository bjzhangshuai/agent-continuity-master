package license

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Public verification vectors only. Their test verification key is never
// trusted in the server binary. No production credentials or signer here.
const fixturePublic = "lVFz-TU_qPJuGfFU3BkoQC9gGWrqJ2UzCwvGWGEOJ_8"
const valid = "ACP-LICENSE-1.eyJkZXBsb3ltZW50X2lkIjoiYWNwX3Rlc3QiLCJpc3N1ZWRfYXQiOjE3MDAwMDAwMDAsImxlYXNlX3VudGlsIjoxNzAwMDAzNjAwLCJleHBpcmVzX2F0IjoxNzEwMDAwMDAwLCJmZWF0dXJlIjoibXVsdGlfbWVzc2FnZSIsInJldmlzaW9uIjoxLCJyZXZva2VkIjpmYWxzZX0.fir_hh8utw4KeBuOXks553m7fkFlIFUOHEE_q5jMdp-cdiLbkTuC0RVQFAhyCpoam5WtEKd7bllIwxnbIu-8AA"
const revoked = "ACP-LICENSE-1.eyJkZXBsb3ltZW50X2lkIjoiYWNwX3Rlc3QiLCJpc3N1ZWRfYXQiOjE3MDAwMDAwMDAsImxlYXNlX3VudGlsIjoxNzAwMDAzNjAwLCJleHBpcmVzX2F0IjoxNzEwMDAwMDAwLCJmZWF0dXJlIjoibXVsdGlfbWVzc2FnZSIsInJldmlzaW9uIjoyLCJyZXZva2VkIjp0cnVlfQ.oean292aHFs7x2ynKmi3fB-vV4AgV3l55ze_xvUpERYOZAjGCNtyYTGwq9yE3XKcKA8j_8Xxhwnf3s6KNc-JBA"

type fixture struct{ InstallationData Installation }

func (f *fixture) Installation(context.Context) (Installation, error) { return f.InstallationData, nil }
func (f *fixture) StoreLicense(_ context.Context, t string) error {
	f.InstallationData.Token = t
	return nil
}

func TestLease(t *testing.T) {
	prev := issuer
	issuer = fixturePublic
	defer func() { issuer = prev }()
	now := time.Unix(1700000000, 0)
	i := Installation{ID: "acp_test", Started: now.Add(-Trial)}
	if i.Status(now).Multi || !i.Status(now.Add(-time.Second)).Multi {
		t.Fatal("trial boundary")
	}
	if i.Accept(valid, now) != nil || i.Accept(valid, now.Add(-2*time.Minute)) == nil {
		t.Fatal("issuance window")
	}
	i.Token = valid
	if v := i.Status(now); !v.Multi || v.Edition != "licensed" || v.Revision != 1 {
		t.Fatal(v)
	}
	if v := i.Status(now.Add(time.Hour)); v.Multi || v.Edition != "expired" {
		t.Fatal(v)
	}
	if i.Accept(revoked, now) != nil {
		t.Fatal("revocation rejected")
	}
	i.Token = revoked
	if v := i.Status(now); v.Multi || v.Edition != "revoked" || i.Accept(valid, now) == nil {
		t.Fatal("rollback")
	}
	i.ID = "another"
	if i.Status(now).Edition != "invalid" || i.Accept(valid, now) == nil {
		t.Fatal("deployment mismatch")
	}
	for _, bad := range []string{"bad", valid + "X", "ACP-LICENSE-1.abc.abc"} {
		if i.Accept(bad, now) == nil {
			t.Fatal("invalid signature accepted")
		}
	}
}
func TestActivationTransport(t *testing.T) {
	prev := issuer
	issuer = fixturePublic
	defer func() { issuer = prev }()
	repo := &fixture{InstallationData: Installation{ID: "acp_test"}}
	auth := "abcdefghijklmnopqrstuvwxyz1234567890"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/leases/acp_test" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+auth {
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"license": valid})
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "c.json")
	ctx := t.Context()
	if Refresh(ctx, repo, path) == nil {
		t.Fatal("missing config")
	}
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	for _, v := range []struct {
		url, credential, ca string
		ok                  bool
	}{
		{srv.URL, "", ca, false}, {"http://example.org", auth, ca, false}, {srv.URL, auth, "bad", false}, {srv.URL, auth + "x", ca, false}, {srv.URL, auth, ca, true},
	} {
		data, _ := json.Marshal(map[string]string{"url": v.url, "activation": v.credential, "ca_pem": v.ca})
		if os.WriteFile(path, data, 0600) != nil {
			t.Fatal("config write")
		}
		if err := Refresh(ctx, repo, path); (err == nil) != v.ok {
			t.Fatal(err)
		}
	}
	if repo.InstallationData.Token != valid {
		t.Fatal("lease not persisted")
	}
}
