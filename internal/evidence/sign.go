package evidence

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
)

// ErrBadSignature means the pack was changed after it was signed, or was
// signed with another key.
var ErrBadSignature = errors.New("evidence signature does not match")

// Signer signs packs with an Ed25519 private key and, when set, an ML-DSA-44 key.
type Signer struct {
	priv  ed25519.PrivateKey
	keyID string
	pq    *mldsa.PrivateKey
	pqID  string
}

// ParseSigningKey reads EVIDENCE_SIGNING_KEY: either 64 hex characters (a
// 32-byte Ed25519 seed, as `make up` generates) or the path to a PKCS#8 PEM
// private key file.
func ParseSigningKey(value string) (*Signer, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errors.New("empty signing key")
	}
	if seed, err := hex.DecodeString(value); err == nil {
		if len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("hex signing key must be %d bytes (%d hex characters), got %d bytes",
				ed25519.SeedSize, 2*ed25519.SeedSize, len(seed))
		}
		return newSigner(ed25519.NewKeyFromSeed(seed)), nil
	}
	data, err := os.ReadFile(value)
	if err != nil {
		return nil, fmt.Errorf("signing key is neither hex nor a readable file: %w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("signing key file is not PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse signing key: %w", err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("signing key is %T, want an Ed25519 key", key)
	}
	return newSigner(priv), nil
}

func newSigner(priv ed25519.PrivateKey) *Signer {
	return &Signer{priv: priv, keyID: KeyID(priv.Public().(ed25519.PublicKey))}
}

// KeyID names the signer's public key.
func (s *Signer) KeyID() string { return s.keyID }

// PublicKey returns the verification key.
func (s *Signer) PublicKey() ed25519.PublicKey { return s.priv.Public().(ed25519.PublicKey) }

// SetMLDSA attaches the ML-DSA-44 key. New packs are then signed with both keys.
func (s *Signer) SetMLDSA(sk *mldsa.PrivateKey) {
	s.pq = sk
	if sk == nil {
		s.pqID = ""
		return
	}
	s.pqID = PQKeyID(sk.PublicKey().Bytes())
}

// PQPublicKey returns the ML-DSA verification key, or nil when hybrid signing is off.
func (s *Signer) PQPublicKey() *mldsa.PublicKey {
	if s.pq == nil {
		return nil
	}
	return s.pq.PublicKey()
}

// PQKeyID names the ML-DSA public key. Empty when hybrid signing is off.
func (s *Signer) PQKeyID() string { return s.pqID }

// PQPublicKeyPEM returns the ML-DSA public key as PKIX PEM.
func (s *Signer) PQPublicKeyPEM() []byte {
	if s.pq == nil {
		return nil
	}
	return PQPublicKeyPEM(s.pq.PublicKey())
}

// PublicKeyPEM returns the verification key as a PKIX PEM block, the form
// `vaultrun evidence verify --key` reads.
func (s *Signer) PublicKeyPEM() []byte { return PublicKeyPEM(s.PublicKey()) }

// Sign encodes p and signs the encoded bytes.
func (s *Signer) Sign(p *Pack) (*Envelope, error) {
	if p.Schema != PackSchema {
		return nil, fmt.Errorf("unsupported pack schema %q", p.Schema)
	}
	if s.pq != nil {
		p.SignatureAlgorithm = HybridSignatureAlg
	} else if p.SignatureAlgorithm == "" {
		p.SignatureAlgorithm = SignatureAlg
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("encode pack: %w", err)
	}
	env := &Envelope{
		Pack: raw,
		Signature: Signature{
			Alg:   SignatureAlg,
			KeyID: s.keyID,
			Value: ed25519.Sign(s.priv, raw),
		},
	}
	if s.pq != nil {
		sig, err := s.pq.Sign(nil, raw, nil)
		if err != nil {
			return nil, fmt.Errorf("ml-dsa sign: %w", err)
		}
		env.PQSignature = &Signature{Alg: PQSignatureAlg, KeyID: s.pqID, Value: sig}
	}
	return env, nil
}

// Verify checks an exported envelope against pub and returns the pack. It
// fails with ErrBadSignature when a single byte of the pack differs from what
// was signed. A hybrid pack is refused: use VerifyHybrid with the ML-DSA key.
func Verify(envelopeJSON []byte, pub ed25519.PublicKey) (*Pack, error) {
	return VerifyHybrid(envelopeJSON, pub, nil)
}

// VerifyHybrid checks Ed25519 and, when the signed pack says so, ML-DSA-44.
// pq must be nil for packs that are not hybrid, and set for packs that are.
func VerifyHybrid(envelopeJSON []byte, pub ed25519.PublicKey, pq *mldsa.PublicKey) (*Pack, error) {
	env, err := Open(envelopeJSON)
	if err != nil {
		return nil, err
	}
	return env.VerifyHybrid(pub, pq)
}

// Open decodes an exported pack file without checking it.
func Open(envelopeJSON []byte) (*Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(envelopeJSON, &env); err != nil {
		return nil, fmt.Errorf("not an evidence pack: %w", err)
	}
	return &env, nil
}

// Verify checks the envelope's Ed25519 signature. A hybrid pack is refused
// unless VerifyHybrid is given the ML-DSA key.
func (env *Envelope) Verify(pub ed25519.PublicKey) (*Pack, error) {
	return env.VerifyHybrid(pub, nil)
}

// VerifyHybrid checks Ed25519 and, when the signed pack names the hybrid
// algorithm, the ML-DSA-44 signature over the same bytes. Removing the second
// signature fails: the algorithm is inside the signed pack.
//
// With pq set, a pack that says Ed25519 is enough fails too: whoever can forge
// Ed25519 writes that field as well. Check a pack from before hybrid signing
// without pq.
func (env *Envelope) VerifyHybrid(pub ed25519.PublicKey, pq *mldsa.PublicKey) (*Pack, error) {
	if env.Signature.Alg != SignatureAlg {
		return nil, fmt.Errorf("unsupported signature algorithm %q", env.Signature.Alg)
	}
	if len(env.Pack) == 0 {
		return nil, errors.New("evidence pack is empty")
	}
	if want := KeyID(pub); env.Signature.KeyID != want {
		return nil, fmt.Errorf("%w: pack was signed with key %s, this public key is %s",
			ErrBadSignature, env.Signature.KeyID, want)
	}
	if !ed25519.Verify(pub, env.Pack, env.Signature.Value) {
		return nil, ErrBadSignature
	}
	var p Pack
	if err := json.Unmarshal(env.Pack, &p); err != nil {
		return nil, fmt.Errorf("decode signed pack: %w", err)
	}
	if p.Schema != PackSchema {
		return nil, fmt.Errorf("unsupported pack schema %q", p.Schema)
	}
	alg := p.SignatureAlgorithm
	if alg == "" {
		alg = SignatureAlg
	}
	switch alg {
	case SignatureAlg:
		if env.PQSignature != nil {
			return nil, fmt.Errorf("%w: pack is Ed25519-only but carries a second signature", ErrBadSignature)
		}
		if pq != nil {
			return nil, fmt.Errorf("%w: pack has no ML-DSA signature, but hybrid signing requires both Ed25519 and ML-DSA-44 signatures; verify an Ed25519-only pack without the ML-DSA public key", ErrBadSignature)
		}
	case HybridSignatureAlg:
		if env.PQSignature == nil {
			return nil, fmt.Errorf("%w: hybrid pack is missing its ML-DSA signature", ErrBadSignature)
		}
		if pq == nil {
			return nil, errors.New("hybrid pack needs its ML-DSA public key")
		}
		if env.PQSignature.Alg != PQSignatureAlg {
			return nil, fmt.Errorf("unsupported signature algorithm %q", env.PQSignature.Alg)
		}
		if want := PQKeyID(pq.Bytes()); env.PQSignature.KeyID != want {
			return nil, fmt.Errorf("%w: pack was signed with ML-DSA key %s, this public key is %s",
				ErrBadSignature, env.PQSignature.KeyID, want)
		}
		if err := mldsa.Verify(pq, env.Pack, env.PQSignature.Value, nil); err != nil {
			return nil, ErrBadSignature
		}
	default:
		return nil, fmt.Errorf("unsupported signature algorithm %q", alg)
	}
	return &p, nil
}

// GenerateKey returns a new signing key as a hex seed (the
// EVIDENCE_SIGNING_KEY form) and its public key as PEM.
func GenerateKey() (seedHex string, pubPEM []byte, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	return hex.EncodeToString(priv.Seed()), PublicKeyPEM(pub), nil
}

// PublicKeyPEM encodes pub as a PKIX "PUBLIC KEY" PEM block.
func PublicKeyPEM(pub ed25519.PublicKey) []byte {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		// Only fails for key types x509 does not know; Ed25519 is known.
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

// ParseMLDSAKey reads EVIDENCE_MLDSA_KEY: 64 hex characters (a 32-byte seed)
// or the path to a PKCS#8 PEM private key.
func ParseMLDSAKey(value string) (*mldsa.PrivateKey, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errors.New("empty ML-DSA key")
	}
	if seed, err := hex.DecodeString(value); err == nil {
		if len(seed) != mldsa.PrivateKeySize {
			return nil, fmt.Errorf("hex ML-DSA key must be %d bytes (%d hex characters), got %d bytes",
				mldsa.PrivateKeySize, 2*mldsa.PrivateKeySize, len(seed))
		}
		return mldsa.NewPrivateKey(mldsa.MLDSA44(), seed)
	}
	data, err := os.ReadFile(value)
	if err != nil {
		return nil, fmt.Errorf("ML-DSA key is neither hex nor a readable file: %w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("ML-DSA key file is not PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse ML-DSA key: %w", err)
	}
	priv, ok := key.(*mldsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("ML-DSA key is %T, want an ML-DSA key", key)
	}
	if priv.PublicKey().Parameters() != mldsa.MLDSA44() {
		return nil, errors.New("ML-DSA key is not ML-DSA-44")
	}
	return priv, nil
}

// GenerateMLDSAKey returns a new ML-DSA-44 seed as hex and its public key as PEM.
func GenerateMLDSAKey() (seedHex string, pubPEM []byte, err error) {
	sk, err := mldsa.GenerateKey(mldsa.MLDSA44())
	if err != nil {
		return "", nil, err
	}
	return hex.EncodeToString(sk.Bytes()), PQPublicKeyPEM(sk.PublicKey()), nil
}

// PQPublicKeyPEM encodes an ML-DSA public key as a PKIX PEM block.
func PQPublicKeyPEM(pub *mldsa.PublicKey) []byte {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

// ParsePQPublicKeyPEM reads a PKIX PEM public key and requires ML-DSA-44.
func ParsePQPublicKeyPEM(data []byte) (*mldsa.PublicKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("ML-DSA public key is not PEM")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse ML-DSA public key: %w", err)
	}
	pub, ok := key.(*mldsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("public key is %T, want an ML-DSA key", key)
	}
	if pub.Parameters() != mldsa.MLDSA44() {
		return nil, errors.New("public key is not ML-DSA-44")
	}
	return pub, nil
}

// ParsePublicKeyPEM reads a PKIX PEM public key and requires it to be Ed25519.
func ParsePublicKeyPEM(data []byte) (ed25519.PublicKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("public key is not PEM")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse public key: %w", err)
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("public key is %T, want an Ed25519 key", key)
	}
	return pub, nil
}
