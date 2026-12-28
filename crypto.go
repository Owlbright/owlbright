package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// encMagic starts every encrypted file. Files without it are plain JSON, so
// a store can hold a mix while encryption is being turned on or off.
const encMagic = "DS4ENC1:"

// KeyStore keeps the 32-byte storage key.
type KeyStore interface {
	Get() ([]byte, error)
	Set(key []byte) error
	Delete() error
}

// MacKeychain stores the key as a generic password in the login Keychain.
type MacKeychain struct {
	Service string
	Account string
}

func (k MacKeychain) Get() ([]byte, error) {
	out, err := exec.Command("security", "find-generic-password", "-s", k.Service, "-a", k.Account, "-w").Output()
	if err != nil {
		return nil, errors.New("the encryption key isn't in your Keychain")
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(out)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("the encryption key in your Keychain is damaged")
	}
	return key, nil
}

func (k MacKeychain) Set(key []byte) error {
	hexKey := hex.EncodeToString(key)
	// Pass the key on stdin ("security -i") so it never shows up in the
	// process list.
	cmd := exec.Command("security", "-i")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", k.Service, k.Account, hexKey))
	_ = cmd.Run()
	if got, err := k.Get(); err == nil && bytes.Equal(got, key) {
		return nil
	}
	// Fallback for systems where interactive mode isn't available.
	if out, err := exec.Command("security", "add-generic-password", "-U", "-s", k.Service, "-a", k.Account, "-w", hexKey).CombinedOutput(); err != nil {
		return fmt.Errorf("couldn't save the key to the Keychain: %s", strings.TrimSpace(string(out)))
	}
	if got, err := k.Get(); err != nil || !bytes.Equal(got, key) {
		return errors.New("saved the key to the Keychain but couldn't read it back")
	}
	return nil
}

func (k MacKeychain) Delete() error {
	_ = exec.Command("security", "delete-generic-password", "-s", k.Service, "-a", k.Account).Run()
	return nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func encryptBytes(aead cipher.AEAD, plain []byte) ([]byte, error) {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := aead.Seal(nonce, nonce, plain, []byte(encMagic))
	return []byte(encMagic + base64.StdEncoding.EncodeToString(sealed)), nil
}

func isEncrypted(b []byte) bool { return bytes.HasPrefix(b, []byte(encMagic)) }

func decryptBytes(aead cipher.AEAD, data []byte) ([]byte, error) {
	if !isEncrypted(data) {
		return data, nil
	}
	if aead == nil {
		return nil, errors.New("this file is encrypted and the key isn't available")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data[len(encMagic):])))
	if err != nil || len(raw) < aead.NonceSize() {
		return nil, errors.New("encrypted file is damaged")
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(encMagic))
	if err != nil {
		return nil, errors.New("couldn't decrypt the file (wrong key or damaged data)")
	}
	return plain, nil
}
