package conformance

// The address proof: only the server an admin gave a Web Address can prove that it's its own.

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (s *T) proof(nonce, address string) Res {
	s.t.Helper()
	return s.call("GET", "/v1/proof?"+url.Values{"nonce": {nonce}, "address": {address}}.Encode(), "", nil)
}

// proves checks a proof the way Church Show does, for this key.
func proves(t *testing.T, r Res, key any, nonce []byte, address string) bool {
	t.Helper()
	expect(t, r, 200, "/v1/proof")
	spki, err1 := base64.StdEncoding.DecodeString(get(r.V, "spki").(string))
	signature, err2 := base64.StdEncoding.DecodeString(get(r.V, "signature").(string))
	public, err3 := x509.ParsePKIXPublicKey(spki)
	if err1 != nil || err2 != nil || err3 != nil {
		t.Fatal(err1, err2, err3)
	}
	sum := sha256.Sum256(spki)
	eq(t, hex.EncodeToString(sum[:]), key, "the key")
	signed := sha256.Sum256(bytes.Join([][]byte{[]byte("church-show-sync address proof v1"), nonce, []byte(address)}, []byte{0}))
	return ecdsa.VerifyASN1(public.(*ecdsa.PublicKey), signed[:], signature)
}

func TestTheServerProvesItsWebAddress(t *testing.T) {
	address, on := localOn(t)
	s := setNew(t, on...)
	const web = "https://sync.example.org"
	raw := bytes.Repeat([]byte{0xfb}, 32)
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	key := get(s.serverInfo(s.pat), "key")
	missing := s.call("GET", "/v1/no-such-thing", "", nil)
	refused := func(what string, r Res) {
		t.Helper()
		eq(t, []any{r.Code, string(r.Bytes)}, []any{404, string(missing.Bytes)}, what)
	}
	refused("no Web Address saved", s.proof(nonce, web))
	refused("no Web Address saved, and none asked", s.proof(nonce, ""))

	s.saveLocal(M{"web_address": web})
	local := s.overLocal(address, key.(string))
	for _, at := range []*T{s.T, local} {
		r := at.proof(nonce, web)
		eq(t, proves(t, r, key, raw, web), true)
		eq(t, r.Header.Get("Cache-Control"), "no-store")
		eq(t, proves(t, r, key, bytes.Repeat([]byte{0xfa}, 32), web), false, "another question")
		eq(t, proves(t, r, key, raw, "https://evil.example.org"), false, "another address")
	}
	for _, other := range []string{"", "https://evil.example.org", "https://sync.example.org/", "https://SYNC.example.org", "https://sync.example.org:443", "http://sync.example.org",
		"sync.example.org", "https://" + address, web + "\x00", web + "\n", " " + web, strings.Repeat("a", 100_000)} {
		refused(other[:min(len(other), 60)], s.proof(nonce, other))
	}
	for _, bad := range []string{"", nonce[:42], nonce + "A", nonce + "=", strings.Replace(nonce, "-", "+", 1), nonce[:42] + "t", strings.Repeat("A", 100_000)} {
		eq(t, s.proof(bad, web).Code, 400, bad[:min(len(bad), 60)])
	}

	// The key outlives the connections. Without a key there's no proof, and none is made for it.
	s.saveLocal(M{"on": false})
	eq(t, proves(t, s.proof(nonce, web), key, raw, web), true, "Local Connections are off")
	file := filepath.Join(s.dir, "data", identityFile)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	refused("no key", s.proof(nonce, web))
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("a key was made: %v", err)
	}
}
