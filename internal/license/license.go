// Package license controls multi-message writes in the distributed server.
// 开源体验版默认 14 天多条接续，之后每任务一条。授权版只解除这道部署限制。
// Both editions keep identical plan, payment, storage, bot and bandwidth rules.
// An expired deployment can still read/export all history and retry duplicates.
package license

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const Trial = 14 * 24 * time.Hour

var ErrRequired = errors.New("deployment requires a multi-message license")
var ErrInvalid = errors.New("invalid deployment license")

//go:embed issuer.pub
var issuer string

type Installation struct {
	ID      string
	Started time.Time
	Token   string
}
type Lease struct {
	Deployment string `json:"deployment_id"`
	Revision   uint64 `json:"revision"`
	Issued     int64  `json:"issued_at"`
	Until      int64  `json:"lease_until"`
	Expires    int64  `json:"expires_at"`
	Revoked    bool   `json:"revoked"`
	Feature    string `json:"feature"`
}
type Status struct {
	Deployment string    `json:"deployment_id"`
	Edition    string    `json:"edition"`
	Multi      bool      `json:"multi_message"`
	TrialUntil time.Time `json:"trial_until"`
	LeaseUntil int64     `json:"lease_until,omitempty"`
	Expires    int64     `json:"expires_at,omitempty"`
	Revision   uint64    `json:"revision,omitempty"`
}

func verify(token, id string, now time.Time) (Lease, error) {
	var l Lease
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != "ACP-LICENSE-1" {
		return l, ErrInvalid
	}
	enc := base64.RawURLEncoding.Strict()
	pub, _ := enc.DecodeString(strings.TrimSpace(issuer))
	sig, err := enc.DecodeString(parts[2])
	if err != nil || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		return l, ErrInvalid
	}
	body, err := enc.DecodeString(parts[1])
	if err != nil || json.Unmarshal(body, &l) != nil || l.Feature != "multi_message" || l.Deployment != id || l.Revision == 0 || l.Issued <= 0 || l.Issued > now.Unix()+60 || l.Until > l.Expires || l.Until > l.Issued+86400 {
		return Lease{}, ErrInvalid
	}
	return l, nil
}
func (i Installation) Status(now time.Time) Status {
	st := Status{Deployment: i.ID, TrialUntil: i.Started.Add(Trial).UTC(), Edition: "community"}
	if i.Token == "" {
		if !i.Started.IsZero() && !now.Before(i.Started) && now.Before(st.TrialUntil) {
			st.Edition = "trial"
			st.Multi = true
		}
		return st
	}
	l, err := verify(i.Token, i.ID, now)
	if err != nil {
		st.Edition = "invalid"
		return st
	}
	st.LeaseUntil = l.Until
	st.Expires = l.Expires
	st.Revision = l.Revision
	switch {
	case l.Revoked:
		st.Edition = "revoked"
	case now.Unix() >= l.Until:
		st.Edition = "expired"
	default:
		st.Edition = "licensed"
		st.Multi = true
	}
	return st
}

// Accept is evaluated under the same lock as persisting the lease. A delayed
// refresh cannot overwrite a newer grant or revive a revoked installation.
func (i Installation) Accept(token string, now time.Time) error {
	next, err := verify(token, i.ID, now)
	if err != nil {
		return err
	}
	if old, err := verify(i.Token, i.ID, now); err == nil && (old.Revision > next.Revision || (old.Revision == next.Revision && old.Issued > next.Issued)) {
		return ErrInvalid
	}
	return nil
}

type Repository interface {
	Installation(context.Context) (Installation, error)
	StoreLicense(context.Context, string) error
}

// Refresh sends only the random deployment ID and its own activation credential.
// It never sends user, task or billing data. No network is used by default.
func Refresh(ctx context.Context, repo Repository, configFile string) error {
	var c struct {
		URL        string `json:"url"`
		Activation string `json:"activation"`
		CA         string `json:"ca_pem"`
	}
	raw, err := os.ReadFile(configFile)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, &c) != nil || len(c.Activation) < 32 {
		return ErrInvalid
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ErrInvalid
	}
	t := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	if c.CA != "" {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(c.CA)) {
			return ErrInvalid
		}
		t.TLSClientConfig.RootCAs = roots
	}
	client := http.Client{Transport: t, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	i, err := repo.Installation(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.JoinPath("v1", "leases", i.ID).String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Activation)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var result struct {
		Token string `json:"license"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result) != nil {
		return ErrInvalid
	}
	if err = i.Accept(result.Token, time.Now()); err != nil {
		return err
	}
	return repo.StoreLicense(ctx, result.Token)
}
