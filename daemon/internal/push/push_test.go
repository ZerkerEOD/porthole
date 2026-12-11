package push

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestKeyAgreementAndSeal(t *testing.T) {
	aPriv, aPub, _ := Keypair()
	bPriv, bPub, _ := Keypair()
	ka, err := DeriveKey(aPriv, bPub)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := DeriveKey(bPriv, aPub)
	if string(ka) != string(kb) {
		t.Fatal("keys differ")
	}
	ct, err := Encrypt(ka, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := Decrypt(kb, ct)
	if err != nil || string(pt) != "hello" {
		t.Fatalf("roundtrip: %q %v", pt, err)
	}
	ct[len(ct)-1] ^= 1
	if _, err := Decrypt(kb, ct); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	if _, err := DeriveKey(aPriv[:5], bPub); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestSendShape(t *testing.T) {
	var got map[string]string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/push" || r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got["grant"] == "bad" {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(202)
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.HTTP = srv.Client()
	_, pub, _ := Keypair()
	priv, _, _ := Keypair()
	key, _ := DeriveKey(priv, pub)
	n := Notification{Kind: "permission", SessionKey: "claude:x", Title: strings.Repeat("t", 200), Daemon: "desk", At: 1}
	if status, err := c.Send(context.Background(), "g1", key, n, "claude:x"); err != nil || status != 202 {
		t.Fatal(status, err)
	}
	if got["grant"] != "g1" || got["ct"] == "" || got["collapse"] != "claude:x" {
		t.Fatalf("body: %v", got)
	}
	if _, err := c.Send(context.Background(), "bad", key, n, ""); err == nil {
		t.Fatal("expected rejection")
	}
	if _, err := NewClient("http://insecure"); err == nil {
		t.Fatal("http relay accepted")
	}
}

// A rate limit is not a refusal of the grant: the hub drops a grant on
// ErrRejected, and one busy minute must not stop every later push.
func TestSendLimitedKeepsGrant(t *testing.T) {
	status := 429
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.HTTP = srv.Client()
	priv, _, _ := Keypair()
	_, pub, _ := Keypair()
	key, _ := DeriveKey(priv, pub)
	n := Notification{Kind: "done", SessionKey: "claude:x", At: 1}
	got, err := c.Send(context.Background(), "g", key, n, "")
	if got != 429 || !errors.Is(err, ErrLimited) || errors.Is(err, ErrRejected) {
		t.Fatalf("429: status %d, err %v", got, err)
	}
	for _, status = range []int{401, 403, 410} {
		if _, err := c.Send(context.Background(), "g", key, n, ""); !errors.Is(err, ErrRejected) || errors.Is(err, ErrLimited) {
			t.Fatalf("%d: err %v", status, err)
		}
	}
}

func TestClip(t *testing.T) {
	for _, c := range []struct {
		in   string
		max  int
		want string
	}{
		{"short", 80, "short"},
		{"abcdef", 3, "abc"},
		{"aé", 2, "a"},   // é is two bytes; half of it is not a character
		{"日本語", 4, "日"},  // three bytes each
		{"日本語", 6, "日本"}, // a cut that falls between characters
		{"👍👍", 7, "👍"},   // four bytes each
		{"", 0, ""},
		{"é", 1, ""},
	} {
		got := clip(c.in, c.max)
		if got != c.want || !utf8.ValidString(got) || len(got) > c.max {
			t.Errorf("clip(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

// The title that goes out is cut to the limit and is still valid text.
func TestSendClipsTitleOnACharacter(t *testing.T) {
	var ct string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		ct = body["ct"]
		w.WriteHeader(202)
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL)
	c.HTTP = srv.Client()
	priv, _, _ := Keypair()
	_, pub, _ := Keypair()
	key, _ := DeriveKey(priv, pub)
	title := "x" + strings.Repeat("é", 100) // the 80th byte is the second half of an é
	if _, err := c.Send(context.Background(), "g", key, Notification{Kind: "done", Title: title, At: 1}, ""); err != nil {
		t.Fatal(err)
	}
	sealed, err := base64.RawURLEncoding.DecodeString(ct)
	if err != nil {
		t.Fatal(err)
	}
	pt, err := Decrypt(key, sealed)
	if err != nil {
		t.Fatal(err)
	}
	var n Notification
	if err := json.Unmarshal(pt, &n); err != nil {
		t.Fatal(err)
	}
	if want := "x" + strings.Repeat("é", 39); n.Title != want {
		t.Fatalf("title %q (%d bytes), want %q", n.Title, len(n.Title), want)
	}
}
