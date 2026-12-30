package server

// The address proof: the server shows that a Web Address is its own, by signing it with its key.
// Its ID, key, name and Web Address are all public, so saying them proves nothing.
//
// It signs only for the Web Address an admin saved. A server that passes the question on to this
// one, to seem to be it, gets nothing for its own address.

import (
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
)

// proofLabel starts what's signed. Nothing else signed with this key starts like it: TLS 1.3 starts
// with 64 spaces, and a certificate with 0x30. Don't sign anything else with the key without a
// label of its own.
const proofLabel = "church-show-sync address proof v1"

// ProofQuery is a question for a proof. Nonce is 32 random bytes as base64url without padding.
type ProofQuery struct {
	Nonce   string `json:"nonce"`
	Address string `json:"address"`
}

// Proof is the server's public key (SubjectPublicKeyInfo as DER) and its signature (ECDSA P-256
// with SHA-256, as ASN.1), both in base64.
type Proof struct {
	SPKI      string `json:"spki"`
	Signature string `json:"signature"`
}

// proofBytes is what's signed. The nonce always has the same length, so it can be read only one way.
func proofBytes(nonce [32]byte, address string) []byte {
	b := append([]byte(proofLabel), 0)
	b = append(b, nonce[:]...)
	b = append(b, 0)
	return append(b, address...)
}

func (id *localIdentity) prove(nonce [32]byte, address string) (*Proof, error) {
	sum := sha256.Sum256(proofBytes(nonce, address))
	sig, err := id.cert.PrivateKey.(crypto.Signer).Sign(rand.Reader, sum[:], crypto.SHA256)
	if err != nil {
		return nil, err
	}
	return &Proof{SPKI: base64.StdEncoding.EncodeToString(id.cert.Leaf.RawSubjectPublicKeyInfo), Signature: base64.StdEncoding.EncodeToString(sig)}, nil
}

func proveAddress(a *App, w http.ResponseWriter, r *http.Request) error {
	var q ProofQuery
	if err := queryArgs(r, &q); err != nil {
		return err
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(q.Nonce)
	if err != nil || len(b) != 32 || len(q.Nonce) != 43 {
		return apiErr(http.StatusBadRequest, "The nonce must be 32 bytes as base64url, without padding.")
	}
	a.local.mu.Lock()
	address, on := a.local.set.WebAddress, a.local.on
	a.local.mu.Unlock()
	// What a server without proofs answers, so an app needs to know only one refusal.
	none := apiErr(http.StatusNotFound, nothingThere)
	if address == "" || q.Address != address {
		return none
	}
	var id *localIdentity
	if on != nil {
		id = on.id
	} else if id, err = readIdentity(a.Config); err != nil {
		return none // no key yet, or a damaged one, which the card explains
	}
	proof, err := id.prove([32]byte(b), address)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, proof)
	return nil
}
