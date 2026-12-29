package server

// The server's identity on the local network: a private key, and a certificate the server made for
// it. Church Show compares the key, and nothing else in the certificate.
//
// Both are in one file in the data folder (identityFile). Like the mail password, it's readable
// only by the server's user and no backup copies it. So a server restored on another computer has
// the same server ID with another key.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

const identityFile = "local-identity.pem"

type localIdentity struct {
	cert tls.Certificate
	// key and code are what keyAndCode gives. Only openIdentity works them out.
	key, code string
}

const (
	serverCodeSalt   = "church-show-sync server code v1"
	serverCodeRounds = 100_000
)

// keyAndCode is how a computer knows a key. spki is the certificate's SubjectPublicKeyInfo, as DER.
//
// key is what Church Show keeps: the SHA-256 of spki, as 64 lowercase hex digits.
//
// code is the Server Code a person compares. It's PBKDF2-HMAC-SHA256 with those 32 bytes as the
// password, serverCodeSalt and serverCodeRounds. The first 8 bytes of that, as a big-endian number,
// are divided by 23 twelve times, and each remainder picks a character from setupCodeChars. Twelve
// characters of a plain hash could be matched by trying keys on fast hardware, so the rounds make
// each try slow.
//
// Church Show works out both itself, so neither can change. TestServerCodeExample has an example.
func keyAndCode(spki []byte) (key, code string) {
	sum := sha256.Sum256(spki)
	slow, err := pbkdf2.Key(sha256.New, string(sum[:]), []byte(serverCodeSalt), serverCodeRounds, 8)
	if err != nil {
		panic(err)
	}
	n := binary.BigEndian.Uint64(slow)
	c := make([]byte, 12)
	for i := range c {
		c[i] = setupCodeChars[n%uint64(len(setupCodeChars))]
		n /= uint64(len(setupCodeChars))
	}
	return hex.EncodeToString(sum[:]), dashed(string(c))
}

// openIdentity reads this server's identity, or makes it the first time. A damaged file is an
// error: computers that know the old key would refuse a new one.
func openIdentity(cfg *Config) (*localIdentity, error) {
	id, err := readIdentity(cfg)
	if errors.Is(err, fs.ErrNotExist) {
		var b []byte
		if b, err = newIdentity(); err != nil {
			return nil, err
		}
		if err = savePrivate(cfg, identityFile, b); err != nil {
			return nil, err
		}
		id, err = readIdentity(cfg)
	}
	if err != nil {
		return nil, err
	}
	id.key, id.code = keyAndCode(id.cert.Leaf.RawSubjectPublicKeyInfo)
	return id, nil
}

// readIdentity reads the file, and makes nothing when there's none.
func readIdentity(cfg *Config) (*localIdentity, error) {
	b, err := os.ReadFile(filepath.Join(cfg.Data, identityFile))
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(b, b)
	if err != nil {
		// Its own words could quote the file.
		return nil, errors.New(identityFile + " in the data folder is damaged. Remove it to make a new key. Computers that signed in on your network then have to remove the server in Church Show and add it again with the new Server Code.")
	}
	return &localIdentity{cert: cert}, nil
}

// newIdentity is a new key and its certificate, as PEM. The key is ECDSA P-256, which every TLS
// library takes. The certificate has no name to match and never expires.
func newIdentity() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("couldn't make a key: %w", err)
	}
	about := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "Church Show Sync"},
		NotBefore:    time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC), // RFC 5280's "no end"
	}
	cert, err := x509.CreateCertificate(rand.Reader, about, about, key.Public(), key)
	if err != nil {
		return nil, fmt.Errorf("couldn't make a certificate: %w", err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("couldn't make a key: %w", err)
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})...), nil
}
