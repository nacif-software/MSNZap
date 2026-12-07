package msnwire

import (
	"bytes"
	"crypto/cipher"
	"crypto/des"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strings"
)

func nonce(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawStdEncoding.EncodeToString(b)
}

func mac(key []byte, parts ...[]byte) []byte {
	h := hmac.New(sha1.New, key)
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func mbiKey(secret []byte, label string) []byte {
	seed := []byte("WS-SecureConversationSESSION KEY " + label)
	a := mac(secret, seed)
	return append(mac(secret, a, seed), mac(secret, mac(secret, a), seed)[:4]...)
}

// MBI_KEY_OLD: the nonce is the 64 ASCII characters from USR, not the
// decoded bytes. The same nonce must verify both the digest and ciphertext.
// https://yellows111.darkok.xyz/msnp/authschemes/sso.html
func validProof(secret []byte, challenge, encoded string) bool {
	p, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(p) != 128 || len(challenge) != 64 {
		return false
	}
	for i, v := range [...]uint32{28, 1, 0x6603, 0x8004, 8, 20, 72} {
		if binary.LittleEndian.Uint32(p[i*4:]) != v {
			return false
		}
	}
	if !hmac.Equal(p[36:56], mac(mbiKey(secret, "HASH"), []byte(challenge))) {
		return false
	}
	block, err := des.NewTripleDESCipher(mbiKey(secret, "ENCRYPTION"))
	if err != nil {
		return false
	}
	cipher.NewCBCDecrypter(block, p[28:36]).CryptBlocks(p[56:], p[56:])
	return hmac.Equal(p[56:120], []byte(challenge)) && bytes.Equal(p[120:], []byte{8, 8, 8, 8, 8, 8, 8, 8})
}

// This public product challenge is a client compatibility check, not account
// authentication. https://yellows111.darkok.xyz/msnp/commands/qry.html
const productID = "PROD0120PW!CCV9@"

func productResponse(challenge string) string {
	const mod uint64 = 0x7fffffff
	digest := md5.Sum([]byte(challenge + "C1BX{V4W}Q3*10SM"))
	var d [4]uint64
	for i := range d {
		d[i] = uint64(binary.LittleEndian.Uint32(digest[4*i:])) & mod
	}
	s := challenge + productID
	s += strings.Repeat("0", 8-len(s)%8)
	var high, low uint64
	for i := 0; i < len(s); i += 8 {
		x := uint64(binary.LittleEndian.Uint32([]byte(s[i:i+4]))) * 0xe79a9c1 % mod
		x = ((x+high)*d[0] + d[1]) % mod
		y := (uint64(binary.LittleEndian.Uint32([]byte(s[i+4:i+8]))) + x) % mod
		high = (y*d[2] + d[3]) % mod
		low += high + x
	}
	mask := [2]uint32{uint32((high + d[1]) % mod), uint32((low + d[3]) % mod)}
	for i := range d {
		p := digest[4*i:]
		binary.LittleEndian.PutUint32(p, binary.LittleEndian.Uint32(p)^mask[i%2])
	}
	return hex.EncodeToString(digest[:])
}
