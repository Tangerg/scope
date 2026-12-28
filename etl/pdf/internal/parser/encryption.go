// Copyright 2014 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parser

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

var ErrInvalidPassword = errors.New("encrypted PDF: invalid password")

var errInvalidEncryptedData = errors.New("malformed PDF: invalid encrypted data")

const (
	minKeyBits = 40
	maxKeyBits = 128

	ownerUserEntryBytes = 32

	// keyRounds is the number of additional MD5 rounds that derive a key from
	// revision 3 on, by algorithm 2 of PDF 32000-1.
	keyRounds = 50

	// userEntryRounds is the number of RC4 rounds that compute the U entry from
	// revision 3 on, by algorithm 5 of PDF 32000-1.
	userEntryRounds = 20
)

var passwordPad = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56, 0xFF, 0xFA, 0x01, 0x08,
	0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80, 0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

// securityHandler holds the parameters of the standard security handler, which
// PDF 32000-1 defines in section 7.6.
type securityHandler struct {
	revision          int64  // R
	ownerEntry        string // O
	userEntry         string // U
	permissions       uint32 // P
	documentID        string
	keyBytes          int
	plaintextMetadata bool
	aes               bool
}

func newSecurityHandler(encrypt, documentID Value) (securityHandler, error) {
	if encrypt.Key("Filter").Name() != "Standard" {
		return securityHandler{}, errors.New("unsupported PDF: encryption filter")
	}
	version := encrypt.Key("V").Int64()
	if version != 1 && version != 2 && (version != 4 || !usesAESV2(encrypt)) {
		return securityHandler{}, fmt.Errorf("unsupported PDF: encryption version V=%d", version)
	}
	keyBits := cmp.Or(encrypt.Key("Length").Int64(), minKeyBits)
	if version == 4 {
		// Length belongs to versions 2 and 3. AESV2 has one key size.
		keyBits = maxKeyBits
	}
	if keyBits%8 != 0 || keyBits < minKeyBits || keyBits > maxKeyBits {
		return securityHandler{}, fmt.Errorf("malformed PDF: %d-bit encryption key", keyBits)
	}
	if documentID.Kind() != String {
		return securityHandler{}, errors.New("malformed PDF: missing ID in trailer")
	}
	revision := encrypt.Key("R").Int64()
	switch {
	case revision < 2:
		return securityHandler{}, fmt.Errorf("malformed PDF: encryption revision R=%d", revision)
	case revision == 2:
		// Revision 2 ignores Length.
		keyBits = minKeyBits
	case revision > 4:
		return securityHandler{}, fmt.Errorf("unsupported PDF: encryption revision R=%d", revision)
	}
	ownerEntry, userEntry := encrypt.Key("O").RawString(), encrypt.Key("U").RawString()
	if len(ownerEntry) != ownerUserEntryBytes || len(userEntry) != ownerUserEntryBytes {
		return securityHandler{}, errors.New("malformed PDF: missing O= or U= encryption parameters")
	}
	return securityHandler{
		revision:          revision,
		ownerEntry:        ownerEntry,
		userEntry:         userEntry,
		permissions:       uint32(encrypt.Key("P").Int64()),
		documentID:        documentID.RawString(),
		keyBytes:          int(keyBits / 8),
		plaintextMetadata: revision == 4 && encrypt.Key("EncryptMetadata").data == false,
		aes:               version == 4,
	}, nil
}

func usesAESV2(encrypt Value) bool {
	stmF, strF := encrypt.Key("StmF"), encrypt.Key("StrF")
	if stmF.Kind() != Name || strF.data != stmF.data {
		return false
	}
	filter := encrypt.Key("CF").Key(stmF.Name())
	event, keyBytes := filter.Key("AuthEvent"), filter.Key("Length")
	return filter.Key("CFM").Name() == "AESV2" &&
		(event.IsNull() || event.Name() == "DocOpen") &&
		(keyBytes.IsNull() || keyBytes.Int64() == 16)
}

// fileKey returns the key of the file, or [ErrInvalidPassword] if userPassword
// does not open it.
func (s securityHandler) fileKey(userPassword []byte) ([]byte, error) {
	key := s.deriveKey(userPassword)
	entry, err := s.computeUserEntry(key)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(s.userEntry, string(entry)) {
		return nil, ErrInvalidPassword
	}
	return key, nil
}

func (s securityHandler) deriveKey(userPassword []byte) []byte {
	hash := md5.New()
	padded := append(bytes.Clone(userPassword), passwordPad...)
	hash.Write(padded[:len(passwordPad)])
	hash.Write([]byte(s.ownerEntry))
	hash.Write(binary.LittleEndian.AppendUint32(nil, s.permissions))
	hash.Write([]byte(s.documentID))
	if s.plaintextMetadata {
		hash.Write([]byte{0xff, 0xff, 0xff, 0xff})
	}
	key := hash.Sum(nil)
	if s.revision >= 3 {
		for range keyRounds {
			sum := md5.Sum(key[:s.keyBytes])
			key = sum[:]
		}
	}
	return key[:s.keyBytes]
}

func (s securityHandler) computeUserEntry(key []byte) ([]byte, error) {
	entry, rounds := bytes.Clone(passwordPad), 1
	if s.revision >= 3 {
		sum := md5.Sum(append(entry, s.documentID...))
		entry, rounds = sum[:], userEntryRounds
	}
	roundKey := make([]byte, len(key))
	for round := range rounds {
		for index := range key {
			roundKey[index] = key[index] ^ byte(round)
		}
		stream, err := rc4.NewCipher(roundKey)
		if err != nil {
			return nil, fmt.Errorf("malformed PDF: invalid RC4 key: %w", err)
		}
		stream.XORKeyStream(entry, entry)
	}
	return entry, nil
}

func cryptKey(key []byte, useAES bool, ptr objptr) []byte {
	hash := md5.New()
	hash.Write(key)
	hash.Write([]byte{byte(ptr.id), byte(ptr.id >> 8), byte(ptr.id >> 16), byte(ptr.gen), byte(ptr.gen >> 8)})
	if useAES {
		hash.Write([]byte("sAlT"))
	}
	// PDF 32000-1 algorithm 1 uses min(key bytes + 5, 16). A 40-bit
	// document key therefore needs a 10-byte object key, not the whole digest.
	return hash.Sum(nil)[:min(len(key)+5, md5.Size)]
}

func decryptString(key []byte, useAES bool, ptr objptr, raw string) string {
	decoded, err := io.ReadAll(decryptStream(key, useAES, ptr, strings.NewReader(raw)))
	if err != nil {
		panic(err)
	}
	return string(decoded)
}

func decryptStream(key []byte, useAES bool, ptr objptr, source io.Reader) io.Reader {
	key = cryptKey(key, useAES, ptr)
	if !useAES {
		stream, err := rc4.NewCipher(key)
		if err != nil {
			return &errorReadCloser{err}
		}
		return &cipher.StreamReader{S: stream, R: source}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return &errorReadCloser{err}
	}
	iv := make([]byte, aes.BlockSize)
	if _, err := io.ReadFull(source, iv); err != nil {
		return &errorReadCloser{fmt.Errorf("%w: %w", errInvalidEncryptedData, err)}
	}
	return &cbcReader{mode: cipher.NewCBCDecrypter(block, iv), source: bufio.NewReader(source), block: make([]byte, aes.BlockSize)}
}

// PDF AES values end in PKCS#7 padding.
type cbcReader struct {
	mode     cipher.BlockMode
	source   *bufio.Reader
	block    []byte
	pending  []byte
	terminal error
}

func (c *cbcReader) Read(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	if len(c.pending) == 0 {
		if c.terminal != nil {
			return 0, c.terminal
		}
		if _, err := io.ReadFull(c.source, c.block); err != nil {
			c.terminal = fmt.Errorf("%w: %w", errInvalidEncryptedData, err)
			return 0, c.terminal
		}
		c.mode.CryptBlocks(c.block, c.block)
		c.pending = c.block
		if _, err := c.source.Peek(1); err != nil {
			if err != io.EOF {
				c.terminal = err
				c.pending = nil
				return 0, err
			}
			padding := int(c.block[len(c.block)-1])
			if padding == 0 || padding > len(c.block) || !bytes.Equal(c.block[len(c.block)-padding:], bytes.Repeat([]byte{byte(padding)}, padding)) {
				c.terminal = errInvalidEncryptedData
				c.pending = nil
				return 0, c.terminal
			}
			c.pending = c.block[:len(c.block)-padding]
			c.terminal = io.EOF
		}
	}
	n := copy(data, c.pending)
	c.pending = c.pending[n:]
	if n == 0 {
		return 0, c.terminal
	}
	return n, nil
}
