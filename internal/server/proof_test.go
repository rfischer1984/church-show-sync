package server

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

// The key pair is RFC 6979's P-256 example (A.2.5), as in TestServerCodeExample. Church Show's tests
// use the same example.
func TestProofExample(t *testing.T) {
	const address = "https://sync.example.org"
	signed, _ := hex.DecodeString("6368757263682d73686f772d73796e6320616464726573732070726f6f6620763100" +
		"000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f" + "00" +
		"68747470733a2f2f73796e632e6578616d706c652e6f7267")
	signature, _ := base64.StdEncoding.DecodeString("MEQCIBD1cAeDRnzwiNRMAcPB4iT2+I015YrbpdFXmJXl7oPWAiBwgx7xlK/mOpUK2nFWcujcvjCqw0y8nyoN5/qYfaW13w==")
	var nonce [32]byte
	for i := range nonce {
		nonce[i] = byte(i)
	}
	if got := proofBytes(nonce, address); !bytes.Equal(got, signed) {
		t.Fatalf("signed %x, want %x", got, signed)
	}
	private, _ := hex.DecodeString("c9afa9d845ba75166b5c215767b1d6934e50c3db36e89b127b8a622b120f6721")
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), private)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(signed)
	if again, err := key.Sign(nil, sum[:], crypto.SHA256); err != nil || !bytes.Equal(again, signature) {
		t.Fatalf("RFC 6979's signature is %x, %v", again, err)
	}
	spki, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		t.Fatal(err)
	}
	id := &localIdentity{cert: tls.Certificate{PrivateKey: key, Leaf: &x509.Certificate{RawSubjectPublicKeyInfo: spki}}}
	proof, err := id.prove(nonce, address)
	if err != nil {
		t.Fatal(err)
	}
	if proof.SPKI != "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEYP7UuiVanTHJYet0xjVtaMBJuJI7Yfps5mliLmDyn7Z5A/4QCLi8maQa6elWKLxk8vGyDC1+n1F3o8KU1EYimQ==" {
		t.Errorf("the public key: %s", proof.SPKI)
	}
	if got, err := base64.StdEncoding.DecodeString(proof.Signature); err != nil || !ecdsa.VerifyASN1(&key.PublicKey, sum[:], got) {
		t.Errorf("the signature doesn't check: %s", proof.Signature)
	}
}
