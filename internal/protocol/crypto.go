package protocol

import (
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	// NonceSize is the ChaCha20-Poly1305 nonce length (12 bytes: 4B channelID + 8B seq).
	NonceSize = chacha20poly1305.NonceSize
	// TagSize is the Poly1305 authentication tag length (16 bytes).
	TagSize = chacha20poly1305.Overhead

	ChannelVideo    uint32 = 1
	ChannelFeedback uint32 = 2
	ChannelControl  uint32 = 3
)

var ErrAuthFailed = errors.New("protocol: authentication failed")

// Cipher provides zero-allocation AEAD packet sealing and opening using ChaCha20-Poly1305.
// When created with an empty secret, it acts as a transparent no-op for local benchmarking.
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher derives a 256-bit key from secret via SHA-256("gomirror-v1:" + secret).
// If secret is empty, encryption is disabled (passthrough mode).
func NewCipher(secret string) (*Cipher, error) {
	if secret == "" {
		return &Cipher{aead: nil}, nil
	}
	sum := sha256.Sum256([]byte("gomirror-v1:" + secret))
	aead, err := chacha20poly1305.New(sum[:])
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

// Enabled reports whether AEAD encryption is active.
func (c *Cipher) Enabled() bool {
	return c != nil && c.aead != nil
}

// FormatNonce writes the deterministic 12-byte big-endian nonce [4B channelID | 8B seq] into nonce.
func FormatNonce(nonce *[NonceSize]byte, channelID uint32, seq uint64) {
	binary.BigEndian.PutUint32(nonce[0:4], channelID)
	binary.BigEndian.PutUint64(nonce[4:12], seq)
}

// SealInto encrypts plaintext with optional aad into dst[:0], returning the resulting slice.
// dst is grown only if cap(dst) < len(plaintext) + TagSize.
func (c *Cipher) SealInto(dst []byte, channelID uint32, seq uint64, plaintext, aad []byte) []byte {
	if !c.Enabled() {
		dst = ensureCap(dst, len(plaintext))
		dst = append(dst[:0], plaintext...)
		return dst
	}
	var nonce [NonceSize]byte
	FormatNonce(&nonce, channelID, seq)
	needed := len(plaintext) + TagSize
	dst = ensureCap(dst, needed)
	return c.aead.Seal(dst[:0], nonce[:], plaintext, aad)
}

// OpenInto decrypts and authenticates ciphertext with optional aad into dst[:0].
func (c *Cipher) OpenInto(dst []byte, channelID uint32, seq uint64, ciphertext, aad []byte) ([]byte, error) {
	if !c.Enabled() {
		dst = ensureCap(dst, len(ciphertext))
		dst = append(dst[:0], ciphertext...)
		return dst, nil
	}
	if len(ciphertext) < TagSize {
		return nil, ErrAuthFailed
	}
	var nonce [NonceSize]byte
	FormatNonce(&nonce, channelID, seq)
	needed := len(ciphertext) - TagSize
	dst = ensureCap(dst, needed)
	out, err := c.aead.Open(dst[:0], nonce[:], ciphertext, aad)
	if err != nil {
		return nil, ErrAuthFailed
	}
	return out, nil
}

func ensureCap(b []byte, n int) []byte {
	if cap(b) < n {
		return make([]byte, 0, n)
	}
	return b[:0]
}
